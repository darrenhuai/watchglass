package hass

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// v0113Configs are the discovery configs v0.1.13 published for w, by
// topic: today's without the Problem sensor, with every entity on the
// global availability_topic.
func v0113Configs(t *testing.T, cfg config.MQTT, w config.Watch) map[string]map[string]any {
	t.Helper()
	p := newPublisher(cfg, func(string, ...any) {})
	slug := Slug(w.Name)
	out := map[string]map[string]any{}
	for _, e := range p.entities(w, slug) {
		if e.object == "problem" {
			continue
		}
		raw, _ := json.Marshal(e.payload)
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		delete(m, "availability")
		delete(m, "availability_mode")
		m["availability_topic"] = cfg.BaseTopic + "/status"
		out[p.discoveryTopic(e.component, slug, e.object)] = m
	}
	return out
}

// M2.1, M2.3: an existing watch's discovery configs differ from v0.1.13's
// only by the availability list on Value and Reading (the global topic and
// the watch's own, mode all), and one new entity, the Problem sensor.
// Every unique_id and state topic is the same as before.
func TestDiscoveryAddsAvailabilityAndProblem(t *testing.T) {
	cfg := mqttCfg()
	counter := meterWatch("house-meter", "kWh", "energy")
	counter.MaxRise = 20
	for _, w := range []config.Watch{counter, testWatch("printer"), numericWatch("demo-scale", "kg", "weight")} {
		t.Run(w.Name, func(t *testing.T) {
			fc := &fakeClient{}
			p := NewPublisher(fc, cfg, func(string, ...any) {})
			p.Sync([]config.Watch{w})
			slug := Slug(w.Name)
			old := v0113Configs(t, cfg, w)
			now := map[string]map[string]any{}
			for _, pb := range fc.pubs {
				if !strings.HasSuffix(pb.topic, "/config") || pb.payload == "" {
					continue
				}
				var m map[string]any
				if err := json.Unmarshal([]byte(pb.payload), &m); err != nil {
					t.Fatal(err)
				}
				now[pb.topic] = m
			}
			problemTopic := "homeassistant/binary_sensor/watchglass-" + slug + "/problem/config"
			if len(now) != len(old)+1 || now[problemTopic] == nil {
				t.Fatalf("configs %v, want v0.1.13's %d and the Problem sensor", keys(now), len(old))
			}
			for topic, was := range old {
				is := now[topic]
				if is == nil {
					t.Errorf("%s: gone", topic)
					continue
				}
				if is["unique_id"] != was["unique_id"] {
					t.Errorf("%s: unique_id %v, was %v", topic, is["unique_id"], was["unique_id"])
				}
				object := topic[strings.LastIndex(topic[:len(topic)-len("/config")], "/")+1 : len(topic)-len("/config")]
				perWatch := object == "reading" || object == "value"
				diff := map[string]bool{}
				for k := range is {
					if !reflect.DeepEqual(is[k], was[k]) {
						diff[k] = true
					}
				}
				for k := range was {
					if !reflect.DeepEqual(is[k], was[k]) {
						diff[k] = true
					}
				}
				want := map[string]bool{}
				if perWatch {
					want = map[string]bool{"availability_topic": true, "availability": true, "availability_mode": true}
					list, _ := json.Marshal(is["availability"])
					if string(list) != `[{"topic":"watchglass/status"},{"topic":"watchglass/`+slug+`/available"}]` || is["availability_mode"] != "all" {
						t.Errorf("%s: availability %s mode %v", topic, list, is["availability_mode"])
					}
				}
				if !reflect.DeepEqual(diff, want) {
					t.Errorf("%s: differs from v0.1.13 in %v, want only %v", topic, keys(diff), keys(want))
				}
			}
			got, _ := json.Marshal(now[problemTopic])
			want := `{"availability_topic":"watchglass/status","device":{"identifiers":["watchglass_` + slug + `"],"manufacturer":"watchglass","name":"watchglass ` + w.Name + `"},` +
				`"device_class":"problem","json_attributes_template":"{{ value_json.attributes | tojson }}",` +
				`"json_attributes_topic":"watchglass/` + slug + `/problem","name":"Problem",` +
				`"state_topic":"watchglass/` + slug + `/problem","unique_id":"watchglass_` + slug + `_problem",` +
				`"value_template":"{{ value_json.state }}"}`
			if string(got) != want {
				t.Errorf("problem config\n got %s\nwant %s", got, want)
			}
		})
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// reportPublisher is a publisher on a lockedFakeClient that knows w.
func reportPublisher(t *testing.T, w config.Watch) (*Publisher, *lockedFakeClient) {
	t.Helper()
	fc := &lockedFakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	t.Cleanup(p.Close)
	p.SyncAsync([]config.Watch{w})
	pollFor(t, 2*time.Second, func() bool {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.slugs[w.Name] != ""
	})
	return p, fc
}

// last is the last payload published to topic, and whether there was one.
func last(fc *lockedFakeClient, topic string) (string, bool) {
	pubs := fc.snapshot()
	for i := len(pubs) - 1; i >= 0; i-- {
		if pubs[i].topic == topic {
			return pubs[i].payload, true
		}
	}
	return "", false
}

// waitLast waits for topic's last payload to be want.
func waitLast(t *testing.T, fc *lockedFakeClient, topic, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := last(fc, topic); got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, ok := last(fc, topic)
	t.Fatalf("%s = %q (published %v), want %q", topic, got, ok, want)
}

// waitProblem waits for slug's Problem message to say state (ON or OFF),
// whatever its attributes.
func waitProblem(t *testing.T, fc *lockedFakeClient, slug, state string) {
	t.Helper()
	topic := "watchglass/" + slug + "/problem"
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, ok := last(fc, topic)
		var ps problemState
		if ok && json.Unmarshal([]byte(got), &ps) == nil && ps.State == state {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q (published %v), want state %s", topic, got, ok, state)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// M2.1, M2.2, M2.3: the watch's Report drives its own availability topic
// (online unless down or stale) and its Problem sensor, whose attributes
// carry the reason and since. The value comes back with the watch.
func TestReportDrivesAvailabilityAndProblem(t *testing.T) {
	w := meterWatch("pump", "W", "power")
	p, fc := reportPublisher(t, w)
	since := time.Date(2026, 11, 11, 14, 2, 0, 0, time.UTC)

	p.OnEvent("pump", trigger.Event{Settled: "9", HasSettled: true, Value: 9, HasValue: true}, nil)
	p.OnReport("pump", Report{Since: since})
	waitLast(t, fc, "watchglass/pump/available", "online")
	waitLast(t, fc, "watchglass/pump/problem", `{"state":"OFF","attributes":{"since":"2026-11-11T14:02:00Z"}}`)

	// The display went dark: stale, with the reason.
	p.OnReport("pump", Report{Stale: true, Problem: true, Reason: "no reading for 2 min", Since: since})
	waitLast(t, fc, "watchglass/pump/available", "offline")
	waitLast(t, fc, "watchglass/pump/problem", `{"state":"ON","attributes":{"reason":"no reading for 2 min","since":"2026-11-11T14:02:00Z"}}`)
	if v, _ := last(fc, "watchglass/pump/value"); v != "9" {
		t.Errorf("value = %q while stale, want the last one kept on the broker", v)
	}
	for _, pb := range fc.snapshot() {
		if pb.topic == "watchglass/pump/value" && pb.payload == "" {
			t.Error("the value was cleared")
		}
	}

	// Back: the value is sent again before the watch is online.
	fc.reset()
	p.OnReport("pump", Report{Since: since.Add(time.Hour)})
	waitLast(t, fc, "watchglass/pump/available", "online")
	pubs := fc.snapshot()
	valueAt, onlineAt := -1, -1
	for i, pb := range pubs {
		switch {
		case pb.topic == "watchglass/pump/value" && pb.payload == "9":
			valueAt = i
		case pb.topic == "watchglass/pump/available" && pb.payload == "online":
			onlineAt = i
		}
	}
	if valueAt < 0 || valueAt > onlineAt {
		t.Errorf("value republished at %d, online at %d: want the value sent again first (%v)", valueAt, onlineAt, pubs)
	}
	waitLast(t, fc, "watchglass/pump/problem", `{"state":"OFF","attributes":{"since":"2026-11-11T15:02:00Z"}}`)

	// A down camera makes the value unavailable; Health is its own.
	p.OnReport("pump", Report{Down: true, Since: since})
	waitLast(t, fc, "watchglass/pump/available", "offline")
	waitLast(t, fc, "watchglass/pump/problem", `{"state":"OFF","attributes":{"since":"2026-11-11T14:02:00Z"}}`)

	// Waiting (just restarted, stale_after set, nothing clean read yet):
	// availability and a quiet Problem sensor are left as they are.
	fc.reset()
	p.OnReport("pump", Report{Waiting: true, Since: since})
	time.Sleep(50 * time.Millisecond)
	for _, pb := range fc.snapshot() {
		if pb.topic == "watchglass/pump/available" || strings.HasPrefix(pb.topic, "watchglass/pump/problem") {
			t.Errorf("published %+v while waiting", pb)
		}
	}
	// ... but another problem still shows.
	p.OnReport("pump", Report{Waiting: true, Problem: true, Reason: "camera moved 10 px right, 4 px down", Since: since})
	waitLast(t, fc, "watchglass/pump/problem", `{"state":"ON","attributes":{"reason":"camera moved 10 px right, 4 px down","since":"2026-11-11T14:02:00Z"}}`)
	if a, _ := last(fc, "watchglass/pump/available"); a != "" {
		t.Errorf("available = %q while waiting", a)
	}
}

// At boot the runners start while the first watch list is still queued for
// the publisher, so a watch's first Report can come before Sync knows the
// watch. It is applied when Sync does, and on every resync.
func TestReportBeforeSyncIsApplied(t *testing.T) {
	fc := &lockedFakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	defer p.Close()
	p.OnReport("pump", Report{Stale: true, Problem: true, Reason: "no reading for 5 min", Since: time.Unix(0, 0)})
	p.SyncAsync([]config.Watch{meterWatch("pump", "W", "power")})
	waitLast(t, fc, "watchglass/pump/available", "offline")
	waitProblem(t, fc, "pump", "ON")

	fc.reset()
	p.Reconnected()
	waitLast(t, fc, "watchglass/pump/available", "offline")
	waitProblem(t, fc, "pump", "ON")
}

// A deleted watch's Problem sensor goes like its other entities: config,
// state (attributes included) and its own availability are cleared.
func TestRemovedWatchClearsProblem(t *testing.T) {
	fc := &fakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	// Handed over before Sync knows b, so Sync applies it here (a Report
	// for a known watch is a job for the worker, which this test doesn't
	// wait for).
	p.Sync([]config.Watch{testWatch("a")})
	p.OnReport("b", Report{Problem: true, Reason: "box not in view"})
	p.Sync([]config.Watch{testWatch("a"), testWatch("b")})
	if c := fc.find(t, "watchglass/b/problem"); !strings.Contains(c.payload, `"state":"ON"`) {
		t.Fatalf("b's Problem wasn't published: %+v", c)
	}
	fc.pubs = nil
	p.Sync([]config.Watch{testWatch("a")})
	for _, topic := range []string{
		"homeassistant/binary_sensor/watchglass-b/problem/config",
		"watchglass/b/problem", "watchglass/b/available",
	} {
		if c := fc.find(t, topic); c.payload != "" || !c.retain {
			t.Errorf("%s: want an empty retained clear, got %+v", topic, c)
		}
	}
}

// An upgrade from v0.1.13: the broker holds that version's configs. A
// current watch's are replaced, never cleared (HA keeps its entities and
// their history), and a watch that is gone is cleared, Problem included.
func TestUpgradeFromV0113Configs(t *testing.T) {
	cfg := mqttCfg()
	fc := newBrokerFake()
	printer, old := meterWatch("printer", "kWh", "energy"), meterWatch("old", "kWh", "energy")
	fc.rmu.Lock()
	for _, w := range []config.Watch{printer, old} {
		for topic, m := range v0113Configs(t, cfg, w) {
			raw, _ := json.Marshal(m)
			fc.retained[topic] = string(raw)
		}
	}
	fc.rmu.Unlock()
	p := sweeper(fc, cfg, nil, 30*time.Millisecond)
	defer p.Close()
	p.SyncAsync([]config.Watch{printer})
	p.Reconnected()
	pollFor(t, 2*time.Second, func() bool {
		return !fc.has("homeassistant/sensor/watchglass-old/value/config")
	})
	time.Sleep(100 * time.Millisecond)
	cleared := clearedTopics(fc.snapshot())
	for topic := range v0113Configs(t, cfg, printer) {
		if cleared[topic] {
			t.Errorf("%s was cleared on upgrade: HA would drop the entity", topic)
		}
		raw, _ := fc.get(topic)
		if strings.Contains(raw, "availability_topic") != strings.Contains(topic, "binary_sensor") {
			t.Errorf("%s = %s after the upgrade", topic, raw)
		}
	}
	if !fc.has("homeassistant/binary_sensor/watchglass-printer/problem/config") {
		t.Error("no Problem sensor for the current watch")
	}
	for topic := range v0113Configs(t, cfg, old) {
		if !cleared[topic] {
			t.Errorf("%s of the gone watch was not cleared", topic)
		}
	}
	if !cleared["homeassistant/binary_sensor/watchglass-old/problem/config"] {
		t.Error("the gone watch's (never published) Problem config was not cleared")
	}
}

// M2.2: back from a stale spell, a watch whose value in force is still
// the one from before the spell is Settling: it stays offline, with no
// Problem, and goes online (the value sent again first) once a fresh
// value is in force.
func TestSettlingStaysOffline(t *testing.T) {
	w := meterWatch("pump", "W", "power")
	p, fc := reportPublisher(t, w)
	since := time.Date(2026, 11, 11, 14, 2, 0, 0, time.UTC)
	p.OnEvent("pump", trigger.Event{Settled: "9", HasSettled: true, Value: 9, HasValue: true}, nil)
	p.OnReport("pump", Report{Stale: true, Problem: true, Reason: "no reading for 5 min", Since: since})
	waitLast(t, fc, "watchglass/pump/available", "offline")
	waitProblem(t, fc, "pump", "ON")

	// The display reads 2000 again; the median still says 9.
	p.OnEvent("pump", trigger.Event{Reading: "2000", Settled: "9", HasSettled: true, Value: 9, HasValue: true}, nil)
	p.OnReport("pump", Report{Settling: true, Since: since.Add(time.Hour)})
	waitProblem(t, fc, "pump", "OFF")
	if a, _ := last(fc, "watchglass/pump/available"); a != "offline" {
		t.Fatalf("available = %q while settling, want offline", a)
	}

	// The median follows: online, with 2000 sent again just before.
	fc.reset()
	p.OnEvent("pump", trigger.Event{Reading: "2000", Settled: "2000", HasSettled: true, Value: 2000, HasValue: true}, nil)
	p.OnReport("pump", Report{Since: since.Add(time.Hour)})
	waitLast(t, fc, "watchglass/pump/available", "online")
	for _, pb := range fc.snapshot() {
		if pb.topic == "watchglass/pump/value" && pb.payload != "2000" {
			t.Errorf("value %q sent on the way back", pb.payload)
		}
	}
	if v, _ := last(fc, "watchglass/pump/value"); v != "2000" {
		t.Errorf("value = %q, want 2000", v)
	}
}

// A watch that is deleted takes its last Report with it: a new watch with
// the same name doesn't start out offline with the old one's Problem.
func TestRecreatedWatchStartsWithoutOldReport(t *testing.T) {
	fc := &fakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	p.Sync([]config.Watch{testWatch("a")})
	p.OnReport("b", Report{Stale: true, Problem: true, Reason: "no reading for 40 min"})
	p.Sync([]config.Watch{testWatch("a"), testWatch("b")}) // applies it
	p.Sync([]config.Watch{testWatch("a")})
	fc.pubs = nil
	p.Sync([]config.Watch{testWatch("a"), testWatch("b")})
	for _, pb := range fc.pubs {
		if (pb.topic == "watchglass/b/available" && pb.payload == "offline") || (pb.topic == "watchglass/b/problem" && strings.Contains(pb.payload, `"state":"ON"`)) {
			t.Errorf("the new b got the deleted one's Report: %+v", pb)
		}
	}
	p.repMu.Lock()
	_, kept := p.reports["b"]
	p.repMu.Unlock()
	if kept {
		t.Error("the deleted b's Report is still kept")
	}
}

// A publish worker that lags a poll behind (a slow broker: a publish can
// wait seconds) still applies each poll's Report after that poll's value:
// the settling poll's event job doesn't pick up the next poll's online
// Report and send online while the value topic still says 9.
func TestLaggingWorkerNeverOnlineWithOldValue(t *testing.T) {
	w := meterWatch("pump", "W", "power")
	p, fc := reportPublisher(t, w)
	since := time.Date(2026, 11, 11, 14, 2, 0, 0, time.UTC)
	p.OnEvent("pump", trigger.Event{Settled: "9", HasSettled: true, Value: 9, HasValue: true}, nil)
	p.OnReport("pump", Report{Stale: true, Problem: true, Reason: "no reading for 5 min", Since: since})
	waitLast(t, fc, "watchglass/pump/available", "offline")
	fc.reset()

	block := make(chan struct{})
	p.enqueue("slow", func() { <-block })
	// The display reads 2000; the median still says 9: settling.
	p.OnEvent("pump", trigger.Event{Reading: "2000", Settled: "9", HasSettled: true, Value: 9, HasValue: true}, nil)
	p.OnReport("pump", Report{Settling: true, Since: since})
	// The next poll: 2000 is in force.
	p.OnEvent("pump", trigger.Event{Reading: "2000", Settled: "2000", HasSettled: true, Value: 2000, HasValue: true}, nil)
	p.OnReport("pump", Report{Since: since})
	close(block)
	waitLast(t, fc, "watchglass/pump/available", "online")

	val, online := "9", false
	for _, pb := range fc.snapshot() {
		switch pb.topic {
		case "watchglass/pump/value":
			val = pb.payload
		case "watchglass/pump/available":
			online = pb.payload == "online"
		default:
			continue
		}
		if online && val != "2000" {
			t.Errorf("online with value %q in force: %v", val, fc.snapshot())
			break
		}
	}
	if v, _ := last(fc, "watchglass/pump/value"); v != "2000" {
		t.Errorf("value = %q, want 2000", v)
	}
}
