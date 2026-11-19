package hass

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// sharedBroker is one MQTT broker several watchglass connect to, the way
// mosquitto behaves: a retained publish stores the payload and an empty
// one deletes it, a subscription is handed the stored messages its filter
// matches as retained, and every publish goes live to every client's
// matching subscriptions, the publisher's own included. With async set,
// a subscription's retained messages come on another goroutine a moment
// after Subscribe returns, the way paho hands them over after the
// broker's SUBACK, in no set order between subscriptions.
type sharedBroker struct {
	mu       sync.Mutex
	retained map[string]string
	clients  []*brokerClient
	async    bool
}

type brokerClient struct {
	b    *sharedBroker
	mu   sync.Mutex
	subs map[string]func(topic string, payload []byte, retained bool)
	pubs []pub
}

func newSharedBroker() *sharedBroker {
	return &sharedBroker{retained: map[string]string{}}
}

func (b *sharedBroker) client() *brokerClient {
	c := &brokerClient{b: b, subs: map[string]func(string, []byte, bool){}}
	b.mu.Lock()
	b.clients = append(b.clients, c)
	b.mu.Unlock()
	return c
}

func (b *sharedBroker) get(topic string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.retained[topic]
	return p, ok
}

func (c *brokerClient) Connected() bool         { return true }
func (c *brokerClient) Status() (string, error) { return StateConnected, nil }
func (c *brokerClient) Close()                  {}

func (c *brokerClient) Publish(topic string, _ byte, retain bool, payload []byte) error {
	c.mu.Lock()
	c.pubs = append(c.pubs, pub{topic: topic, retain: retain, payload: string(payload)})
	c.mu.Unlock()
	b := c.b
	b.mu.Lock()
	if retain {
		if len(payload) == 0 {
			delete(b.retained, topic)
		} else {
			b.retained[topic] = string(payload)
		}
	}
	var fns []func(string, []byte, bool)
	for _, cl := range b.clients {
		cl.mu.Lock()
		for filter, fn := range cl.subs {
			if topicMatches(filter, topic) {
				fns = append(fns, fn)
			}
		}
		cl.mu.Unlock()
	}
	b.mu.Unlock()
	for _, fn := range fns {
		fn(topic, payload, false)
	}
	return nil
}

func (c *brokerClient) Subscribe(filter string, fn func(topic string, payload []byte, retained bool)) error {
	c.mu.Lock()
	c.subs[filter] = fn
	c.mu.Unlock()
	c.b.mu.Lock()
	msgs := map[string]string{}
	for t, p := range c.b.retained {
		if topicMatches(filter, t) {
			msgs[t] = p
		}
	}
	async := c.b.async
	c.b.mu.Unlock()
	deliver := func() {
		for t, p := range msgs {
			fn(t, []byte(p), true)
		}
	}
	if async {
		go func() {
			time.Sleep(time.Millisecond)
			deliver()
		}()
		return nil
	}
	deliver()
	return nil
}

func (c *brokerClient) cleared() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clearedTopics(c.pubs)
}

func (c *brokerClient) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pubs = nil
}

// instance is one watchglass on the shared broker.
type instance struct {
	cfg  config.MQTT
	c    *brokerClient
	p    *Publisher
	logs *logRecorder
	stop func()
}

func startInstance(t *testing.T, b *sharedBroker, base string, watches ...config.Watch) *instance {
	t.Helper()
	return startInstanceSettle(t, b, base, 30*time.Millisecond, watches...)
}

// startInstanceSettle starts one with this sweepSettle, which is also how
// long a newly followed base_topic is left to settle (followOthers).
func startInstanceSettle(t *testing.T, b *sharedBroker, base string, settle time.Duration, watches ...config.Watch) *instance {
	t.Helper()
	cfg := mqttCfg()
	cfg.ClientID, cfg.BaseTopic = base, base
	in := &instance{cfg: cfg, c: b.client(), logs: &logRecorder{}}
	in.p = NewPublisher(in.c, cfg, in.logs.logf)
	in.p.sweepSettle = settle
	in.stop = sync.OnceFunc(in.p.Close)
	t.Cleanup(in.stop)
	// paho's OnConnect handler says online before anything else.
	if err := in.c.Publish(base+"/status", 1, true, []byte("online")); err != nil {
		t.Fatal(err)
	}
	in.p.SyncAsync(watches)
	in.p.Reconnected()
	in.waitRecord(t, watches...)
	return in
}

