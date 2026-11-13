package runner

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/fakeclock"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// flaky serves the panel's frame, or fails like a camera that is down.
type flaky struct {
	img  image.Image
	down bool
}

func (f *flaky) Grab(ctx context.Context) (image.Image, error) {
	if f.down {
		return nil, errors.New("connection refused")
	}
	return f.img, nil
}

// reportRig is a gated seven-segment value watch on a panel (the gate box
// is the left half, the value the right), on a fake clock, that keeps
// every Report the runner hands over.
type reportRig struct {
	t       *testing.T
	p       *panel
	src     *flaky
	clock   *fakeclock.Clock
	r       *Runner
	reports []Report
}

func newReportRig(t *testing.T, w config.Watch) *reportRig {
	t.Helper()
	return newReportRigOn(t, w, openStore(t), time.Date(2026, 11, 11, 14, 0, 0, 0, time.Local))
}

// newReportRigOn is newReportRig on store, with the fake clock at start.
func newReportRigOn(t *testing.T, w config.Watch, store *history.Store, start time.Time) *reportRig {
	t.Helper()
	p := newPanel()
	g := &reportRig{t: t, p: p, src: &flaky{}, clock: fakeclock.New(start)}
	r, err := New(w, g.src, &panelOCR{p: p}, nil, store, func(string, ...any) {})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.clock = g.clock
	r.eval.Now = g.clock.Now
	r.OnReport = func(rp Report) { g.reports = append(g.reports, rp) }
	g.r = r
	return g
}

// staleWatch is a seven-segment value watch, gated on 1.8.0, polled every
// 10 s, that goes stale after 2 min.
func staleWatch(stale time.Duration) config.Watch {
	w := gatedWatch(config.Trigger{Type: "value", Confirm: 1}, `^1\.8\.0$`)
	w.Engine = "sevenseg"
	w.Notify = nil
	w.Unit = "W"
	w.Interval = config.Duration(10 * time.Second)
	w.StaleAfter = config.Duration(stale)
	return w
}

// poll moves the clock 10 s and polls once with code and value on the
// display ("" for down: the grab fails), and returns the Report after it.
func (g *reportRig) poll(code, value string) Report {
	g.t.Helper()
	g.clock.Add(10 * time.Second)
	g.src.down = code == "" && value == "down"
	g.src.img = g.p.frame(code, value)
	_, _ = g.r.Tick(context.Background())
	rp, ok := g.r.LastReport()
	if !ok {
		g.t.Fatal("no Report after a poll")
	}
	return rp
}

// M2.2: with stale_after 2m the watch goes stale after two minutes with no
// clean reading, whatever fills them: a '?', a letter on a value watch, a
// blank frame, a closed gate and a failed grab all leave the timer
// running. The next clean reading resets it at once.
func TestStaleTimer(t *testing.T) {
	g := newReportRig(t, staleWatch(2*time.Minute))
	if rp := g.poll("1.8.0", "4815"); rp.Stale || rp.Waiting || rp.Problem {
		t.Fatalf("after a clean reading: %+v", rp)
	}
	clean := g.clock.Now()
	// 11 polls of 10 s, 1 min 50 s: not stale yet.
	bad := []struct{ code, value string }{
		{"1.8.0", "48?5"}, {"1.8.0", "E4"}, {"1.8.0", ""}, {"2.8.0", "4815"}, {"", "down"},
		{"1.8.0", "?"}, {"2.8.0", "9999"}, {"", "down"}, {"1.8.0", ""}, {"1.8.0", "OFF"}, {"1.8.0", "4?15"},
	}
	for i, b := range bad {
		if rp := g.poll(b.code, b.value); rp.Stale || rp.Problem {
			t.Fatalf("poll %d (%q %q), %v after the clean reading: stale already: %+v", i, b.code, b.value, g.clock.Now().Sub(clean), rp)
		}
	}
	// Two minutes: stale, with the reason and since the clean reading.
	rp := g.poll("2.8.0", "4815")
	if !rp.Stale || !rp.Problem || rp.Reason != "no reading for 2 min" || !rp.Since.Equal(clean) || !rp.LastClean.Equal(clean) {
		t.Fatalf("2 min after the last clean reading: %+v", rp)
	}
	for i := 0; i < 60; i++ { // ten more minutes of '?'
		rp = g.poll("1.8.0", "?")
	}
	if !rp.Stale || rp.Reason != "no reading for 10 min" {
		t.Fatalf("12 min after: %+v", rp)
	}
	// The reason counts up in steps (reasonSpan): 2, 3, 4, 5 and 10 min,
	// so Home Assistant records five stale Reports in these ten minutes,
	// not one a minute.
	n := 0
	for _, r := range g.reports {
		if r.Stale {
			n++
		}
	}
	if n != 5 {
		t.Errorf("%d stale Reports handed over, want one per step (5): %+v", n, g.reports)
	}
	// One clean reading brings it back.
	rp = g.poll("1.8.0", "4816")
	if rp.Stale || rp.Problem || rp.Reason != "" || !rp.Since.Equal(g.clock.Now()) {
		t.Fatalf("after a clean reading: %+v", rp)
	}
	if v := g.r.Value(); !v.HasValue || v.Value != 4816 {
		t.Errorf("value = %+v", v)
	}
}

