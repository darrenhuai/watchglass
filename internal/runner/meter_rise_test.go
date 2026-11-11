package runner

import (
	"errors"
	"image"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/fakeclock"
)

// A jump read with no time behind it (a camera that froze and caught up)
// is held as too fast however often it is read; the page's accept for a
// held rise takes it, survives a restart before the next poll, and the
// next reading at it is published. An accept for another value, or below
// the last one, is refused.
func TestHeldRiseAccept(t *testing.T) {
	store := openStore(t)
	g := newRig(t, store)
	w := meterWatch(1, 5)
	r := g.start(w)
	g.show(r, "1234.5", 1)
	ev := g.show(r, "1534.5", 4)
	if ev.HasValue || ev.Held == nil || !ev.Held.TooFast || !ev.Held.OneReading {
		t.Fatalf("frozen-camera jump: %+v %+v", ev, ev.Held)
	}
	if !g.logs.has("held back 1534.5: it is more than max_rise 5 above the last value 1234.5, and it rose 300 in one reading, faster than a meter climbs") {
		t.Errorf("no log line for the too-fast jump: %v", g.logs.lines)
	}
	if err := r.AcceptRise(1300); !errors.Is(err, ErrRiseNotHeld) {
		t.Errorf("AcceptRise(1300) = %v, want ErrRiseNotHeld", err)
	}
	if err := r.AcceptRise(1000); !errors.Is(err, ErrNotHigher) {
		t.Errorf("AcceptRise(1000) = %v, want ErrNotHigher", err)
	}
	if err := r.AcceptLower(1000); !errors.Is(err, ErrNotHeld) {
		t.Errorf("AcceptLower(1000) on a held rise = %v, want ErrNotHeld", err)
	}
	if err := r.AcceptRise(1534.5); err != nil {
		t.Fatalf("AcceptRise: %v", err)
	}
	if st := r.Value(); !st.HasAccepting || st.Accepting != 1534.5 {
		t.Fatalf("Value() after the accept = %+v", st)
	}
	// Restart before the next poll: the accept is kept and taken.
	r = g.start(w)
	if st := r.Value(); !st.HasAccepting || st.Last != 1234.5 {
		t.Fatalf("after restart: %+v", st)
	}
	if ev := g.show(r, "1534.5", 1); !ev.HasValue || ev.Value != 1534.5 {
		t.Fatalf("after the accept: %+v", ev)
	}
	if !g.logs.has("1534.5 accepted as the counter's new value") {
		t.Errorf("no log line for the accept: %v", g.logs.lines)
	}
	if st := r.Value(); st.HasAccepting || st.Held != nil || st.Last != 1534.5 {
		t.Errorf("Value() after the accept was taken = %+v", st)
	}
	if c, _, _ := store.LoadCounter(w.Name); c.HasAccept || c.Last != 1534.5 {
		t.Errorf("saved: %+v", c)
	}
	if ev := g.show(r, "1534.6", 1); !ev.HasValue || ev.Value != 1534.6 {
		t.Fatalf("the climb after the accept: %+v", ev)
	}
	// Again, taken at the next poll with no restart between.
	g.show(r, "1834.6", 3)
	if err := r.AcceptRise(1834.6); err != nil {
		t.Fatalf("AcceptRise: %v", err)
	}
	if ev := g.show(r, "1834.6", 1); !ev.HasValue || ev.Value != 1834.6 {
		t.Fatalf("after the second accept: %+v", ev)
	}
}

