package runner

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A second misread while a first one is held as too fast, through the
// store, as Home Assistant would see it: the house watch (30 s, max_rise
// 5, confirm 3) reads 4815.1, a first misread is held, then something
// comes between (nothing, a restart, "Move the box with it", a frame below
// the last value, a third misread, or four unreadable polls), then a
// second misread stays on the display.

// secondHold reads first for hold after the meter, then how, then second
// ten times, and returns how often second was published and the runner.
func secondHold(t *testing.T, first, second string, hold time.Duration, how string) (int, *rig, *Runner) {
	t.Helper()
	g := newRig(t, openQuickStore(t))
	g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	for i := 0; i < 12; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4815.1", 1)
	}
	for el := time.Duration(0); el < hold; el += 30 * time.Second {
		g.now = g.now.Add(30 * time.Second)
		if ev := g.show(r, first, 1); ev.HasValue && ev.Value > 4820 {
			t.Fatalf("the first misread %s was published", first)
		}
	}
	switch how {
	case "restart", "move-box":
		g.now = g.now.Add(20 * time.Second)
		_, r = restartAs(t, g, w, how)
	case "odd-low":
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4814.1", 1)
	case "odd-third":
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "9915.1", 1)
	case "dark4":
		for i := 0; i < 4; i++ {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, "?", 1)
		}
	}
	pub := 0
	for i := 0; i < 10; i++ {
		g.now = g.now.Add(30 * time.Second)
		if ev := g.show(r, second, 1); ev.HasValue && ev.Value > 4820 {
			pub++
		}
	}
	return pub, g, r
}

// heldForAccept checks that a misread the counter holds back shows on the
// watch page with Accept, that Home Assistant's Problem is on, and that
// the counter follows once it is accepted.
func heldForAccept(t *testing.T, name string, g *rig, r *Runner, second string) {
	t.Helper()
	st := r.Value()
	if st.Held == nil || !st.Held.TooFast || st.Last > 4815.1 {
		t.Errorf("%s: not held as too fast: counter %v, held %+v", name, st.Last, st.Held)
		return
	}
	if rp, _ := r.LastReport(); !rp.Problem {
		t.Errorf("%s: Problem is off while the misread is held", name)
	}
	v, _ := strconv.ParseFloat(second, 64)
	if err := r.AcceptRise(v); err != nil {
		t.Errorf("%s: Accept isn't offered: %v", name, err)
		return
	}
	g.now = g.now.Add(30 * time.Second)
	if ev := g.show(r, second, 1); !ev.HasValue || ev.Value != v {
		t.Errorf("%s: after Accept the counter doesn't take %s: %+v", name, second, ev)
	}
}

// saysItself checks that the watch page describes a second misread held
// while a first one is by its own rise, not as a jump to the first one: it
// stayed put, and the first one is no longer on the display. A misread
// that comes back after a long dark spell, where it may have followed the
// meter up, is the first one's (resumes) and isn't checked here.
func saysItself(t *testing.T, name string, r *Runner, second string) {
	t.Helper()
	v, _ := strconv.ParseFloat(second, 64)
	if st := r.Value(); st.Held != nil && st.Held.Value == v && RiseMoved(*st.Held) {
		t.Errorf("%s: the hold of %s says it jumped to %v %s", name, second, st.Held.First, RiseOver(*st.Held))
	}
}