// Without stale_after nothing changes: a display dark for an hour keeps
// the watch available with its last value, as in v0.1.13.
func TestNoStaleAfterNeverStale(t *testing.T) {
	g := newReportRig(t, staleWatch(0))
	g.poll("1.8.0", "4815")
	for i := 0; i < 360; i++ {
		if rp := g.poll("1.8.0", ""); rp.Stale || rp.Waiting || rp.Problem {
			t.Fatalf("poll %d: %+v", i, rp)
		}
	}
	if len(g.reports) != 1 {
		t.Errorf("Reports handed over: %+v, want only the first", g.reports)
	}
	if v := g.r.Value(); !v.HasValue || v.Value != 4815 {
		t.Errorf("value = %+v", v)
	}
}

// After a start with stale_after set and nothing clean read yet, the
// watch is Waiting until stale_after has passed: a display that was dark
// before the restart isn't shown as fresh for two minutes.
func TestStaleWaitsAfterStart(t *testing.T) {
	g := newReportRig(t, staleWatch(2*time.Minute))
	// The first poll is the start; the 12th is 1 min 50 s after it.
	start := g.clock.Now().Add(10 * time.Second)
	for i := 0; i < 12; i++ {
		if rp := g.poll("1.8.0", ""); !rp.Waiting || rp.Stale {
			t.Fatalf("poll %d: %+v, want waiting", i, rp)
		}
	}
	rp := g.poll("1.8.0", "")
	if rp.Waiting || !rp.Stale || !rp.Since.Equal(start) {
		t.Fatalf("2 min after the start: %+v", rp)
	}
	if rp = g.poll("1.8.0", "4815"); rp.Waiting || rp.Stale {
		t.Fatalf("after a clean reading: %+v", rp)
	}
	// A clean first reading ends the wait at once.
	g = newReportRig(t, staleWatch(2*time.Minute))
	if rp := g.poll("1.8.0", "4815"); rp.Waiting || rp.Stale {
		t.Fatalf("a clean first reading: %+v", rp)
	}
}

// M2.1: a down camera is in the Report at once (Health off), and is no
// Problem of its own.
func TestReportDown(t *testing.T) {
	w := staleWatch(0)
	w.HealthAfter = 2
	g := newReportRig(t, w)
	g.poll("1.8.0", "4815")
	g.poll("", "down")
	rp := g.poll("", "down")
	if !rp.Down || rp.Problem {
		t.Fatalf("down: %+v", rp)
	}
	if rp = g.poll("1.8.0", "4815"); rp.Down {
		t.Fatalf("back: %+v", rp)
	}
}

