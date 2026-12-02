package runner

import (
	"fmt"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// While a misread is held, a second, bigger one above it is held too,
// whatever came between: a Save, Move the box or a 20 s restart at any
// point of the once-a-minute save of the hold, or a low frame and a few
// unreadable polls with no restart at all. These rows each published the
// second misread before K18, with the hold gone and Problem off (FIN3's
// V4); a run above the held one is now too fast whenever it is above what
// the misread could have climbed since it was last held (overHeld).
func TestBiggerMisreadAboveAHeldOneAfterARestart(t *testing.T) {
	for _, p := range []struct {
		ivl     time.Duration
		confirm int
		a, b    float64
		hold    time.Duration
		how     string
	}{
		{30 * time.Second, 3, 100, 120, 30 * time.Minute, "save"},
		{30 * time.Second, 3, 100, 120, 30 * time.Minute, "move-box"},
		{30 * time.Second, 3, 100, 130, 30 * time.Minute, "restart 20s"},
		{10 * time.Second, 3, 100, 200, 10 * time.Minute, "restart 20s"},
		{5 * time.Second, 3, 100, 400, 10 * time.Minute, "restart 20s"},
		{2 * time.Second, 2, 100, 500, 2 * time.Minute, "move-box"},
		{2 * time.Second, 2, 1000, 1600, 10 * time.Minute, "restart 20s"},
		{10 * time.Second, 3, 1000, 1100, 2 * time.Hour, "save"},
	} {
		for phase := time.Duration(0); phase < time.Minute; phase += max(p.ivl, 10*time.Second) {
			name := fmt.Sprintf("%v confirm %d: +%v held %v and %v, %s, then +%v", p.ivl, p.confirm, p.a, p.hold, phase, p.how, p.b)
			g := newRig(t, openQuickStore(t))
			g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
			w := meterWatch(p.confirm, 5)
			w.Interval = config.Duration(p.ivl)
			r := g.start(w)
			poll := func(v float64) {
				g.now = g.now.Add(p.ivl)
				g.show(r, fmt.Sprintf("%06.0f", v), 1)
			}
			for i := 0; i < 20; i++ {
				poll(4815)
			}
			for el := time.Duration(0); el < p.hold+phase; el += p.ivl {
				poll(4815 + p.a)
			}
			if p.how == "restart 20s" {
				g.now = g.now.Add(20 * time.Second)
			} else {
				g.now = g.now.Add(200 * time.Millisecond)
			}
			w, r = restartAs(t, g, w, p.how)
			g.now = g.now.Add(-p.ivl) // the first poll is at once
			for i := 0; i < 12; i++ {
				poll(4815 + p.b)
			}
			st := r.Value()
			rp, _ := r.LastReport()
			if st.Last != 4815 {
				t.Errorf("%s: published, the counter is at %v", name, st.Last)
				continue
			}
			if st.Held == nil || !st.Held.Waits() || !rp.Problem {
				t.Errorf("%s: not held for an accept with Problem on: held %+v, Problem %v", name, st.Held, rp.Problem)
			}
		}
	}
}

func TestBiggerMisreadAboveAHeldOneAfterALowFrameAndUnreadablePolls(t *testing.T) {
	for _, p := range []struct {
		hold, dark int // polls at 30 s
		b          float64
	}{{60, 2, 150}, {60, 5, 200}, {60, 10, 300}, {60, 20, 400}, {20, 5, 150}} {
		name := fmt.Sprintf("+100 held %d polls, a low frame, %d unreadable polls, then +%v", p.hold, p.dark, p.b)
		g := newRig(t, openQuickStore(t))
		g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
		w := meterWatch(3, 5)
		w.Interval = config.Duration(30 * time.Second)
		r := g.start(w)
		poll := func(s string) {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, s, 1)
		}
		for i := 0; i < 20; i++ {
			poll("004815")
		}
		for i := 0; i < p.hold; i++ {
			poll("004915")
		}
		poll("004810")
		for i := 0; i < p.dark; i++ {
			poll("?")
		}
		for i := 0; i < 10; i++ {
			poll(fmt.Sprintf("%06.0f", 4815+p.b))
		}
		st := r.Value()
		rp, _ := r.LastReport()
		if st.Last != 4815 || st.Held == nil || !st.Held.Waits() || !rp.Problem {
			t.Errorf("%s: counter %v, held %+v, Problem %v; want 4815 and held for an accept", name, st.Last, st.Held, rp.Problem)
		}
	}
}

// The cycling recipe's settings, through a real gate: 2 s, confirm 2,
// 1.8.0 for 3 polls of every 8. A low frame as the window's last, or a
// Save, before a second misread above the held one.
func TestBiggerMisreadAboveAHeldOneOnACyclingMeter(t *testing.T) {
	for _, p := range []struct {
		cycles int
		b      float64
		how    string
	}{{8, 160, "low frame last"}, {8, 200, "low frame last"}, {38, 200, "low frame last"}, {38, 220, "save"}} {
		name := fmt.Sprintf("+100 held %d s, %s, then +%v", p.cycles*16, p.how, p.b)
		g := newGateRig(t, openQuickStore(t))
		w := meterWatch(2, 5)
		w.Interval = config.Duration(2 * time.Second)
		w.Region = config.Region{X: 0.5, Y: 0, W: 0.5, H: 1}
		w.Gate = &config.Gate{Region: config.Region{X: 0, Y: 0, W: 0.5, H: 1}, Pattern: `^1\.?8\.?0$`}
		w.HealthAfter = 3
		r := g.start(w)
		cycle := func(vals ...string) {
			for i := 0; i < 5; i++ {
				g.show(r, "2.8.0", "0123.4")
			}
			for _, v := range vals {
				g.show(r, "1.8.0", v)
			}
		}
		for i := 0; i < 8; i++ {
			cycle("4815.0", "4815.0", "4815.0")
		}
		for i := 0; i < p.cycles; i++ {
			cycle("4915.0", "4915.0", "4915.0")
		}
		if p.how == "save" {
			r = g.start(w)
		} else {
			cycle("4915.0", "4915.0", "4810.0")
		}
		b := fmt.Sprintf("%06.1f", 4815+p.b)
		for i := 0; i < 5; i++ {
			cycle(b, b, b)
		}
		st := r.Value()
		rp, _ := r.LastReport()
		if st.Last != 4815 || st.Held == nil || !st.Held.Waits() || !rp.Problem {
			t.Errorf("%s: counter %v, held %+v, Problem %v; want 4815 and held for an accept", name, st.Last, st.Held, rp.Problem)
		}
	}
}
