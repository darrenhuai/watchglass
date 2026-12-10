package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
)

// A dark lens on a gated watch shuts the gate and hides the picture around
// the box at the same poll. Home Assistant's Problem tells that as the
// gate's one cause, and the watch list does too: the gate tag, without a
// "not in view" mark beside it. A box out of view that Problem names apart
// from the gate, and a camera that really moved, still show their mark.
// Before, the list showed "not in view" beside "gate closed 12 min" while
// Problem said only "gate closed 12 min".
func TestListLeavesTheDarkLensToTheGate(t *testing.T) {
	s, _ := newMeterServer(t)
	s.sup.NewSource = func(config.Watch) (source.Source, error) { return stillSource{}, nil }
	s.mu.Lock()
	s.cfg.Watches[0].StaleAfter = config.Duration(2 * time.Minute)
	s.cfg.Watches[0].Gate = &config.Gate{Region: obisGate, Pattern: `^1\.8\.0$`}
	s.mu.Unlock()
	now := time.Now()
	var rp runner.Report
	s.reportOf = func(string) (runner.Report, bool) { return rp, true }
	var gs runner.GateStatus
	s.gateOf = func(string) (runner.GateStatus, bool) { return gs, true }
	wc, _ := s.findWatch("meter")
	if err := s.sup.Start(context.Background(), wc); err != nil {
		t.Fatal(err)
	}
	long := runner.GateStatus{Gated: true, HasRead: true, ClosedSince: now.Add(-12 * time.Minute), ClosedPolls: 72, Long: true}
	short := runner.GateStatus{Gated: true, HasRead: true, ClosedSince: now.Add(-3*time.Minute - 10*time.Second), ClosedPolls: 19}
	open := runner.GateStatus{Gated: true, HasRead: true, Open: true}
	lost := drift.Status{State: drift.Lost, Since: now.Add(-12 * time.Minute)}
	moved := drift.Status{State: drift.Moved, DX: 16, DY: -8, FrameW: 640, FrameH: 480, Since: now.Add(-12 * time.Minute)}
	for _, c := range []struct {
		name string
		gate runner.GateStatus
		pos  drift.Status
		rp   runner.Report
		tag  string // the gate's tag in the row, "" for none
		mark string // the position mark, "" for none
	}{
		{"gate closed for long, the lens is the gate's", long, lost,
			runner.Report{Stale: true, Problem: true, LastClean: now.Add(-12 * time.Minute), Reason: "gate closed 10 min"},
			"gate closed 12 min", ""},
		{"gate closed a few minutes, the stale spell and the lens are the gate's", short, lost,
			runner.Report{Stale: true, Problem: true, LastClean: now.Add(-3*time.Minute - 20*time.Second), Reason: "gate closed 3 min"},
			"gate closed 3 min", ""},
		{"box out of view apart from the gate", long, lost,
			runner.Report{Stale: true, Problem: true, LastClean: now.Add(-12 * time.Minute), Reason: "gate closed 10 min; box not in view"},
			"gate closed 12 min", "not in view"},
		{"camera moved while the gate is closed", long, moved,
			runner.Report{Stale: true, Problem: true, LastClean: now.Add(-12 * time.Minute), Reason: "gate closed 10 min; camera moved 16 px right, 8 px up"},
			"gate closed 12 min", "camera moved"},
		{"box out of view, gate open", open, lost,
			runner.Report{Problem: true, LastClean: now, Reason: "box not in view"},
			"", "not in view"},
	} {
		// The first case runs on the row with no reading yet too.
		gs, rp = c.gate, c.rp
		s.sup.Drift.Set("meter", c.pos)
		for _, reading := range []bool{false, true} {
			if !reading && c.name != "gate closed for long, the lens is the gate's" {
				continue
			}
			if reading {
				s.reg.Add("meter", state.Sample{TS: now, Reading: "004521.7", PNG: []byte("png")})
			}
			_, index := get(t, s.Handler(), "/")
			if c.tag != "" && !strings.Contains(index, ">"+c.tag+"</span>") {
				t.Errorf("%s (reading %v): no %q tag:\n%s", c.name, reading, c.tag, index)
			}
			for _, m := range []string{"not in view", "camera moved"} {
				if has := strings.Contains(index, `drift-mark" title=`) && strings.Contains(index, ">"+m+"</span>"); has != (m == c.mark) {
					t.Errorf("%s (reading %v): %q mark shown %v, want %v:\n%s", c.name, reading, m, has, m == c.mark, index)
				}
			}
		}
	}
	// A watch in error (the camera stopped answering after the lens went
	// dark) shows no gate tag, so the row keeps its "not in view" mark.
	gs, rp = long, runner.Report{Stale: true, Problem: true, LastClean: now.Add(-12 * time.Minute), Reason: "gate closed 10 min"}
	s.sup.Drift.Set("meter", lost)
	s.reg.SetHealth("meter", state.Health{Down: true, Message: "stream unreachable after 3 consecutive failures: refused", Since: now})
	_, index := get(t, s.Handler(), "/")
	if !strings.Contains(index, "tag-error") || strings.Contains(index, ">gate closed 12 min</span>") {
		t.Fatalf("the row isn't the error row:\n%s", index)
	}
	if !strings.Contains(index, `drift-mark" title=`) || !strings.Contains(index, ">not in view</span>") {
		t.Errorf("the error row leaves out the \"not in view\" mark with no gate tag beside it:\n%s", index)
	}
}