// M2.3: a counter holding a lower value turns the Problem on with the
// values and unit, and the next published value turns it off.
func TestProblemHeldLower(t *testing.T) {
	w := staleWatch(0)
	w.Gate = nil
	w.Region = config.Region{X: 0.5, Y: 0, W: 0.5, H: 1}
	w.Counter, w.Unit, w.DeviceClass = true, "kWh", "energy"
	g := newReportRig(t, w)
	g.poll("x", "4815")
	rp := g.poll("x", "4790")
	if !rp.Problem || rp.Reason != "held: 4790 kWh is lower than 4815 kWh" || !rp.Since.Equal(g.r.Value().HeldSince) {
		t.Fatalf("held: %+v (held since %v)", rp, g.r.Value().HeldSince)
	}
	if rp = g.poll("x", "4816"); rp.Problem || rp.Reason != "" {
		t.Fatalf("published again: %+v", rp)
	}
}

// M2.3: a held rise says how far it is above the last value.
func TestHeldReasons(t *testing.T) {
	w := config.Watch{Unit: "kWh"}
	for _, c := range []struct {
		h    trigger.Hold
		want string
	}{
		{trigger.Hold{Value: 4790, Last: 4815, Lower: true}, "held: 4790 kWh is lower than 4815 kWh"},
		{trigger.Hold{Value: 5115, Last: 4815, MaxRise: 20}, "held: 5115 kWh is more than 20 kWh above 4815 kWh"},
		{trigger.Hold{Value: 5115, Last: 4815, MaxRise: 20, TooFast: true, OneReading: true}, "held: 5115 kWh is 300 kWh above 4815 kWh, too fast for the meter"},
	} {
		if got := heldReason(c.h, w); got != c.want {
			t.Errorf("heldReason(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
	if got := heldReason(trigger.Hold{Value: 2, Last: 3, Lower: true}, config.Watch{}); got != "held: 2 is lower than 3" {
		t.Errorf("no unit: %q", got)
	}
}

// M2.3: a gate closed past the long-closed rule (health_after polls and
// GateLongAfter) turns the Problem on, "gate closed 5 min", since the
// first closed poll; the gate opening turns it off.
func TestProblemGateClosed(t *testing.T) {
	g := newReportRig(t, staleWatch(0))
	g.poll("1.8.0", "4815")
	first := g.clock.Now().Add(10 * time.Second)
	var rp Report
	// 30 closed polls, up to 4 min 50 s after the first.
	for i := 0; i < 30; i++ {
		if rp = g.poll("2.8.0", "9999"); rp.Problem {
			t.Fatalf("closed poll %d: %+v", i, rp)
		}
	}
	rp = g.poll("2.8.0", "9999") // 5 min: long
	if !rp.Problem || rp.Reason != "gate closed 5 min" || !rp.Since.Equal(first) {
		t.Fatalf("gate long closed: %+v (gate %+v)", rp, g.r.Gate())
	}
	for i := 0; i < 12; i++ {
		rp = g.poll("2.8.0", "9999")
	}
	if rp.Reason != "gate closed 5 min" {
		t.Fatalf("later: %+v", rp)
	}
	for i := 0; i < 18; i++ { // 10 min
		rp = g.poll("2.8.0", "9999")
	}
	if rp.Reason != "gate closed 10 min" || !rp.Since.Equal(first) {
		t.Fatalf("10 min: %+v", rp)
	}
	if rp = g.poll("1.8.0", "4816"); rp.Problem {
		t.Fatalf("gate open: %+v", rp)
	}
}

// driftStore hands the tracker a saved check that says the picture moved.
type driftStore struct{ sv drift.Saved }

func (d driftStore) LoadDrift(string) (drift.Saved, bool, error) { return d.sv, true, nil }
func (d driftStore) SaveDrift(string, drift.Saved) error         { return nil }

// M2.3: a moved camera, and a box not in view, are Problems with the
// offset in words, since the move was seen. With a stale reading too, the
// reason says both and since is the earlier.
func TestProblemMoved(t *testing.T) {
	w := staleWatch(2 * time.Minute)
	g := newReportRig(t, w)
	moved := time.Date(2026, 11, 11, 13, 30, 0, 0, time.Local)
	sv := drift.Saved{Key: drift.Key(w), Ref: drift.Reference{W: 2, H: 2, Gray: make([]uint8, 4), FrameW: 20, FrameH: 10},
		State: drift.Moved, DX: 10, DY: 4, Since: moved}
	g.r.Drift = drift.NewBoard().Tracker(w, driftStore{sv}, func(string, ...any) {})
	g.r.rep.started = g.clock.Now()
	rp := g.r.buildReport(g.clock.Now())
	if !rp.Problem || rp.Reason != "camera moved 10 px right, 4 px down" || !rp.Since.Equal(moved) {
		t.Fatalf("moved: %+v", rp)
	}
	rp = g.r.buildReport(g.clock.Now().Add(3 * time.Minute))
	if rp.Reason != "camera moved 10 px right, 4 px down; no reading for 3 min" || !rp.Since.Equal(moved) {
		t.Fatalf("moved and stale: %+v", rp)
	}
	sv.State, sv.Since = drift.Lost, moved.Add(time.Minute)
	g.r.Drift = drift.NewBoard().Tracker(w, driftStore{sv}, func(string, ...any) {})
	if rp = g.r.buildReport(g.clock.Now()); rp.Reason != "box not in view" || !rp.Since.Equal(sv.Since) {
		t.Fatalf("lost: %+v", rp)
	}
}

func TestForText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45 s", 2 * time.Minute: "2 min", 12*time.Minute + 59*time.Second: "12 min",
		119 * time.Minute: "119 min", 3 * time.Hour: "3 h", 50 * time.Hour: "2 days",
	} {
		if got := ForText(d); got != want {
			t.Errorf("ForText(%v) = %q, want %q", d, got, want)
		}
	}
	if strings.Contains(ForText(time.Hour), "—") {
		t.Error("no dashes")
	}
}

// The Problem's reason counts in steps that grow, so Home Assistant
// records a dozen attribute changes in the first hour instead of sixty.
func TestReasonSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second: "10 s", 40 * time.Second: "30 s", 2*time.Minute + 59*time.Second: "2 min",
		5 * time.Minute: "5 min", 9 * time.Minute: "5 min", 12 * time.Minute: "10 min", 17 * time.Minute: "15 min",
		44 * time.Minute: "30 min", 59 * time.Minute: "45 min", 61 * time.Minute: "1 h", 119 * time.Minute: "1 h",
		3 * time.Hour: "3 h", 50 * time.Hour: "2 days",
	} {
		if got := reasonSpan(d); got != want {
			t.Errorf("reasonSpan(%v) = %q, want %q", d, got, want)
		}
	}
	seen := map[string]bool{}
	for d := time.Minute; d < time.Hour; d += time.Second {
		seen[reasonSpan(d)] = true
	}
	if len(seen) != 10 {
		t.Errorf("%d different reasons in the first hour, want 10: %v", len(seen), seen)
	}
}