// waitRecord waits for the instance's owner record to list the watches,
// which it sends after its sweep, so everything before it is done.
func (in *instance) waitRecord(t *testing.T, watches ...config.Watch) {
	t.Helper()
	var slugs []string
	for _, w := range watches {
		slugs = append(slugs, `"`+Slug(w.Name)+`"`)
	}
	want := `"slugs":[` + strings.Join(slugs, ",") + `]`
	pollFor(t, 2*time.Second, func() bool {
		raw, _ := in.c.b.get(in.cfg.BaseTopic + "/.owners/" + in.cfg.ClientID)
		return strings.Contains(raw, `"run":"`+in.p.run+`"`) && strings.Contains(raw, want)
	})
}

// meter is a value watch, like the one on each Pi in a two-meter house.
func meter(name string) config.Watch {
	w := numericWatch(name, "kWh", "energy")
	w.Trigger = config.Trigger{Type: "value", Confirm: 2}
	return w
}

// owner is the base_topic whose status the retained config on topic
// names, or "" when the broker holds none.
func owner(b *sharedBroker, topic string) string {
	raw, ok := b.get(topic)
	if !ok {
		return ""
	}
	var cfg struct {
		Availability []struct {
			Topic string `json:"topic"`
		} `json:"availability"`
		AvailabilityTopic string `json:"availability_topic"`
	}
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return "?"
	}
	if base, ok := strings.CutSuffix(cfg.AvailabilityTopic, "/status"); ok {
		return base
	}
	for _, a := range cfg.Availability {
		if base, ok := strings.CutSuffix(a.Topic, "/status"); ok {
			return base
		}
	}
	return "?"
}

// configTopics are the discovery topics of a watch with these entities.
func configTopics(slug string, objects ...string) []string {
	var out []string
	for _, e := range allEntities {
		for _, o := range objects {
			if e.object == o {
				out = append(out, "homeassistant/"+e.component+"/watchglass-"+slug+"/"+o+"/config")
			}
		}
	}
	return out
}

var meterObjects = []string{"reading", "health", "problem", "value"}

// clashText is the warning one instance shows about the other.
func clashText(t *testing.T, p *Publisher) string {
	t.Helper()
	state, err := p.Status()
	if state != StateConnected {
		t.Fatalf("state %q, want connected", state)
	}
	if err == nil {
		return ""
	}
	var nc *NameClash
	if !errors.As(err, &nc) {
		t.Fatalf("Status error %v is not a *NameClash", err)
	}
	return nc.Text
}

// gap G4: two watchglass with their own client_id and base_topic, as the
// docs say, each with a watch named house-meter (one Pi per meter). Their
// discovery topics are the same, so Home Assistant shows one device. The
// one whose config the broker holds is the one HA shows; deleting the
// watch on the other must not take that device away.
func TestDeleteOnOneWatchglassLeavesTheOthersDevice(t *testing.T) {
	b := newSharedBroker()
	in := startInstance(t, b, "wgb", meter("house-meter"))
	a := startInstance(t, b, "wga", meter("house-meter"))
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if got := owner(b, topic); got != "wga" {
			t.Fatalf("%s names %q; A started last and must hold it", topic, got)
		}
	}

	in.c.reset()
	in.p.SyncAsync(nil) // B deletes its house-meter
	pollFor(t, 2*time.Second, func() bool { return !hasRetained(b, "wgb/house-meter/value") && ownerRecordIs(b, "wgb", `"slugs":[]`) })
	time.Sleep(50 * time.Millisecond)
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if in.c.cleared()[topic] {
			t.Errorf("B cleared %s, A's config", topic)
		}
		if got := owner(b, topic); got != "wga" {
			t.Errorf("%s names %q after B's delete; A's device must stay", topic, got)
		}
	}
	if !in.c.cleared()["wgb/house-meter/reading"] {
		t.Error("B's own state topics must still be cleared")
	}
	if l := in.logs.matching("left the Home Assistant device watchglass-house-meter in place"); len(l) != 1 {
		t.Errorf("B's log: want one line saying the device was left in place; got %q", in.logs.matching("mqtt:"))
	}
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) == "" }) // A's warning goes

	// Home Assistant never said it was online, so B keeps its clear to
	// send again when HA does (replayClears). That replay must leave A's
	// configs alone too.
	in.c.reset()
	if err := b.client().Publish("homeassistant/status", 1, false, []byte("online")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if in.c.cleared()[topic] {
			t.Errorf("B's replay for Home Assistant cleared %s, A's config", topic)
		}
		if got := owner(b, topic); got != "wga" {
			t.Errorf("%s names %q after HA came online; A's device must stay", topic, got)
		}
	}
}

