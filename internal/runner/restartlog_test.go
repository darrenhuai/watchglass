package runner

import (
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/history"
)

// After a restart, the log says what becomes of a fire whose alert may not
// have gone out, and it is what happens: a match or number watch whose
// condition still holds fires again; a change watch starts fresh, takes
// its first reading as the one to compare with, and never sends it.
func TestRestartLogSaysWhatBecomesOfAnUnsentAlert(t *testing.T) {
	cases := []struct {
		name          string
		tr            config.Trigger
		before, fired string
		again         bool
	}{
		{"ocr_match", config.Trigger{Type: "ocr_match", Pattern: "(?i)print complete", Confirm: 2, Cooldown: tenMin}, "PRINTING 90%", "PRINT COMPLETE", true},
		{"numeric", config.Trigger{Type: "numeric", Op: "gt", Threshold: 25, Confirm: 2, Cooldown: tenMin}, "24.9", "25.3", true},
		{"ocr_changed", config.Trigger{Type: "ocr_changed", Confirm: 2, Cooldown: tenMin}, "IDLE", "PRINT COMPLETE", false},
	}
	const (
		resent  = "may not have gone out, so a condition that still holds is reported again"
		dropped = "may not have gone out, and it isn't sent again: after a restart a change watch compares with its first new reading"
	)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t, openStore(t))
			w := textWatch(c.tr)
			bad := &failingNotifier{}
			r1 := g.startWith(w, bad)
			g.show(r1, c.before, 2)
			if ev := g.show(r1, c.fired, 2); !ev.Fired || bad.tries != 1 {
				t.Fatalf("first run: %+v after %d sends; want a fire whose send fails", ev, bad.tries)
			}

			g.now = g.now.Add(time.Minute)
			r2 := g.start(w)
			want, not := resent, dropped
			if !c.again {
				want, not = dropped, resent
			}
			if !g.logs.has(want) || g.logs.has(not) {
				t.Errorf("log: %q; want a line with %q", g.logs.lines, want)
			}
			g.show(r2, c.fired, 4)
			if got := g.sent() == 1; got != c.again {
				t.Errorf("after the restart %d alerts went out; the log line says %q", g.sent(), want)
			}
		})
	}
}

// pixel_change takes the same path as ocr_changed.
func TestRestartLogForAPixelChangeWatch(t *testing.T) {
	g := newRig(t, openStore(t))
	w := textWatch(config.Trigger{Type: "pixel_change", Threshold: 10})
	saved := history.TriggerState{Fingerprint: Fingerprint(w), LastFired: g.now.Add(-time.Minute)}
	if err := g.store.SaveTriggerState(w.Name, saved); err != nil {
		t.Fatal(err)
	}
	g.start(w)
	if !g.logs.has("and it isn't sent again: after a restart a change watch compares with its first new reading") || g.logs.has("reported again") {
		t.Errorf("log: %q", g.logs.lines)
	}
}