// ungated is staleWatch without its gate: the value box is the right half.
func ungated(w config.Watch) config.Watch {
	w.Gate = nil
	w.Region = config.Region{X: 0.5, Y: 0, W: 0.5, H: 1}
	return w
}

// M2.2: back from a stale spell, the watch stays unavailable (Settling)
// until the value in force comes from readings taken since: with confirm
// 3 the median of five keeps the old 9 W for two clean polls after a
// short spell, and has no value at all for four after a long one (the
// window is forgotten). Home Assistant must never get 9 W back as
// current while the display shows 2000 W.
func TestBackFromStaleWaitsForAFreshValue(t *testing.T) {
	for _, c := range []struct {
		name string
		dark int // polls of 10 s
		back int // the clean poll that brings it back
	}{
		{"5 min dark", 30, 3},
		{"20 min dark", 120, 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := ungated(staleWatch(2 * time.Minute))
			w.Trigger.Confirm = 3
			g := newReportRig(t, w)
			for i := 0; i < 10; i++ {
				g.poll("x", "9")
			}
			if v := g.r.Value(); !v.HasValue || v.Value != 9 {
				t.Fatalf("value = %+v", v)
			}
			var rp Report
			for i := 0; i < c.dark; i++ {
				rp = g.poll("x", "")
			}
			if !rp.Stale {
				t.Fatalf("after the dark spell: %+v", rp)
			}
			for i := 1; i <= c.back+2; i++ {
				rp = g.poll("x", "2000")
				if rp.Stale || rp.Waiting || rp.Problem {
					t.Fatalf("clean poll %d: %+v", i, rp)
				}
				if i < c.back && !rp.Settling {
					t.Fatalf("clean poll %d: available with %v in force: %+v", i, g.r.Value().Value, rp)
				}
				if i >= c.back {
					if rp.Settling {
						t.Fatalf("clean poll %d: still settling: %+v", i, rp)
					}
					if v := g.r.Value(); v.Value != 2000 {
						t.Fatalf("clean poll %d: back with %v in force", i, v.Value)
					}
				}
			}
		})
	}
}