// The other way round: the broker holds B's config when B deletes its
// watch, so B's clear is its own and goes out, and Home Assistant drops
// the device. A, which still has the watch, sends its config again at
// once, so the device comes back with A's readings.
func TestDeviceComesBackWhenTheOtherWatchglassClearsIt(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	in := startInstance(t, b, "wgb", meter("house-meter"))
	if got := owner(b, configTopics("house-meter", "value")[0]); got != "wgb" {
		t.Fatalf("value config names %q; B started last and must hold it", got)
	}

	in.p.SyncAsync(nil)
	pollFor(t, 2*time.Second, func() bool {
		for _, topic := range configTopics("house-meter", meterObjects...) {
			if owner(b, topic) != "wga" {
				return false
			}
		}
		return true
	})
	// The four clears of one delete are answered together, and said once.
	time.Sleep(2 * reassertSettle)
	if l := a.logs.matching(`another client removed the Home Assistant device of "house-meter"`); len(l) != 1 {
		t.Errorf("A's log: want one line about sending the config again; got %q", a.logs.matching("mqtt:"))
	}
}

// Home Assistant's "Delete device" empties the discovery configs. With one
// watchglass, that is left alone, as it always was: the device comes back
// on the next start or save, not at once.
func TestOneWatchglassLeavesHomeAssistantsDeleteAlone(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	a.c.reset()
	ha := b.client()
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if err := ha.Publish(topic, 1, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(3 * reassertSettle)
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if hasRetained(b, topic) {
			t.Errorf("%s was sent again after Home Assistant deleted the device", topic)
		}
	}
	if l := a.logs.matching("mqtt:"); len(l) != 0 {
		t.Errorf("one watchglass logged: %q", l)
	}
}

// With two, a "Delete device" in Home Assistant empties the configs the
// broker holds, the ones of the watchglass that started last (B). Only the
// other one (A) sees its neighbour's config go and sends its own, so the
// device comes back whole, with one watchglass's entities, not a mix.
func TestHomeAssistantsDeleteWithTwoWatchglass(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	in := startInstance(t, b, "wgb", meter("house-meter"))
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) != "" })
	in.c.reset()
	ha := b.client()
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if err := ha.Publish(topic, 1, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	pollFor(t, 2*time.Second, func() bool {
		for _, topic := range configTopics("house-meter", meterObjects...) {
			if owner(b, topic) != "wga" {
				return false
			}
		}
		return true
	})
	time.Sleep(2 * reassertSettle)
	for _, topic := range configTopics("house-meter", meterObjects...) {
		if got := owner(b, topic); got != "wga" {
			t.Errorf("%s names %q, want A's config only", topic, got)
		}
	}
	if l := in.logs.matching("another client removed"); len(l) != 0 {
		t.Errorf("B sent its own emptied config again: %q", l)
	}
}

// A rename on one leaves the other's device, both warn while they share
// the name, and the warning goes on both once one is renamed. After that
// each has its own device.
func TestRenameOnOneWatchglassAndTheWarning(t *testing.T) {
	for _, mode := range []string{"wga", "wgb", "wga async", "wgb async"} {
		last, async := strings.CutSuffix(mode, " async")
		t.Run("broker holds "+mode, func(t *testing.T) {
			b := newSharedBroker()
			b.async = async
			var a, in *instance
			if last == "wga" {
				in = startInstance(t, b, "wgb", meter("house-meter"))
				a = startInstance(t, b, "wga", meter("house-meter"))
			} else {
				a = startInstance(t, b, "wga", meter("house-meter"))
				in = startInstance(t, b, "wgb", meter("house-meter"))
			}
			pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) != "" && clashText(t, in.p) != "" })
			wantA := `Another watchglass (base_topic "wgb") also has a watch named "house-meter". Home Assistant shows them as one device. Rename the watch on one of them.`
			if got := clashText(t, a.p); got != wantA {
				t.Errorf("A's warning = %q, want %q", got, wantA)
			}
			if got := clashText(t, in.p); !strings.Contains(got, `base_topic "wga"`) {
				t.Errorf("B's warning = %q, want one naming wga", got)
			}
			for _, x := range []*instance{a, in} {
				if l := x.logs.matching(`also has a watch named "house-meter"`); len(l) != 1 {
					t.Errorf("%s: want the clash logged once; got %q", x.cfg.BaseTopic, x.logs.matching("mqtt:"))
				}
			}

			in.p.SyncAsync([]config.Watch{meter("garage-meter")}) // B renames
			in.waitRecord(t, meter("garage-meter"))
			pollFor(t, 2*time.Second, func() bool {
				for _, topic := range configTopics("house-meter", meterObjects...) {
					if owner(b, topic) != "wga" {
						return false
					}
				}
				return clashText(t, a.p) == "" && clashText(t, in.p) == ""
			})
			for _, topic := range configTopics("garage-meter", meterObjects...) {
				if got := owner(b, topic); got != "wgb" {
					t.Errorf("%s names %q, want B's own device", topic, got)
				}
			}
			if l := a.logs.matching(`the watchglass on base_topic "wgb" no longer has a watch named "house-meter"`); len(l) != 1 {
				t.Errorf("A's log: want one line saying the clash went; got %q", a.logs.matching("mqtt:"))
			}
		})
	}
}