// Whatever comes between, a second misread is published only when the
// same one is published with nothing between (the Rise limit's allowance
// from the meter as last seen), and never when it is above the held one.
// Before, a second misread below the held one was timed from a reading of
// the held run, so a held +1000 let a +500 through, and anything between
// timed one above it from the last value published, so one odd frame let
// +400 through after a 10 minute hold.
func TestSecondMisreadThroughTheStore(t *testing.T) {
	for _, p := range []struct {
		first, second string
		above         bool
	}{
		{"4915.1", "4875.1", false},
		{"5815.1", "5315.1", false},
		{"5815.1", "4915.1", false},
		{"4915.1", "4995.1", true},
		{"4915.1", "5215.1", true},
		{"5815.1", "6915.1", true},
	} {
		for _, hold := range []time.Duration{90 * time.Second, 5 * time.Minute, 30 * time.Minute} {
			t.Run(fmt.Sprintf("%s held %v, then %s", p.first, hold, p.second), func(t *testing.T) {
				t.Parallel() // each row has its own store and rig
				// The most the meter could have climbed from its last real
				// reading to the second misread, at 4 x max_rise in one
				// interval and max_rise in each further one, with a minute
				// and a half to spare for the restart rows (the saved time
				// of the last value can be a minute old).
				s, _ := strconv.ParseFloat(p.second, 64)
				beyond := s-4815.1 > 20+5*(hold.Minutes()*2+4)
				twin := -1
				for _, how := range []string{"none", "restart", "move-box", "odd-low", "odd-third", "dark4"} {
					name := fmt.Sprintf("%s held %v, %s, then %s", p.first, hold, how, p.second)
					pub, g, r := secondHold(t, p.first, p.second, hold, how)
					if twin < 0 {
						twin = pub
					}
					switch {
					case p.above && pub > 0:
						t.Errorf("%s: a misread above the held one was published %d times", name, pub)
					case pub > 0 && beyond:
						t.Errorf("%s: published %d times, beyond what the meter could have climbed since it was last read", name, pub)
					case pub > 0 && twin == 0:
						t.Errorf("%s: published %d times, where with nothing between it is held", name, pub)
					case pub == 0:
						saysItself(t, name, r, p.second)
						heldForAccept(t, name, g, r, p.second)
					}
				}
			})
		}
	}
}

// V1's rows: a +1000 misread held as too fast for a few polls, then a
// +500 or a +100 one, no restart. Before, both were published.
func TestBigSecondMisreadUnderAHeldOne(t *testing.T) {
	for _, c := range []struct {
		polls  int
		second string
	}{
		{3, "5315.1"}, {5, "5315.1"}, {10, "5315.1"}, {3, "4915.1"}, {5, "4915.1"},
	} {
		name := fmt.Sprintf("5815.1 x%d then %s", c.polls, c.second)
		pub, g, r := secondHold(t, "5815.1", c.second, time.Duration(c.polls)*30*time.Second, "none")
		if pub > 0 {
			t.Errorf("%s: the second misread was published %d times", name, pub)
			continue
		}
		saysItself(t, name, r, c.second)
		heldForAccept(t, name, g, r, c.second)
	}
}

// A dark spell, then one odd frame or a restart, then a misread far above
// the held one: V2's rows. Before, +2100 kWh got through after a dark
// hour and one odd frame.
func TestSecondMisreadAfterADarkSpell(t *testing.T) {
	for _, dark := range []time.Duration{5 * time.Minute, 20 * time.Minute, time.Hour} {
		for _, how := range []string{"none", "odd-third", "odd-low", "restart"} {
			for _, second := range []string{"5215.1", "6915.1"} {
				name := fmt.Sprintf("dark %v, %s, then %s", dark, how, second)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					g := newRig(t, openQuickStore(t))
					g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
					w := meterWatch(3, 5)
					w.Interval = config.Duration(30 * time.Second)
					r := g.start(w)
					for i := 0; i < 12; i++ {
						g.now = g.now.Add(30 * time.Second)
						g.show(r, "4815.1", 1)
					}
					for i := 0; i < 20; i++ {
						g.now = g.now.Add(30 * time.Second)
						g.show(r, "4915.1", 1)
					}
					for el := time.Duration(0); el < dark; el += 30 * time.Second {
						g.now = g.now.Add(30 * time.Second)
						g.show(r, "?", 1)
					}
					switch how {
					case "odd-third":
						g.now = g.now.Add(30 * time.Second)
						g.show(r, "9915.1", 1)
					case "odd-low":
						g.now = g.now.Add(30 * time.Second)
						g.show(r, "4814.1", 1)
					case "restart":
						g.now = g.now.Add(20 * time.Second)
						r = g.start(w)
					}
					for i := 0; i < 10; i++ {
						g.now = g.now.Add(30 * time.Second)
						if ev := g.show(r, second, 1); ev.HasValue && ev.Value > 4820 {
							t.Fatalf("the second misread was published (counter %v)", ev.Value)
						}
					}
					heldForAccept(t, name, g, r, second)
				})
			}
		}
	}
}