// A counter comes back with the first clean reading: its last total is
// still right, and it never goes down.
func TestCounterBackFromStaleAtOnce(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	w.Trigger.Confirm = 3
	w.Counter, w.Unit, w.DeviceClass = true, "kWh", "energy"
	g := newReportRig(t, w)
	for i := 0; i < 10; i++ {
		g.poll("x", "4815")
	}
	for i := 0; i < 30; i++ {
		g.poll("x", "")
	}
	if rp := g.poll("x", "4816"); rp.Stale || rp.Settling || rp.Waiting {
		t.Fatalf("first clean reading: %+v", rp)
	}
}

// A text watch settles a new text after confirm readings of it: until then
// the Reading in force is the one from before the spell.
func TestTextBackFromStaleWaitsForSettled(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	w.Trigger = config.Trigger{Type: "ocr_changed", Confirm: 3}
	g := newReportRig(t, w)
	for i := 0; i < 5; i++ {
		g.poll("x", "12")
	}
	for i := 0; i < 15; i++ {
		g.poll("x", "")
	}
	for i := 1; i <= 3; i++ {
		rp := g.poll("x", "34")
		if want := i < 3; rp.Settling != want || rp.Stale {
			t.Fatalf("clean poll %d: %+v, want settling %v", i, rp, want)
		}
	}
}

// After a start with stale_after set, Waiting lasts until the first value
// read since the start is in force, not just the first clean reading.
func TestStartWaitsForAFreshValue(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	w.Trigger.Confirm = 3
	g := newReportRig(t, w)
	for i := 1; i <= 5; i++ {
		rp := g.poll("x", "2000")
		if want := i < 5; rp.Waiting != want || rp.Stale || rp.Settling {
			t.Fatalf("poll %d: %+v, want waiting %v", i, rp, want)
		}
	}
}

// A healthy watch reading the same value hands over one Report, not one
// per poll: the last clean reading's time moves on every poll, but it is
// for the web UI only, and every Report queues a publish for Home
// Assistant.
func TestSteadyPollsHandOverOneReport(t *testing.T) {
	for _, sa := range []time.Duration{0, 2 * time.Minute} {
		g := newReportRig(t, ungated(staleWatch(sa)))
		for i := 0; i < 50; i++ {
			g.poll("x", "4815")
		}
		if len(g.reports) != 1 {
			t.Errorf("stale_after %v: 50 clean polls handed over %d Reports, want 1", sa, len(g.reports))
		}
		if rp, _ := g.r.LastReport(); !rp.LastClean.Equal(g.clock.Now()) {
			t.Errorf("stale_after %v: LastReport's LastClean = %v, want the last poll %v", sa, rp.LastClean, g.clock.Now())
		}
	}
}

// darkHistory records what a watch read before a restart, in wall time as
// the runner records it: a clean 4815 at clean, then a blank display every
// 10 s until last.
func darkHistory(t *testing.T, store *history.Store, name string, clean, last time.Time) {
	t.Helper()
	if err := store.RecordValue(name, clean, "4815", 4815, false); err != nil {
		t.Fatal(err)
	}
	for ts := clean.Add(10 * time.Second); !ts.After(last); ts = ts.Add(10 * time.Second) {
		if err := store.Record(name, ts, "", false); err != nil {
			t.Fatal(err)
		}
	}
}