// B renamed its watch while it was stopped, and the broker held B's
// config: B's sweep clears it as its own leftover, and A, still running
// with the watch, sends its config again.
func TestSweepOnOneWatchglassLeavesTheOthersDevice(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	old := startInstance(t, b, "wgb", meter("house-meter"))
	old.stop()

	in := startInstance(t, b, "wgb", meter("garage-meter"))
	pollFor(t, 2*time.Second, func() bool {
		for _, topic := range configTopics("house-meter", meterObjects...) {
			if owner(b, topic) != "wga" {
				return false
			}
		}
		return len(in.logs.matching("clearing the Home Assistant device watchglass-house-meter")) == 1
	})
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) == "" })
}

// A watchglass whose watch has no motion or camera (a value watch) clears
// those configs once per run, in case an earlier type left them. When
// another watchglass's watch of the same name has them, they are that
// one's and stay.
func TestOptionalEntityClearLeavesTheOthersConfig(t *testing.T) {
	b := newSharedBroker()
	other := numericWatch("house-meter", "kWh", "energy") // numeric: motion and camera too
	startInstance(t, b, "wgb", other)
	a := startInstance(t, b, "wga", meter("house-meter"))
	for _, topic := range configTopics("house-meter", "motion", "snapshot") {
		if a.c.cleared()[topic] {
			t.Errorf("A cleared %s, B's config", topic)
		}
		if got := owner(b, topic); got != "wgb" {
			t.Errorf("%s names %q, want B's config kept", topic, got)
		}
	}
}

// One watchglass alone never warns, and its own clears all go out.
func TestOneWatchglassAloneHasNoClash(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"), meter("water"))
	if txt := clashText(t, a.p); txt != "" {
		t.Errorf("warning with one watchglass: %q", txt)
	}
	a.p.SyncAsync([]config.Watch{meter("house-meter")})
	pollFor(t, 2*time.Second, func() bool {
		for _, topic := range configTopics("water", meterObjects...) {
			if _, ok := b.get(topic); ok {
				return false
			}
		}
		return true
	})
	if l := a.logs.matching("in place"); len(l) != 0 {
		t.Errorf("kept a config of its own: %q", l)
	}
}

func hasRetained(b *sharedBroker, topic string) bool {
	_, ok := b.get(topic)
	return ok
}

func ownerRecordIs(b *sharedBroker, client, want string) bool {
	raw, _ := b.get(client + "/.owners/" + client)
	return strings.Contains(raw, want)
}

// B, whose config the broker holds, stops: its last will says offline,
// and HA would show the device unavailable while A still reads the meter.
// A sends its config again, and its warning goes while B is away. When B
// starts again it takes the device back, and both warn again.
func TestStoppedWatchglassLeavesTheDeviceToTheOther(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	first := startInstance(t, b, "wgb", meter("house-meter"))
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) != "" })
	first.stop()
	if err := b.client().Publish("wgb/status", 1, true, []byte("offline")); err != nil { // its will
		t.Fatal(err)
	}
	pollFor(t, 2*time.Second, func() bool {
		for _, topic := range configTopics("house-meter", meterObjects...) {
			if owner(b, topic) != "wga" {
				return false
			}
		}
		return clashText(t, a.p) == ""
	})
	// "Went offline" is what A saw: B's will, which the broker also sends
	// when only the broker restarts. "Stopped" would claim more.
	if l := a.logs.matching(`the other watchglass with a watch named "house-meter" went offline; sending`); len(l) != 1 {
		t.Errorf("A's log: want one line about taking the device back; got %q", a.logs.matching("mqtt:"))
	}
	if l := a.logs.matching(`watch named "house-meter" stopped`); len(l) != 0 {
		t.Errorf("A's log says B stopped, which it can't know: %q", l)
	}
	if l := a.logs.matching("no longer has"); len(l) != 0 {
		t.Errorf("A says B dropped the watch, but B only stopped: %q", l)
	}

	again := startInstance(t, b, "wgb", meter("house-meter"))
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) != "" && clashText(t, again.p) != "" })
	if got := owner(b, configTopics("house-meter", "value")[0]); got != "wgb" {
		t.Errorf("value config names %q; B started last and holds it again", got)
	}
}

