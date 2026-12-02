package hass

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/health"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

const badLine = "notify line 1 (ntfy://ntfy.sh) can't be used: no topic"

// startWatches is one watch of each kind whose state in Home Assistant
// differs: a number, a counter, one with a gate, one with stale_after and
// both of them.
func startWatches() []config.Watch {
	numeric := numericWatch("boiler", "°C", "temperature")
	counter := meterWatch("house-meter", "kWh", "energy")
	gated := numericWatch("gated", "kWh", "")
	gated.Gate = &config.Gate{Region: config.Region{W: 1, H: 1}, Pattern: "1.8.0"}
	stale := numericWatch("heat-pump", "W", "power")
	stale.StaleAfter = config.Duration(15 * time.Minute)
	both := gated
	both.Name, both.StaleAfter = "gated-stale", stale.StaleAfter
	return []config.Watch{numeric, counter, gated, stale, both, testWatch("printer")}
}

func settle(v float64, text string) trigger.Event {
	return trigger.Event{Reading: text, Settled: text, HasSettled: true, Value: v, HasValue: true}
}

// state is what the broker holds for slug: available, health, and the
// Problem's state and reason.
func (b *brokerFake) state(t *testing.T, slug string) string {
	t.Helper()
	avail, _ := b.get("watchglass/" + slug + "/available")
	hl, _ := b.get("watchglass/" + slug + "/health")
	raw, _ := b.get("watchglass/" + slug + "/problem")
	var ps problemState
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &ps); err != nil {
			t.Fatal(err)
		}
		if ps.Attributes["since"] == "" {
			t.Errorf("%s: Problem %s has no since", slug, raw)
		}
	}
	return strings.TrimSpace(avail + " " + hl + " " + ps.State + " " + ps.Attributes["reason"])
}