// A Save that shortens a slow watch's interval during a too-fast hold
// keeps the hold: the wait for the next poll at the old interval is not a
// stop. A meter climbing at 2 kW, a misread held for 4 polls, a Save some
// time after the latest poll. Before, a Save 12 minutes into a 15 minute
// wait that set the interval to 1 minute counted as a 12 minute stop, and
// the misread was published (+100, or +1000 on hourly polling). V0's and
// R1's rows; the last ones are controls.
func TestSaveShorteningTheIntervalKeepsTheHold(t *testing.T) {
	for _, c := range []struct {
		old, after, nw time.Duration
		maxRise, lead  float64
	}{
		{15 * time.Minute, 12 * time.Minute, time.Minute, 5, 100},
		{15 * time.Minute, 11 * time.Minute, 3 * time.Minute, 5, 100},
		{15 * time.Minute, 12 * time.Minute, 30 * time.Second, 5, 100},
		{15 * time.Minute, 14 * time.Minute, 4 * time.Minute, 5, 100},
		{15 * time.Minute, 12 * time.Minute, time.Minute, 5, 1000},
		{20 * time.Minute, 15 * time.Minute, 5 * time.Minute, 5, 100},
		{time.Hour, 30 * time.Minute, 5 * time.Minute, 25, 1000},
		{time.Hour, 30 * time.Minute, 30 * time.Second, 25, 1000},
		{time.Hour, 11 * time.Minute, 2 * time.Minute, 25, 1000},
		{15 * time.Minute, 12 * time.Minute, 5 * time.Minute, 5, 100},
		{15 * time.Minute, 12 * time.Minute, 15 * time.Minute, 5, 100},
		{15 * time.Minute, 9 * time.Minute, time.Minute, 5, 100},
		{30 * time.Second, 20 * time.Second, 15 * time.Minute, 5, 100},
	} {
		name := fmt.Sprintf("%v -> %v saved %v after a poll, max_rise %v, +%v", c.old, c.nw, c.after, c.maxRise, c.lead)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, openQuickStore(t))
			g.now = time.Date(2026, 11, 12, 1, 0, 0, 0, time.Local)
			w := meterWatch(3, c.maxRise)
			w.Interval = config.Duration(c.old)
			r := g.start(w)
			m := 4815.1
			per := func(d time.Duration) float64 { return 2 * d.Hours() }
			txt := func(v float64) string { return strconv.FormatFloat(float64(int(v*10))/10, 'f', 1, 64) }
			for i := 0; i < 12; i++ {
				g.show(r, txt(m), 1)
				g.now = g.now.Add(c.old)
				m += per(c.old)
			}
			var lastPoll time.Time
			for i := 0; i < 4; i++ {
				lastPoll = g.now
				if ev := g.show(r, txt(m+c.lead), 1); ev.HasValue && ev.Value > m+c.maxRise {
					t.Fatalf("published before the Save")
				}
				g.now = g.now.Add(c.old)
				m += per(c.old)
			}
			m -= per(c.old)
			if st := r.Value(); st.Held == nil || !st.Held.TooFast {
				t.Fatalf("not held as too fast before the Save: %+v", st.Held)
			}
			g.now = lastPoll.Add(c.after)
			m += per(c.after)
			w2 := w
			w2.Interval = config.Duration(c.nw)
			r = g.start(w2)
			for i := 0; i < 12; i++ {
				ev := g.show(r, txt(m+c.lead), 1)
				if ev.HasValue && ev.Value > m+c.maxRise {
					t.Fatalf("the misread was published after the Save (counter %v, meter %.1f)", ev.Value, m)
				}
				g.now = g.now.Add(c.nw)
				m += per(c.nw)
			}
			st := r.Value()
			if st.Held == nil || !st.Held.TooFast {
				t.Fatalf("not held as too fast after the Save: %+v", st.Held)
			}
			if err := r.AcceptRise(st.Held.Value); err != nil {
				t.Errorf("Accept isn't offered: %v", err)
			}
		})
	}
}