// A watchglass that moved to its own base_topic, as the docs advise for a
// second one, leaves its owner record and configs under the old one on the
// broker, with its status offline. That is no other watchglass, and it
// must not warn about itself.
//
// With paho, the retained owner record can come before the retained
// "offline" status (async): the old base_topic must not count until its
// status has had time to come.
func TestOwnRunUnderAnOldBaseTopicIsNoClash(t *testing.T) {
	for _, async := range []bool{false, true, true, true, true, true} {
		b := newSharedBroker()
		old := startInstance(t, b, "watchglass", numericWatch("house-meter", "kWh", "energy"))
		old.stop()
		if err := b.client().Publish("watchglass/status", 1, true, []byte("offline")); err != nil {
			t.Fatal(err)
		}
		b.async = async
		const settle = 300 * time.Millisecond
		moved := startInstanceSettle(t, b, "wga", settle, meter("house-meter"))
		time.Sleep(settle)
		if txt := clashText(t, moved.p); txt != "" {
			t.Errorf("async %v: warns about its own earlier run: %q", async, txt)
		}
		if l := moved.logs.matching("also has a watch named"); len(l) != 0 {
			t.Errorf("async %v: logged a clash with its own earlier run: %q", async, l)
		}
		moved.stop()
	}
}

// B restarts with its watch renamed. Its owner record on the broker is
// still the last run's, listing house-meter, until the new run sends its
// own a couple of seconds later: A must not take that for the clash coming
// back (seen live: a warning for two seconds and two more log lines).
func TestRestartWithARenamedWatchIsNoClash(t *testing.T) {
	b := newSharedBroker()
	a := startInstance(t, b, "wga", meter("house-meter"))
	first := startInstance(t, b, "wgb", meter("house-meter"))
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) != "" })
	first.stop()
	if err := b.client().Publish("wgb/status", 1, true, []byte("offline")); err != nil {
		t.Fatal(err)
	}
	pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) == "" })

	cfg := mqttCfg()
	cfg.ClientID, cfg.BaseTopic = "wgb", "wgb"
	c := b.client()
	p := NewPublisher(c, cfg, func(string, ...any) {})
	p.sweepSettle = 300 * time.Millisecond // the record comes this long after the start
	t.Cleanup(p.Close)
	if err := c.Publish("wgb/status", 1, true, []byte("online")); err != nil {
		t.Fatal(err)
	}
	p.SyncAsync([]config.Watch{meter("garage-meter")})
	p.Reconnected()
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		if txt := clashText(t, a.p); txt != "" {
			t.Fatalf("A warns while B's new run has no house-meter: %q", txt)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if l := a.logs.matching(`also has a watch named "house-meter"`); len(l) != 1 {
		t.Errorf("A logged the clash %d times, want once: %q", len(l), a.logs.matching("mqtt:"))
	}
}

// The warning with three watchglass sharing a name, and with two names
// shared (one spelled differently on each side, so only the slug is the
// same).
func TestClashWarningText(t *testing.T) {
	t.Run("three watchglass", func(t *testing.T) {
		b := newSharedBroker()
		a := startInstance(t, b, "wga", meter("house-meter"))
		startInstance(t, b, "wgb", meter("house-meter"))
		startInstance(t, b, "wgc", meter("house-meter"))
		want := `Other watchglass (base_topic "wgb" and "wgc") also have a watch named "house-meter". Home Assistant shows them as one device. Rename the watch on all but one of them.`
		pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) == want })
	})
	t.Run("two names", func(t *testing.T) {
		b := newSharedBroker()
		a := startInstance(t, b, "wga", meter("house-meter"), meter("Water Meter"))
		startInstance(t, b, "wgb", meter("house-meter"), meter("water-meter"))
		want := `Another watchglass (base_topic "wgb") also has watches named "house-meter" and "Water Meter". Home Assistant shows each of these names as one device. Rename the watches so that no name is used twice.`
		pollFor(t, 2*time.Second, func() bool { return clashText(t, a.p) == want })
	})
}