func waitState(t *testing.T, b *brokerFake, slug, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for b.state(t, slug) != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: broker has %q, want %q", slug, b.state(t, slug), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settled returns once the worker has done everything asked of it before.
func settled(t *testing.T, p *Publisher) {
	t.Helper()
	for range 2 { // the second starts after whatever the first one woke
		done := make(chan struct{})
		p.jobs <- func() { close(done) }
		<-done
		pollFor(t, 20*time.Second, func() bool {
			return len(p.startCh) == 0 && len(p.syncCh) == 0 && len(p.connCh) == 0 && len(p.jobs) == 0
		})
	}
	done := make(chan struct{})
	p.jobs <- func() { close(done) }
	<-done
}

const notRunningState = "offline offline ON not running: " + badLine

// A watch whose start fails is unavailable with Problem on and Health off,
// whatever kind it is, whatever it showed before, and again after a broker
// that lost everything comes back. When it runs again, its first Report
// and its first frame clear all of it, even for a watch whose frames read
// nothing. Its last value stays throughout.
func TestFailedStartShowsInHomeAssistant(t *testing.T) {
	for _, w := range startWatches() {
		t.Run(w.Name, func(t *testing.T) {
			fc := newBrokerFake()
			p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
			defer p.Close()
			p.Reconnected()
			p.SyncAsync([]config.Watch{w})
			settled(t, p)
			slug := Slug(w.Name)
			since := time.Now()

			p.OnStarted(w.Name)
			p.OnEvent(w.Name, settle(25.3, "25.3"), nil)
			p.OnReport(w.Name, Report{Since: since})
			waitState(t, fc, slug, "online online OFF")

			// A Save that breaks it, and one that doesn't fix it.
			p.OnStartFailed(w.Name, "something else", since)
			waitState(t, fc, slug, "offline offline ON not running: something else")
			p.OnStartFailed(w.Name, badLine, since)
			waitState(t, fc, slug, notRunningState)

			// The broker restarts without its retained messages.
			fc.rmu.Lock()
			clear(fc.retained)
			fc.rmu.Unlock()
			p.Reconnected()
			waitState(t, fc, slug, notRunningState)
			if v, ok := fc.get("watchglass/" + slug + "/reading"); !ok || v != "25.3" {
				t.Errorf("reading = %q, %v, want the last one kept", v, ok)
			}

			// A Save that fixes it: nothing changes until it has polled.
			p.OnStarted(w.Name)
			settled(t, p)
			if got := fc.state(t, slug); got != notRunningState {
				t.Errorf("before the first poll: %q", got)
			}
			if w.StaleAfter > 0 {
				// Nothing read yet: whether the display is dark isn't
				// known, but the watch runs. Its frames turn Health on.
				p.OnEvent(w.Name, trigger.Event{}, nil)
				p.OnReport(w.Name, Report{Waiting: true, Since: since})
				waitState(t, fc, slug, "offline online ON "+startedAgain)
				p.OnReport(w.Name, Report{Waiting: true, LastClean: since, Since: since})
				settled(t, p)
				if got := fc.state(t, slug); got != "offline online ON "+startedAgain {
					t.Errorf("at the next poll: %q", got)
				}
				p.OnReport(w.Name, Report{Stale: true, Problem: true, Reason: "no reading for 15 min", Since: since})
				waitState(t, fc, slug, "offline online ON no reading for 15 min")
			}
			p.OnEvent(w.Name, trigger.Event{}, nil)
			p.OnReport(w.Name, Report{Since: since})
			waitState(t, fc, slug, "online online OFF")
		})
	}
}

// The start can fail before Sync knows the watch, and both before the
// broker is connected, in any order.
func TestFailedStartBeforeTheBrokerConnects(t *testing.T) {
	watches := startWatches()
	for _, syncFirst := range []bool{true, false} {
		fc := newBrokerFake()
		fc.setDown(true)
		p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
		fail := func() {
			for _, w := range watches {
				p.OnStartFailed(w.Name, badLine, time.Now())
			}
		}
		if !syncFirst {
			fail()
			settled(t, p)
		}
		p.SyncAsync(watches)
		settled(t, p)
		if syncFirst {
			fail()
			settled(t, p)
		}
		if n := len(fc.snapshot()); n != 0 {
			t.Errorf("%d messages while the broker was away", n)
		}
		fc.setDown(false)
		p.Reconnected()
		for _, w := range watches {
			waitState(t, fc, Slug(w.Name), notRunningState)
		}
		p.Close()
	}
}

// More failed starts than the job queue holds are all told, and so is one
// in the moment before watchglass stops.
func TestFailedStartsNeedNoJob(t *testing.T) {
	fc := newBrokerFake()
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	var watches []config.Watch
	for _, name := range strings.Fields("a b c d e f g h i j k l m n o p q r s t u v w x y z") {
		watches = append(watches, testWatch("one-"+name), testWatch("two-"+name))
	}
	p.SyncAsync(watches)
	settled(t, p)
	block, blocked := make(chan struct{}), make(chan struct{})
	p.jobs <- func() { close(blocked); <-block }
	<-blocked
	for _, w := range watches {
		p.OnHealth(w.Name, health.Event{State: "down"}) // fills the queue
	}
	for _, w := range watches {
		p.OnStartFailed(w.Name, badLine, time.Now())
	}
	close(block)
	settled(t, p)
	for _, w := range watches {
		if got := fc.state(t, Slug(w.Name)); got != notRunningState {
			t.Errorf("%s: %q", w.Name, got)
		}
	}
	// The last one, as watchglass stops.
	last := testWatch("last")
	p.SyncAsync(append(watches, last))
	settled(t, p)
	p.OnStartFailed(last.Name, badLine, time.Now())
	p.Close()
	if got := fc.state(t, "last"); got != notRunningState {
		t.Errorf("as watchglass stops: %q", got)
	}
}

// What an earlier run queued (its last reading, Report and health change)
// and the worker only gets to after the start failed must not undo it.
// The readings still count.
func TestFailedStartOutlastsTheOldRunsJobs(t *testing.T) {
	fc := newBrokerFake()
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	defer p.Close()
	w := numericWatch("boiler", "°C", "temperature")
	p.SyncAsync([]config.Watch{w})
	settled(t, p)
	p.OnReport(w.Name, Report{})
	settled(t, p)

	// The worker is stuck (a slow broker) while the old run ends.
	block, blocked := make(chan struct{}), make(chan struct{})
	p.jobs <- func() { close(blocked); <-block }
	<-blocked
	p.OnEvent(w.Name, settle(64, "64.0"), nil)
	p.OnReport(w.Name, Report{Problem: true, Reason: "camera moved 5 px right", Since: time.Now()})
	p.OnHealth(w.Name, health.Event{State: "healthy"})
	p.OnStartFailed(w.Name, badLine, time.Now())
	close(block)
	settled(t, p)
	if got := fc.state(t, "boiler"); got != notRunningState {
		t.Errorf("after the old run's jobs: %q", got)
	}
	if v, _ := fc.get("watchglass/boiler/value"); v != "64" {
		t.Errorf("value = %q, want the old run's last", v)
	}
	for _, pb := range fc.snapshot() {
		if strings.Contains(pb.payload, "camera moved") {
			t.Errorf("published the old run's Report: %s", pb.payload)
		}
	}
}

// Starts that work, one after another as with every Save, publish nothing
// of their own: nothing flickers in Home Assistant. Neither does a failed
// start that the next one follows before the worker gets to it.
func TestStartsThatWorkPublishNothing(t *testing.T) {
	fc := newBrokerFake()
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	defer p.Close()
	watches := startWatches()
	p.SyncAsync(watches)
	settled(t, p)
	for _, w := range watches {
		p.OnStarted(w.Name)
		p.OnEvent(w.Name, settle(25.3, "25.3"), nil)
		p.OnReport(w.Name, Report{})
	}
	settled(t, p)
	fc.reset()
	block, blocked := make(chan struct{}), make(chan struct{})
	p.jobs <- func() { close(blocked); <-block }
	<-blocked
	for _, w := range watches {
		p.OnStarted(w.Name)
		p.OnStartFailed(w.Name, badLine, time.Now())
		p.OnStarted(w.Name)
	}
	close(block)
	settled(t, p)
	for _, w := range watches {
		p.OnEvent(w.Name, settle(25.3, "25.3"), nil)
		p.OnReport(w.Name, Report{Waiting: w.StaleAfter > 0})
	}
	settled(t, p)
	if pubs := fc.snapshot(); len(pubs) != 0 {
		t.Errorf("published %v", pubs)
	}
}

// Deleting a watch that isn't running leaves nothing on the broker, and a
// new watch under its name starts out clean, also when its own start comes
// before the worker has seen the delete.
func TestDeletedWatchThatDidntStartLeavesNothing(t *testing.T) {
	fc := newBrokerFake()
	p := sweeper(fc, mqttCfg(), nil, time.Millisecond)
	defer p.Close()
	p.Reconnected()
	w := numericWatch("boiler", "°C", "temperature")
	other := testWatch("printer")
	p.SyncAsync([]config.Watch{w, other})
	p.OnStartFailed(w.Name, badLine, time.Now())
	waitState(t, fc, "boiler", notRunningState)
	p.SyncAsync([]config.Watch{other})
	pollFor(t, 20*time.Second, func() bool { return !fc.has("watchglass/boiler/problem") })
	settled(t, p)
	fc.rmu.Lock()
	for topic, payload := range fc.retained {
		if strings.Contains(topic, "boiler") || strings.Contains(payload, "boiler") {
			t.Errorf("left on the broker: %s %s", topic, payload)
		}
	}
	fc.rmu.Unlock()

	p.OnStarted(w.Name)
	p.SyncAsync([]config.Watch{other, w})
	settled(t, p)
	if got := fc.state(t, "boiler"); got != "" {
		t.Errorf("a new watch under the name starts with %q", got)
	}
	p.OnEvent(w.Name, settle(1, "1"), nil)
	p.OnReport(w.Name, Report{Since: time.Now()})
	waitState(t, fc, "boiler", "online online OFF")
}

// watchglass was restarted, as after fixing a line in config.yaml: the
// broker still says the watch isn't running. A watch with stale_after that
// has nothing to report yet says so; one with a Report publishes it. When
// the broker's copy says anything else, a watch with stale_after still
// leaves it alone. The copy can arrive before or after the first poll.
func TestRestartAfterAFailedStart(t *testing.T) {
	for _, late := range []bool{false, true} {
		fc := newBrokerFake()
		cfg := mqttCfg()
		if late {
			fc.slow = map[string]time.Duration{cfg.BaseTopic + "/+/problem": 300 * time.Millisecond}
		}
		watches := startWatches()
		left := `{"state":"ON","attributes":{"reason":"not running: ` + badLine + `","since":"2026-12-01T10:00:00Z"}}`
		dark := `{"state":"ON","attributes":{"reason":"no reading for 1 h","since":"2026-12-01T10:00:00Z"}}`
		for _, w := range watches {
			fc.retained["watchglass/"+Slug(w.Name)+"/available"] = "offline"
			fc.retained["watchglass/"+Slug(w.Name)+"/health"] = "offline"
			fc.retained["watchglass/"+Slug(w.Name)+"/problem"] = left
		}
		fc.retained["watchglass/heat-pump/problem"] = dark
		p := NewPublisher(fc, cfg, func(string, ...any) {})
		p.Reconnected()
		p.SyncAsync(watches)
		for _, w := range watches {
			p.OnStarted(w.Name)
			p.OnEvent(w.Name, trigger.Event{}, nil)
			p.OnReport(w.Name, Report{Waiting: w.StaleAfter > 0, Since: time.Now()})
		}
		settled(t, p)
		for _, w := range watches {
			p.OnEvent(w.Name, trigger.Event{}, nil) // the next poll's: Sync may have come after the first
		}
		for _, w := range watches {
			want := "online online OFF"
			switch w.Name {
			case "heat-pump":
				continue
			case "gated-stale":
				want = "offline online ON " + startedAgain
			}
			waitState(t, fc, Slug(w.Name), want)
		}
		settled(t, p)
		if got, _ := fc.get("watchglass/heat-pump/problem"); got != dark {
			t.Errorf("late=%v: heat-pump's Problem = %s, want it left as it was", late, got)
		}
		// And it fails again after all: as at any other time.
		p.OnStartFailed("heat-pump", badLine, time.Now())
		waitState(t, fc, "heat-pump", notRunningState)
		p.Close()
	}
}

// A camera that was down when the start failed is still down after a start
// that works, until a frame is read.
func TestFailedStartKeepsACameraThatIsDown(t *testing.T) {
	fc := newBrokerFake()
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	defer p.Close()
	w := numericWatch("boiler", "°C", "temperature")
	p.SyncAsync([]config.Watch{w})
	settled(t, p)
	p.OnEvent(w.Name, settle(1, "1"), nil)
	p.OnHealth(w.Name, health.Event{State: "down"})
	p.OnReport(w.Name, Report{Down: true})
	p.OnStartFailed(w.Name, badLine, time.Now())
	waitState(t, fc, "boiler", notRunningState)
	p.OnStarted(w.Name)
	p.OnReport(w.Name, Report{Down: true, Since: time.Now()})
	waitState(t, fc, "boiler", "offline offline OFF")
	p.OnHealth(w.Name, health.Event{State: "healthy"})
	p.OnReport(w.Name, Report{Since: time.Now()})
	waitState(t, fc, "boiler", "online online OFF")
}

// A watch that isn't sent to Home Assistant because its name gives the
// same ID as another's is logged once: not again at every Sync and every
// connect, but when the line changes, and when the clash comes back.
func TestNameClashIsLoggedWhenItIsNews(t *testing.T) {
	var logs logRecorder
	fc := newBrokerFake()
	p := NewPublisher(fc, mqttCfg(), logs.logf)
	defer p.Close()
	clashes := func() int { return len(logs.matching("isn't sent to Home Assistant")) }
	list := func(names ...string) {
		var ws []config.Watch
		for _, n := range names {
			ws = append(ws, testWatch(n))
		}
		p.SyncAsync(ws)
		settled(t, p)
	}
	for _, step := range []struct {
		what  string
		names string
		want  int
	}{
		{"the first list", "Meter 1|meter-1", 1},
		{"a save of something else", "Meter 1|meter-1|printer", 1},
		{"a second clash", "Meter 1|meter-1|printer|METER 1", 2},
		{"the first watch renamed: the line names another one", "meter-1|printer|METER 1", 3},
		{"the clash is gone", "meter-1|printer", 3},
		{"and is back", "meter-1|printer|METER 1", 4},
	} {
		list(strings.Split(step.names, "|")...)
		for range 2 {
			p.Reconnected()
			settled(t, p)
		}
		if got := clashes(); got != step.want {
			t.Errorf("%s: %d lines, want %d: %q", step.what, got, step.want, logs.matching("isn't sent"))
		}
	}
}
