package runner

import (
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
)

// "Move the box with it" saves the box moved by the measured offset and
// restarts the watch. The region is part of the fingerprint, so the
// restart used to start fresh: a condition that fired before the camera
// was bumped, and still held, fired again inside its 1 h cooldown
// (A1's TestA1MoveBoxRestartRefires). CarryState hands the saved state to
// the moved box; a box changed by hand still starts fresh.
func TestMoveBoxCarriesTheTriggerState(t *testing.T) {
	store := openStore(t)
	g := newGateRig(t, store)
	w := gatedWatch(config.Trigger{Type: "numeric", Op: "gt", Threshold: 50, Confirm: 2, Cooldown: config.Duration(time.Hour)}, "")
	w.Gate = nil
	w.Region = config.Region{X: 0.5, Y: 0, W: 0.4, H: 1}
	r := g.start(w)
	g.show(r, "", "60")
	if ev := g.show(r, "", "61"); !ev.Fired {
		t.Fatalf("didn't fire: %+v", ev)
	}
	// The check measured 1 px right on a 20 px frame; the button moves
	// the box by that.
	moved := w
	moved.Region = drift.Shifted(w.Region, drift.Status{State: drift.Moved, DX: 1, FX: 1, FrameW: 20, FrameH: 10})
	if moved.Region == w.Region || Fingerprint(moved) == Fingerprint(w) {
		t.Fatalf("the move changed nothing: %+v", moved.Region)
	}
	if err := CarryState(store, w, moved); err != nil {
		t.Fatal(err)
	}
	r2 := g.start(moved)
	for i := 0; i < 3; i++ {
		if ev := g.show(r2, "", "62"); ev.Fired {
			t.Fatalf("after Move the box with it the same condition fired again inside its cooldown: %+v", ev)
		}
	}
	if !g.logs.has("carrying on from before the restart") {
		t.Errorf("the moved box didn't carry on; log:\n%q", g.logs.lines)
	}
	// A region changed by hand is another question: fresh, and the
	// condition that holds fires as news.
	byHand := moved
	byHand.Region.Y, byHand.Region.H = 0.1, 0.8
	r3 := g.start(byHand)
	fired := 0
	for i := 0; i < 3; i++ {
		if ev := g.show(r3, "", "62"); ev.Fired {
			fired++
		}
	}
	if fired != 1 {
		t.Errorf("a box changed by hand fired %d times, want once (it starts fresh)", fired)
	}
	// Carrying a row that is about another question changes nothing.
	if err := CarryState(store, w, moved); err != nil {
		t.Fatal(err)
	}
	row, _, _ := store.LoadTriggerState(w.Name)
	if row.Fingerprint != Fingerprint(byHand) {
		t.Errorf("a stale carry rewrote the row: %q, want the hand-changed box's", row.Fingerprint)
	}
}