// What the Save fix must not change (V0's rows): the real meter after a
// shortening Save is followed; after a real stop of 2 hours the time off
// counts, and the misread is published, as documented; a 30 minute stop
// holds it whether or not the Save changed the interval.
func TestAfterAShorteningSave(t *testing.T) {
	for _, c := range []struct {
		old, after, nw time.Duration
		ghost          bool
		kw             float64
		want           string
	}{
		{15 * time.Minute, 12 * time.Minute, time.Minute, false, 2, "follows"},
		{15 * time.Minute, 40 * time.Minute, time.Minute, false, 2, "follows"},
		{time.Hour, 50 * time.Minute, 5 * time.Minute, false, 11, "follows"},
		{15 * time.Minute, 2 * time.Hour, time.Minute, true, 2, "published"},
		{15 * time.Minute, 30 * time.Minute, time.Minute, true, 2, "held"},
		{15 * time.Minute, 30 * time.Minute, 15 * time.Minute, true, 2, "held"},
	} {
		name := fmt.Sprintf("%v -> %v after %v, misread on %v, %v kW", c.old, c.nw, c.after, c.ghost, c.kw)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newRig(t, openQuickStore(t))
			g.now = time.Date(2026, 11, 12, 1, 0, 0, 0, time.Local)
			maxRise, lead := 5.0, 100.0
			if c.old >= time.Hour {
				maxRise, lead = 25, 1000
			}
			w := meterWatch(3, maxRise)
			w.Interval = config.Duration(c.old)
			r := g.start(w)
			m := 4815.1
			per := func(d time.Duration) float64 { return c.kw * d.Hours() }
			txt := func(v float64) string { return strconv.FormatFloat(float64(int(v*10))/10, 'f', 1, 64) }
			for i := 0; i < 12; i++ {
				g.show(r, txt(m), 1)
				g.now = g.now.Add(c.old)
				m += per(c.old)
			}
			var lastPoll time.Time
			for i := 0; i < 4; i++ {
				lastPoll = g.now
				g.show(r, txt(m+lead), 1)
				g.now = g.now.Add(c.old)
				m += per(c.old)
			}
			m -= per(c.old)
			g.now = lastPoll.Add(c.after)
			m += per(c.after)
			w2 := w
			w2.Interval = config.Duration(c.nw)
			r = g.start(w2)
			ghost, real := 0, 0
			for i := 0; i < 12; i++ {
				v := m
				if c.ghost {
					v += lead
				}
				ev := g.show(r, txt(v), 1)
				if ev.HasValue && ev.Value > m+maxRise {
					ghost++
				} else if ev.HasValue {
					real++
				}
				g.now = g.now.Add(c.nw)
				m += per(c.nw)
			}
			got := "held"
			switch {
			case ghost > 0:
				got = "published"
			case real > 0:
				got = "follows"
			}
			if got != c.want {
				t.Errorf("the reading after the Save is %s, want %s (misread published %d, real %d, counter %v)", got, c.want, ghost, real, r.Value().Last)
			}
		})
	}
}

// A counter with max_rise never backs off, so its restore window and the
// gate's same-spell window take interval as its slowest poll, not
// max_interval: the configuration docs' 15 minutes, or twice the slowest
// poll interval if that is longer.
func TestWindowsOnASteadyCounter(t *testing.T) {
	w := meterWatch(3, 5)
	w.Interval = config.Duration(10 * time.Second)
	w.MaxInterval = config.Duration(15 * time.Minute)
	g := newRig(t, openQuickStore(t))
	r := g.start(w)
	a := time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	if got := restoreWindow(w); got != 15*time.Minute {
		t.Errorf("restoreWindow = %v, want 15m", got)
	}
	if r.eval.StaleAfter != 15*time.Minute {
		t.Errorf("the evaluator forgets after %v, want 15m", r.eval.StaleAfter)
	}
	if r.sameSpell(a, a.Add(20*time.Minute)) || !r.sameSpell(a, a.Add(15*time.Second)) {
		t.Errorf("sameSpell: 20 min apart %v, 15 s apart %v; want false, true", r.sameSpell(a, a.Add(20*time.Minute)), r.sameSpell(a, a.Add(15*time.Second)))
	}
	// Without max_rise it backs off, and the windows cover it.
	w.MaxRise = 0
	r = g.start(w)
	if got := restoreWindow(w); got != 30*time.Minute {
		t.Errorf("without max_rise restoreWindow = %v, want 30m", got)
	}
	if !r.sameSpell(a, a.Add(20*time.Minute)) {
		t.Errorf("without max_rise, causes 20 min apart aren't the same spell")
	}
}