// An accept from a page shown while a rise was held, posted after the
// hold ended, is refused; one that lands while the frame that ends the
// hold is read is dropped at the next poll, and a restart doesn't bring
// it back.
func TestStaleAcceptRiseIsRefused(t *testing.T) {
	store := openStore(t)
	g := newRig(t, store)
	w := meterWatch(1, 5)
	r := g.start(w)
	g.show(r, "1240.1", 1)
	g.show(r, "9240.1", 1) // a misread: held, the page offers Accept
	g.show(r, "1240.2", 1) // the display is back
	if err := r.AcceptRise(9240.1); !errors.Is(err, ErrRiseNotHeld) {
		t.Fatalf("AcceptRise on a stale page = %v, want ErrRiseNotHeld", err)
	}

	hook := &hookDisplay{display: g.disp}
	r, err := New(w, &fakeSource{imgs: []image.Image{flat(10, 10, 128)}}, hook, g.notifier, store, g.logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	r.eval.Now = func() time.Time { return g.now }
	g.show(r, "9240.1", 1) // held again
	hook.during = func() {
		if err := r.AcceptRise(9240.1); err != nil {
			t.Errorf("AcceptRise while held: %v", err)
		}
	}
	g.show(r, "1240.3", 1)
	if ev := g.show(r, "9240.1", 1); ev.HasValue || ev.Held == nil {
		t.Fatalf("the stale accept was taken: %+v", ev)
	}
	if st := r.Value(); st.HasAccepting || st.Last != 1240.3 {
		t.Fatalf("Value() = %+v", st)
	}
	if !g.logs.has("9240.1 was accepted, but the counter isn't holding it back any more, so it carries on from its value 1240.3") {
		t.Errorf("no log line for the dropped accept: %v", g.logs.lines)
	}
	r = g.start(w)
	if st := r.Value(); st.HasAccepting || st.Last != 1240.3 {
		t.Fatalf("after a restart: %+v", st)
	}
}

// A rise read right after a restart is timed from when the last value was
// saved (counter_state.updated): watchglass down for a day, the meter's
// jump gets through; restarted at once, the same jump is held as too
// fast.
func TestRiseAfterRestartTimedFromSave(t *testing.T) {
	for _, down := range []time.Duration{24 * time.Hour, 0} {
		store := openStore(t)
		g := newRig(t, store)
		w := meterWatch(1, 5)
		r := g.start(w)
		g.show(r, "1000.0", 1)
		g.now = g.now.Add(down)
		r = g.start(w)
		ev := g.show(r, "1300.0", 3)
		if down > 0 && (!ev.HasValue || ev.Value != 1300) {
			t.Errorf("down %v: the jump wasn't published: %+v", down, ev)
		}
		if down == 0 && (ev.HasValue || ev.Held == nil || !ev.Held.TooFast || ev.Held.OneReading) {
			t.Errorf("restarted at once: the jump wasn't held as too fast: %+v %+v", ev, ev.Held)
		}
	}
}

// The evaluator reads the runner's clock, so a test's fakeclock times a
// counter's rise (and everything else the evaluator times).
func TestEvaluatorReadsTheRunnersClock(t *testing.T) {
	g := newRig(t, openStore(t))
	r, err := New(meterWatch(1, 5), &fakeSource{imgs: []image.Image{flat(10, 10, 128)}}, g.disp, nil, g.store, g.logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r.clock = fakeclock.New(at)
	if got := r.eval.Now(); !got.Equal(at) {
		t.Fatalf("eval.Now() = %v, want the runner's clock %v", got, at)
	}
}

// A rise accepted on the page while the reading that publishes past it is
// read is done with at once: cleared from the store with the save that
// moves the last value past it, and logged as a rise. A restart before the
// next poll then can't take it as a lower value and move the counter
// down (to Home Assistant a drop is a new meter).
func TestRiseAcceptPassedByItselfThenRestart(t *testing.T) {
	store := openStore(t)
	g := newRig(t, store)
	w := meterWatch(1, 5)
	r := g.start(w)
	g.show(r, "1000.0", 1)
	g.now = g.now.Add(time.Hour)
	if ev := g.show(r, "1010.0", 1); ev.Held == nil || ev.Held.TooFast {
		t.Fatalf("want a rise waiting for agreement: %+v %+v", ev, ev.Held)
	}
	hook := &hookDisplay{display: g.disp}
	r.engine = hook
	hook.during = func() {
		if err := r.AcceptRise(1010); err != nil {
			t.Errorf("AcceptRise while held: %v", err)
		}
	}
	if ev := g.show(r, "1012.0", 1); !ev.HasValue || ev.Value != 1012 {
		t.Fatalf("the in-flight reading: %+v", ev)
	}
	if c, _, _ := store.LoadCounter(w.Name); c.HasAccept || c.Last != 1012 {
		t.Fatalf("saved after the counter passed the accept: %+v", c)
	}
	if st := r.Value(); st.HasAccepting || st.Last != 1012 {
		t.Errorf("Value() = %+v", st)
	}
	if !g.logs.has("1010 was accepted, but the counter isn't holding it back any more, so it carries on from its value 1012") {
		t.Errorf("no rise log line for the dropped accept: %v", g.logs.lines)
	}
	if g.logs.has("display is back") {
		t.Errorf("a dropped rise logged as a lower value: %v", g.logs.lines)
	}
	r = g.start(w)
	ev := g.show(r, "1010.5", 1)
	if ev.HasValue || ev.Held == nil || !ev.Held.Lower {
		t.Errorf("after the restart 1010.5 wasn't held as lower: %+v %+v", ev, ev.Held)
	}
	if last, _ := r.eval.CounterLast(); last != 1012 {
		t.Errorf("counter's last = %v after the restart, want 1012", last)
	}
	if g.logs.has("1010 accepted as the counter's new value") {
		t.Errorf("the passed rise was taken after the restart: %v", g.logs.lines)
	}
}

// A counter that stood still for hours saves the time it last published,
// not the time its value last changed, so after a restart a top digit
// misread (004815 read as 008815) is timed from a moment ago and held as
// too fast, as it is without the restart.
func TestIdleCounterRestartHoldsMisread(t *testing.T) {
	store := openStore(t)
	g := newRig(t, store)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	g.show(r, "004815", 3)
	// 8 h standing still, a reading every 30 min (fewer rows than every
	// 30 s; the save is due at each of them all the same).
	for i := 0; i < 8*2; i++ {
		g.now = g.now.Add(30 * time.Minute)
		g.show(r, "004815", 1)
	}
	if c, _, _ := store.LoadCounter(w.Name); g.now.Sub(c.Updated) > time.Minute {
		t.Errorf("saved time %v is %v old after 8 h standing still", c.Updated, g.now.Sub(c.Updated))
	}
	g.now = g.now.Add(30 * time.Second)
	r = g.start(w)
	for i := 0; i < 20; i++ {
		ev := g.show(r, "008815", 1)
		if ev.HasValue && ev.Value != 4815 {
			t.Fatalf("reading %d after the restart published the misread: %+v", i, ev)
		}
		g.now = g.now.Add(30 * time.Second)
	}
	if ev := g.show(r, "004815", 3); !ev.HasValue || ev.Value != 4815 {
		t.Errorf("the meter's own value after the misread: %+v", ev)
	}
}
