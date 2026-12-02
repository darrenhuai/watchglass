package runner

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A rise too fast only from when the last value was published, which the
// median did again on the first readings after a dark spell, through the
// store: the log, the Problem and the page say how fast it rose isn't
// known, and when the last value was read, not "it rose 72 in 2 min" of a
// meter at 1 kW that had three days. A restart right after the dark keeps
// when the value was read (counter_state's last_read), so a rise after it
// is told the same way. Whether it is held doesn't change. The page's
// sentence is in internal/web's TestHoldTextOfARiseNotTimed.
func TestHoldTextsOfARiseNotTimed(t *testing.T) {
	for _, c := range []struct {
		name    string
		dark    time.Duration
		odd     string // one frame after the dark, before the meter
		restart bool   // a 20 s restart after one reading of the meter
		meter   string
		rise    string
		read    string
	}{
		{"72 h dark, an odd frame first", 72 * time.Hour, "9887.1", false, "4887.1", "72", "3 days"},
		{"72 h dark, a lower frame", 72 * time.Hour, "4715.1", false, "4887.1", "72", "3 days"},
		{"a day dark, a restart", 24 * time.Hour, "", true, "5115.1", "300", "24 h"},
	} {
		g := newRig(t, openQuickStore(t))
		g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
		w := meterWatch(3, 5)
		w.Interval = config.Duration(30 * time.Second)
		r := g.start(w)
		read := func(text string, n int) {
			for i := 0; i < n; i++ {
				g.now = g.now.Add(30 * time.Second)
				g.show(r, text, 1)
			}
		}
		read("4815.1", 12)
		g.now = g.now.Add(c.dark)
		if c.odd == "4715.1" {
			read(c.meter, 1)
		}
		if c.odd != "" {
			read(c.odd, 1)
		}
		if c.restart {
			read(c.meter, 1)
			g.now = g.now.Add(20 * time.Second)
			r = g.start(w)
		}
		read(c.meter, 12)
		st := r.Value()
		if st.Last != 4815.1 || st.Held == nil || !st.Held.Waits() || !st.Held.Unknown {
			t.Fatalf("%s: last %v, held %+v; want %s held, how fast it rose not known", c.name, st.Last, st.Held, c.meter)
		}
		since := st.HeldSince
		reason := fmt.Sprintf("held: %s kWh is %s kWh above 4815.1 kWh, which was read %s before it was last published; how fast it rose isn't known", c.meter, c.rise, c.read)
		heldOnPage(t, c.name, r, mustFloat(t, c.meter), since, reason)
		line := fmt.Sprintf("held back %s: it is more than max_rise 5 above the last value 4815.1, which was read %s before it was last published. How fast it rose isn't known, so it may be a misread and isn't published however often it is read", c.meter, c.read)
		if n := g.logs.count(line); n != 1 {
			t.Errorf("%s: %q is logged %d times, want once:\n%s", c.name, line, n, strings.Join(g.logs.lines, "\n"))
		}
		for _, l := range g.logs.lines {
			if strings.Contains(l, "held back "+c.meter) && strings.Contains(l, "faster than a meter climbs") {
				t.Errorf("%s: the log calls the meter a jump: %s", c.name, l)
			}
		}
		// After a restart the hold is shown from the start the same way,
		// and carries on.
		g.now = g.now.Add(20 * time.Second)
		r = g.start(w)
		if st := r.Value(); st.Held == nil || !st.Held.Unknown || runnerSpan(st.Held.LastRead) != c.read {
			t.Errorf("%s: shown from the start as %+v", c.name, st.Held)
		}
		read(c.meter, 10)
		heldOnPage(t, c.name+", after a restart", r, mustFloat(t, c.meter), since, reason)
	}
}

func runnerSpan(d time.Duration) string { return Span(d) }
