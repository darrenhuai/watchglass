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
		{trigger.Hold{Value: 5215, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour}, "held: 5215 kWh is 400 kWh above 4815 kWh, a jump from 5115 kWh"},
		// A misread that has moved on: what jumped was its first value.
		{trigger.Hold{Value: 5235, First: 5215, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour}, "held: 5235 kWh is 420 kWh above 4815 kWh, after a jump from 5115 kWh to 5215 kWh"},
		{trigger.Hold{Value: 4895, First: 4845, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true}, "held: 4895 kWh is 80 kWh above 4815 kWh, after a jump to 4845 kWh, too fast for the meter"},
		// Carried on after a long gap: the misread or the meter.
		{trigger.Hold{Value: 4847.1, First: 4845.1, Last: 4815.1, MaxRise: 5, TooFast: true, OneReading: true, Before: 4845.1}, "held: 4847.1 kWh is 32 kWh above 4815.1 kWh, and may be the same misread as before (4845.1 kWh then)"},
		{trigger.Hold{Value: 5200, First: 5115, Last: 4815, MaxRise: 5, TooFast: true, From: 4875, Before: 5115}, "held: 5200 kWh is 385 kWh above 4815 kWh, and may be the same misread as before (5115 kWh then)"},
		{trigger.Hold{Value: 4830, First: 4825, Last: 4815, MaxRise: 5, TooFast: true, Cut: true, Before: 4825}, "held: 4830 kWh is 15 kWh above 4815 kWh, and may be the same misread as before (4825 kWh then)"},
		{trigger.Hold{Value: 5820, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true, Before: 5815}, "held: 5820 kWh is 1005 kWh above 4815 kWh, and a rise this big always waits for Accept"},
		{trigger.Hold{Value: 5392.6, First: 5392.6, Last: 4816.5, MaxRise: 5, TooFast: true, Over: 90 * time.Second, TooBig: true}, "held: 5392.6 kWh is 576.1 kWh above 4816.5 kWh, and a rise this big always waits for Accept"},
		{trigger.Hold{Value: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true}, "held: 5815 kWh is 1000 kWh above 4815 kWh, too fast for the meter"},
		{trigger.Hold{Value: 4875, Last: 4815, MaxRise: 5, TooFast: true, Cut: true}, "held: 4875 kWh is 60 kWh above 4815 kWh, and another value, too fast for the meter, came before it was confirmed"},
		{trigger.Hold{Value: 5415, Last: 4815, MaxRise: 5, TooBig: true}, "held: 5415 kWh is 600 kWh above 4815 kWh, and a rise this big always waits for Accept"},
		// Too fast only from when 4815.1 was published again, after a dark
		// spell: it was read three days before.
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true, LastRead: 72 * time.Hour},
			"held: 4887.1 kWh is 72 kWh above 4815.1 kWh, which was read 3 days before it was last published; how fast it rose isn't known"},
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true},
			"held: 4887.1 kWh is 72 kWh above 4815.1 kWh; how fast it rose isn't known"},
		{trigger.Hold{Value: 5415.1, First: 5415.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true, LastRead: 72 * time.Hour, TooBig: true},
			"held: 5415.1 kWh is 600 kWh above 4815.1 kWh, and a rise this big always waits for Accept"},
		{trigger.Hold{Value: 5815, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, TooBig: true}, "held: 5815 kWh is 1000 kWh above 4815 kWh, and a rise this big always waits for Accept"},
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

// On a shaky camera the check refines a move's offset many times while
// the camera stays moved. The Problem keeps the offset the move was first
// reported with, so Home Assistant gets one retained reason for the move,
// not one per refinement; a new move (another Since) gets its own.
func TestProblemMovedKeepsTheFirstOffset(t *testing.T) {
	w := staleWatch(0)
	g := newReportRig(t, w)
	moved := time.Date(2026, 11, 11, 13, 30, 0, 0, time.Local)
	with := func(dx, dy float64, since time.Time) {
		sv := drift.Saved{Key: drift.Key(w), Ref: drift.Reference{W: 2, H: 2, Gray: make([]uint8, 4), FrameW: 20, FrameH: 10},
			State: drift.Moved, DX: dx, DY: dy, Since: since}
		g.r.Drift = drift.NewBoard().Tracker(w, driftStore{sv}, func(string, ...any) {})
	}
	g.r.rep.started = g.clock.Now()
	with(14, 0, moved)
	if rp := g.r.buildReport(g.clock.Now()); rp.Reason != "camera moved 14 px right" || !rp.Since.Equal(moved) {
		t.Fatalf("first report: %+v", rp)
	}
	// The same move, refined: a pixel either way on a camera that shakes.
	for _, d := range [][2]float64{{15, 0}, {13, 1}, {14, -1}, {16, 2}} {
		with(d[0], d[1], moved)
		if rp := g.r.buildReport(g.clock.Now()); rp.Reason != "camera moved 14 px right" {
			t.Errorf("refined to %v: reason %q, want the first report's", d, rp.Reason)
		}
	}
	if st := g.r.Drift.Status(); st.DX != 16 || st.DY != 2 {
		t.Errorf("the watch page's offset isn't the refined one: %+v", st)
	}
	later := moved.Add(time.Hour)
	with(0, 9, later)
	if rp := g.r.buildReport(g.clock.Now()); rp.Reason != "camera moved 9 px down" || !rp.Since.Equal(later) {
		t.Errorf("a new move: %+v", rp)
	}
}

