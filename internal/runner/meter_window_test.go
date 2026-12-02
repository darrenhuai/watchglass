package runner

import (
	"fmt"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A numeric watch on a counter with max_rise never backs off to
// max_interval, so the settled state it restores after a restart is the
// 15 minutes the configuration docs give, not twice max_interval: a
// restart 14 minutes after its last reading carries on with no repeat
// alert, and one 20 minutes after it sends the alert once more, once the
// cooldown allows. Before K14.4 (twice max_interval, 30 minutes) the 20
// minute restart carried on too.
func TestCounterAlertAfterARestartOf14And20Minutes(t *testing.T) {
	for _, c := range []struct {
		stop   time.Duration
		repeat int
		log    string
	}{
		{14 * time.Minute, 0, "carrying on from before the restart"},
		{20 * time.Minute, 1, "too long to assume the display is unchanged"},
	} {
		g := newRig(t, openQuickStore(t))
		g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
		w := textWatch(config.Trigger{Type: "numeric", Op: "gt", Threshold: 4900, Confirm: 3, Cooldown: config.Duration(10 * time.Minute)})
		w.Name = "house-alert"
		w.Unit, w.DeviceClass, w.MaxRise = "kWh", "energy", 5
		w.Interval, w.MaxInterval = config.Duration(30*time.Second), config.Duration(15*time.Minute)
		r := g.start(w)
		v := 4890.0
		poll := func() {
			g.now = g.now.Add(30 * time.Second)
			v += 0.2
			g.show(r, fmt.Sprintf("%06.1f", v), 1)
		}
		for i := 0; i < 120; i++ {
			poll()
		}
		if g.sent() != 1 {
			t.Fatalf("the counter passed 4900 and sent %d alerts, want 1", g.sent())
		}
		// Readings are stored with the wall clock's time, which the restart
		// compares with: the last one is stop ago.
		g.now = g.now.Add(c.stop)
		if err := g.store.RecordValue(w.Name, time.Now().Add(-c.stop), fmt.Sprintf("%06.1f", v), v, false); err != nil {
			t.Fatal(err)
		}
		r = g.start(w)
		for i := 0; i < 60; i++ {
			poll()
		}
		if got := g.sent() - 1; got != c.repeat {
			t.Errorf("restart %v after the last reading: %d repeat alerts, want %d", c.stop, got, c.repeat)
		}
		if g.logs.count(c.log) != 1 {
			t.Errorf("restart %v after the last reading: the log doesn't say %q once: %q", c.stop, c.log, g.logs.lines)
		}
		if l := r.Value().Last; l < v-0.5 {
			t.Errorf("restart %v: the counter didn't carry on (last %v, display %.1f)", c.stop, l, v)
		}
	}
}