// A restart while the display is dark keeps the time of the last clean
// reading from before it: the first dark poll after the restart is stale
// at once, since then, as Home Assistant's retained Problem already says,
// and when the display reads again the Problem goes off at that poll, not
// at the restart.
func TestRestartWhileDarkKeepsSince(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	store := openStore(t)
	now := time.Now().Truncate(time.Second)
	clean := now.Add(-3*time.Minute - 20*time.Second)
	darkHistory(t, store, w.Name, clean, now.Add(-15*time.Second))
	g := newReportRigOn(t, w, store, now)
	rp := g.poll("x", "")
	if !rp.Stale || !rp.Problem || !rp.Since.Equal(clean) || !rp.LastClean.Equal(clean) || rp.Reason != "no reading for 3 min" {
		t.Fatalf("first dark poll after the restart: %+v, want stale since %v", rp, clean)
	}
	rp = g.poll("x", "4816")
	if rp.Stale || rp.Problem || !rp.Since.Equal(g.clock.Now()) {
		t.Fatalf("back: %+v, want off since %v", rp, g.clock.Now())
	}
}

// The last clean reading is only carried over a short stop, within the
// window a restart trusts the saved state for, and only while the watch
// looks at the same thing: otherwise the restart starts the clock, as
// before, and the time watchglass was off isn't counted.
func TestRestartStartsFreshAfterLongStop(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	now := time.Now().Truncate(time.Second)

	store := openStore(t)
	darkHistory(t, store, w.Name, now.Add(-40*time.Minute), now.Add(-20*time.Minute))
	g := newReportRigOn(t, w, store, now)
	if rp := g.poll("x", ""); rp.Stale || !rp.Waiting {
		t.Fatalf("after a 20 min stop: %+v, want waiting", rp)
	}

	store = openStore(t)
	darkHistory(t, store, w.Name, now.Add(-4*time.Minute), now.Add(-15*time.Second))
	if err := store.SaveTriggerState(w.Name, history.TriggerState{Fingerprint: "another region"}); err != nil {
		t.Fatal(err)
	}
	g = newReportRigOn(t, w, store, now)
	if rp := g.poll("x", ""); rp.Stale || !rp.Waiting {
		t.Fatalf("after the region changed: %+v, want waiting", rp)
	}

	// Without stale_after nothing is read back.
	store = openStore(t)
	darkHistory(t, store, w.Name, now.Add(-4*time.Minute), now.Add(-15*time.Second))
	g = newReportRigOn(t, ungated(staleWatch(0)), store, now)
	if !g.r.rep.lastClean.IsZero() {
		t.Fatalf("stale_after off: lastClean = %v", g.r.rep.lastClean)
	}
}

// After a start the Problem is off since the poll that first tells Home
// Assistant so, not since the start: HA may still show the Problem it had
// before the restart until the watch is no longer Waiting.
func TestOffSinceIsWhenHomeAssistantHearsIt(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	w.Trigger.Confirm = 3
	g := newReportRigOn(t, w, openStore(t), time.Now().Truncate(time.Second))
	for i := 1; i <= 4; i++ {
		g.poll("x", "2000")
	}
	rp := g.poll("x", "2000")
	if rp.Waiting || rp.Problem || !rp.Since.Equal(g.clock.Now()) {
		t.Fatalf("first Report HA acts on: %+v, want off since %v", rp, g.clock.Now())
	}
	// Without stale_after the first poll is told at once.
	g = newReportRig(t, ungated(staleWatch(0)))
	first := g.poll("x", "2000")
	g.poll("x", "2000")
	if rp, _ := g.r.LastReport(); !rp.Since.Equal(first.Since) || !first.Since.Equal(g.clock.Now().Add(-10*time.Second)) {
		t.Fatalf("since moved: first %+v, now %+v", first, rp)
	}
}