// One dark lens on a gated watch: the gate shuts, nothing is read and the
// picture around the box is lost, all at once. The Problem tells that as
// one cause with one span, "gate closed N min", since the gate shut: not
// "no reading for 2 min", then "gate closed 5 min; no reading for 5 min",
// then "gate closed 5 min; box not in view; no reading for 10 min".
func TestGateClosedWithAStaleSpellIsOneProblem(t *testing.T) {
	w := staleWatch(2 * time.Minute)
	g := newReportRig(t, w)
	g.poll("1.8.0", "4815")
	shut := g.clock.Now().Add(10 * time.Second)
	// Stale at 120 s, 110 s after the gate shut; the gate is long closed
	// from 300 s after it shut.
	want := map[int]string{12: "gate closed 1 min", 13: "gate closed 2 min", 30: "gate closed 4 min", 31: "gate closed 5 min", 60: "gate closed 5 min", 61: "gate closed 10 min"}
	reasons := map[string]bool{}
	for i := 1; i <= 61; i++ {
		rp := g.poll("", "")
		if rp.Problem {
			reasons[rp.Reason] = true
		}
		if r, ok := want[i]; ok && (!rp.Problem || rp.Reason != r || !rp.Since.Equal(shut) || !rp.Stale) {
			t.Errorf("%d s shut: %+v, want stale with %q since %v", i*10, rp, r, shut)
		}
	}
	if len(reasons) != 6 { // 1, 2, 3, 4, 5 and 10 min
		t.Errorf("%d reasons in 10 min: %v", len(reasons), reasons)
	}
	// The picture around the box was lost when the gate shut: the same
	// story, so no "box not in view" beside it.
	sv := drift.Saved{Key: drift.Key(w), Ref: drift.Reference{W: 2, H: 2, Gray: make([]uint8, 4), FrameW: 20, FrameH: 10},
		State: drift.Lost, Since: shut.Add(5 * time.Second)}
	g.r.Drift = drift.NewBoard().Tracker(w, driftStore{sv}, func(string, ...any) {})
	if rp := g.r.buildReport(g.clock.Now()); rp.Reason != "gate closed 10 min" || !rp.Since.Equal(shut) {
		t.Errorf("lost with the gate: %+v", rp)
	}
	// Lost long after the gate shut is news of its own.
	sv.Since = shut.Add(8 * time.Minute)
	g.r.Drift = drift.NewBoard().Tracker(w, driftStore{sv}, func(string, ...any) {})
	if rp := g.r.buildReport(g.clock.Now()); rp.Reason != "gate closed 10 min; box not in view" {
		t.Errorf("lost later: %+v", rp)
	}
	g.r.Drift = nil
	if rp := g.poll("1.8.0", "4816"); rp.Problem || rp.Stale {
		t.Errorf("gate open and read: %+v", rp)
	}
}

// A stale spell that was mostly '?' with the gate open (a minute of the
// two stale_after allows), or was already told before the gate shut, is
// a cause of its own, and both are told.
func TestStaleBeforeTheGateShutIsItsOwnCause(t *testing.T) {
	for _, odd := range []int{6, 13} { // 60 s and 130 s of '?' with the gate open
		g := newReportRig(t, staleWatch(2*time.Minute))
		g.poll("1.8.0", "4815")
		clean := g.clock.Now()
		for i := 0; i < odd; i++ {
			g.poll("1.8.0", "?")
		}
		var rp Report
		for i := 0; i < 31; i++ {
			rp = g.poll("", "")
		}
		if rp.Reason != "gate closed 5 min; no reading for 5 min" || !rp.Since.Equal(clean) {
			t.Errorf("%d '?', then the gate: %+v", odd, rp)
		}
	}
}

// A dark lens seldom shuts the gate at the very poll after the last clean
// reading: a frame or two of '?' while the light fades, or a shaky
// camera's odd misread, come first. When the gate shut in the first half
// of the spell, it is the gate's story: one cause, "gate closed N min",
// from the first stale poll on. Live, a 20 s run of '?' before the gate
// shut split it into "no reading for 5 min", then "gate closed 5 min; no
// reading for 5 min".
func TestDarkLensAfterAFewOddReadingsIsOneProblem(t *testing.T) {
	for _, odd := range []int{1, 2, 5} { // 10 s to 50 s of '?' first, stale_after 2 min
		g := newReportRig(t, staleWatch(2*time.Minute))
		g.poll("1.8.0", "4815")
		for i := 0; i < odd; i++ {
			g.poll("1.8.0", "?")
		}
		shut := g.clock.Now().Add(10 * time.Second)
		reasons := map[string]bool{}
		var rp Report
		for i := 0; i < 40; i++ {
			rp = g.poll("", "")
			if !rp.Stale {
				continue
			}
			reasons[rp.Reason] = true
			if !strings.HasPrefix(rp.Reason, "gate closed ") || strings.Contains(rp.Reason, ";") || !rp.Since.Equal(shut) {
				t.Errorf("%d '?' then the gate shut, %d s ago: %+v, want only the gate's cause since %v", odd, (i+1)*10, rp, shut)
				break
			}
		}
		if rp.Reason != "gate closed 5 min" {
			t.Errorf("%d '?' then the gate shut 400 s ago: %q", odd, rp.Reason)
		}
		if len(reasons) == 0 {
			t.Errorf("%d '?': never stale", odd)
		}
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
// current while the display shows 2000 W. Meanwhile the Problem stays on
// with one plain reason, as the Value stays unavailable, and goes off
// with the poll that brings the Value back: before, it went off at the
// first clean poll, so HA showed no problem and no Value at once.
func TestBackFromStaleWaitsForAFreshValue(t *testing.T) {
	for _, c := range []struct {
		name   string
		dark   int // polls of 10 s
		back   int // the clean poll that brings it back
		reason string
	}{
		{"5 min dark", 30, 3, "reading again after no reading for 5 min"},
		{"20 min dark", 120, 5, "reading again after no reading for 20 min"},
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
			spell := g.clock.Now() // the last clean reading
			var rp Report
			for i := 0; i < c.dark; i++ {
				rp = g.poll("x", "")
			}
			if !rp.Stale || !rp.Since.Equal(spell) {
				t.Fatalf("after the dark spell: %+v", rp)
			}
			for i := 1; i <= c.back+2; i++ {
				rp = g.poll("x", "2000")
				if rp.Stale || rp.Waiting {
					t.Fatalf("clean poll %d: %+v", i, rp)
				}
				if i < c.back {
					if !rp.Settling {
						t.Fatalf("clean poll %d: available with %v in force: %+v", i, g.r.Value().Value, rp)
					}
					if !rp.Problem || rp.Reason != c.reason || !rp.Since.Equal(spell) {
						t.Fatalf("clean poll %d: Value unavailable, Problem %+v; want on with %q since %v", i, rp, c.reason, spell)
					}
				}
				if i >= c.back {
					if rp.Settling || rp.Problem {
						t.Fatalf("clean poll %d: still settling or a problem: %+v", i, rp)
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
// still right, and it never goes down. That holds for a counter made by
// its device class alone (energy, water, gas, volume), as the energy
// recipe and a watch set up on the page have it, as much as for one with
// counter: true. Before, the device-class one waited for the median.
func TestCounterBackFromStaleAtOnce(t *testing.T) {
	for _, c := range []struct {
		name    string
		counter bool
		class   string
	}{
		{"device class only", false, "energy"},
		{"counter: true", true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := ungated(staleWatch(2 * time.Minute))
			w.Trigger.Confirm = 3
			w.Counter, w.Unit, w.DeviceClass = c.counter, "kWh", c.class
			if !w.IsCounter() {
				t.Fatal("not a counter")
			}
			g := newReportRig(t, w)
			for i := 0; i < 10; i++ {
				g.poll("x", "4815")
			}
			for i := 0; i < 30; i++ {
				g.poll("x", "")
			}
			if rp := g.poll("x", "4816"); rp.Stale || rp.Settling || rp.Waiting || rp.Problem {
				t.Fatalf("first clean reading: %+v", rp)
			}
		})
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

// pollAfter is poll with the clock moved d (not 10 s) before the poll.
func (g *reportRig) pollAfter(d time.Duration, code, value string) Report {
	g.t.Helper()
	g.clock.Add(d)
	g.src.down = code == "" && value == "down"
	g.src.img = g.p.frame(code, value)
	_, _ = g.r.Tick(context.Background())
	rp, ok := g.r.LastReport()
	if !ok {
		g.t.Fatal("no Report after a poll")
	}
	return rp
}

// With max_interval, a meter that stands still is polled every
// max_interval, so one unreadable frame at a slowed poll comes that long
// after the last clean reading. The least stale_after config takes then
// (max_interval plus interval, here 1m10s) keeps the Value through one
// such frame, and two in a row still make it unavailable. Before, config
// took stale_after equal to max_interval, and that one frame flipped the
// Value off and on again.
func TestOneOddAtASlowedPollKeepsTheValue(t *testing.T) {
	w := ungated(staleWatch(time.Minute))
	w.Interval = config.Duration(10 * time.Second)
	w.MaxInterval = config.Duration(time.Minute)
	c := &config.Config{Watches: []config.Watch{w}}
	if err := c.Validate(); err == nil {
		t.Error("config takes stale_after equal to max_interval")
	}
	w.StaleAfter = config.Duration(70 * time.Second)
	c = &config.Config{Watches: []config.Watch{w}}
	if err := c.Validate(); err != nil {
		t.Fatalf("config refuses stale_after max_interval plus interval: %v", err)
	}
	for _, odd := range []int{1, 2} {
		g := newReportRig(t, w)
		for _, d := range []time.Duration{10, 20, 40, 60, 60, 60} {
			g.pollAfter(d*time.Second, "x", "4815")
		}
		rp := g.pollAfter(time.Minute, "x", "48?5")
		if odd == 1 {
			if rp.Stale || rp.Problem {
				t.Errorf("one '?' a minute after the last clean reading: stale %v, problem %v %q", rp.Stale, rp.Problem, rp.Reason)
			}
			if rp = g.pollAfter(10*time.Second, "x", "4815"); rp.Stale || rp.Problem {
				t.Errorf("the clean poll after it: stale %v, problem %v %q", rp.Stale, rp.Problem, rp.Reason)
			}
			continue
		}
		if rp = g.pollAfter(10*time.Second, "x", "48?5"); !rp.Stale {
			t.Errorf("two '?' in a row, 70 s after the last clean reading: not stale: %+v", rp)
		}
	}
}

// A dark lens on a gated watch is the gate's one cause from the moment it
// goes stale (StaleGateReason, which the web UI shows too) to its end,
// the end included: the polls after the display lights again often read
// '?' (a shaky camera that moved read "?04916" for 8 polls in a live run
// with Home Assistant), and they keep the reason and since Home Assistant
// was last told. Before, the gate's cause was kept for an interval and a
// half, and the rest of the '?' sent "no reading for 5 min" with another
// since. The next clean reading turns the Problem off.
func TestGatedDarkSpellEndsAsTheGates(t *testing.T) {
	for _, short := range []bool{false, true} {
		g := newReportRig(t, staleWatch(2*time.Minute))
		for i := 0; i < 5; i++ {
			g.poll("1.8.0", "4815")
		}
		dark := 40
		if short {
			dark = 20 // the gate isn't long closed yet
		}
		var last Report
		for i := 0; i < dark; i++ {
			rp := g.poll("", "")
			if rp.Stale && rp.StaleGateReason() != rp.Reason {
				t.Fatalf("%d s dark: reason %q, but the web UI would say %q", (i+1)*10, rp.Reason, rp.StaleGateReason())
			}
			last = rp
		}
		if !last.Stale || !strings.HasPrefix(last.Reason, "gate closed ") {
			t.Fatalf("after the dark spell: %+v", last)
		}
		var rp Report
		for i := 0; i < 8; i++ {
			rp = g.poll("1.8.0", "48?5")
			if !rp.Problem || rp.Reason != last.Reason || !rp.Since.Equal(last.Since) {
				t.Fatalf("short=%v: '?' %d as the display lights: problem %v %q since %v, want %q since %v", short, i+1, rp.Problem, rp.Reason, rp.Since, last.Reason, last.Since)
			}
		}
		if rp = g.poll("1.8.0", "4830"); rp.Problem {
			t.Errorf("short=%v: the clean reading after it: problem %q", short, rp.Reason)
		}
	}
}

// A stale spell that is mostly '?' with the gate open is its own cause,
// and so is the '?' that carries on with the gate open for stale_after
// after a gate spell: the display itself can't be read then.
func TestGateSpellDoesNotOutliveTheGate(t *testing.T) {
	g := newReportRig(t, staleWatch(2*time.Minute))
	for i := 0; i < 5; i++ {
		g.poll("1.8.0", "4815")
	}
	for i := 0; i < 20; i++ {
		g.poll("", "")
	}
	var rp Report
	for i := 0; i < 11; i++ {
		rp = g.poll("1.8.0", "48?5")
	}
	if !strings.HasPrefix(rp.Reason, "gate closed ") {
		t.Errorf("'?' for 110 s with the gate open after the gate spell, under stale_after: %q", rp.Reason)
	}
	for i := 0; i < 2; i++ {
		rp = g.poll("1.8.0", "48?5")
	}
	if !strings.Contains(rp.Reason, "no reading for ") || rp.StaleGateReason() != "" {
		t.Errorf("'?' for 130 s with the gate open after the gate spell: %q", rp.Reason)
	}
}
