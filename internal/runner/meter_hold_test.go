package runner

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A rise held as too fast to be the meter stays held however it is
// interrupted. House meter at 4815.1 kWh, polled every 30 s, confirm 3;
// a digit is misread (a ghost segment) and stays misread.

// holdRigAt is a counter watch with maxRise that read 4815.1 for a while
// and then the misread mis for hold, held as too fast all along.
func holdRigAt(t *testing.T, maxRise float64, mis string, hold time.Duration) (*rig, config.Watch, *Runner) {
	t.Helper()
	store := openStore(t)
	g := newRig(t, store)
	g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, maxRise)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	for i := 0; i < 12; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4815.1", 1)
	}
	for el := time.Duration(0); el <= hold; el += 30 * time.Second {
		g.now = g.now.Add(30 * time.Second)
		if ev := g.show(r, mis, 1); ev.HasValue && ev.Value > 4820 {
			t.Fatalf("the misread %s was published %v into the hold", mis, el)
		}
	}
	if st := r.Value(); st.Held == nil || !st.Held.TooFast {
		t.Fatalf("the misread %s isn't held as too fast: %+v", mis, st.Held)
	}
	return g, w, r
}

// holdRig is holdRigAt with max_rise 1 and the hundreds digit misread
// (4915.1, +100).
func holdRig(t *testing.T, hold time.Duration) (*rig, config.Watch, *Runner) {
	t.Helper()
	return holdRigAt(t, 1, "4915.1", hold)
}

// readMisreadOf polls mis n times and returns how often it was published.
func readMisreadOf(g *rig, r *Runner, mis string, n int) int {
	pub := 0
	for i := 0; i < n; i++ {
		g.now = g.now.Add(30 * time.Second)
		if ev := g.show(r, mis, 1); ev.HasValue && ev.Value > 4820 {
			pub++
		}
	}
	return pub
}

func readMisread(g *rig, r *Runner, n int) int { return readMisreadOf(g, r, "4915.1", n) }

// restartAs starts the watch again the way how does: watchglass
// restarted (or a Save), or "Move the box with it", which carries the
// state to the moved box.
func restartAs(t *testing.T, g *rig, w config.Watch, how string) (config.Watch, *Runner) {
	t.Helper()
	if how == "move-box" {
		to := w
		to.Region.X += 0.01
		if err := CarryState(g.store, w, to); err != nil {
			t.Fatal(err)
		}
		w = to
	}
	return w, g.start(w)
}

// A restart in the middle of the hold (watchglass restarted, a Save, or
// "Move the box with it") keeps the hold: it is saved with the counter
// state, and a run that starts with about the held value is held again
// until it is accepted. Before, the restart timed the misread from the
// last value published, and a hold longer than rise/(4 x max_rise)
// intervals let it through, 16 times in 20 polls; with the saved time
// refreshed during the hold, a misread under about 16 x max_rise still
// got through after a stop of 5 s to a minute. The hold also keeps its
// since, so Home Assistant isn't sent a new one for the same hold.
func TestTooFastHoldSurvivesRestart(t *testing.T) {
	type tc struct {
		maxRise float64
		mis     string
		hold    time.Duration
		stop    time.Duration
	}
	var cases []tc
	for _, hold := range []time.Duration{15 * time.Minute, time.Hour} {
		cases = append(cases, tc{1, "4915.1", hold, 5 * time.Second})
	}
	// The docs' house setup, max_rise 5 at 30 s: a tens or hundreds digit
	// misread, and a stop as long as a Save, a restart or a reboot.
	for _, mis := range []string{"4845.1", "4865.1", "4895.1", "4915.1"} {
		for _, stop := range []time.Duration{5 * time.Second, 30 * time.Second, time.Minute, 3 * time.Minute} {
			cases = append(cases, tc{5, mis, 15 * time.Minute, stop})
		}
	}
	for _, c := range cases {
		for _, how := range []string{"restart", "move-box"} {
			t.Run(fmt.Sprintf("max_rise %v/%s/held %v/stop %v/%s", c.maxRise, c.mis, c.hold, c.stop, how), func(t *testing.T) {
				g, w, r := holdRigAt(t, c.maxRise, c.mis, c.hold)
				since := r.Value().HeldSince
				saved, _, _ := g.store.LoadCounter(w.Name)
				if saved.Last != 4815.1 || !saved.HasHeld || saved.Held.Value != mustFloat(t, c.mis) {
					t.Errorf("saved counter during the hold: last %v, held %+v (%v)", saved.Last, saved.Held, saved.HasHeld)
				}
				g.now = g.now.Add(c.stop)
				w, r = restartAs(t, g, w, how)
				if pub := readMisreadOf(g, r, c.mis, 20); pub > 0 {
					t.Errorf("the misread %s was published %d times in 20 polls after the %s", c.mis, pub, how)
				}
				st := r.Value()
				if st.Held == nil || !st.Held.TooFast || st.Last != 4815.1 {
					t.Fatalf("after the %s the misread isn't held as too fast for an accept: last %v, held %+v", how, st.Last, st.Held)
				}
				if d := st.HeldSince.Sub(since); d < -time.Second || d > time.Second {
					t.Errorf("the hold's since moved from %v to %v across the %s", since, st.HeldSince, how)
				}
				if g.logs.count("held back "+c.mis) < 2 {
					t.Errorf("the log doesn't say %s is held after the %s", c.mis, how)
				}
				if err := r.AcceptRise(mustFloat(t, c.mis)); err != nil {
					t.Errorf("Accept isn't offered after the %s: %v", how, err)
				}
			})
		}
	}
}

func mustFloat(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The saved hold ends with the hold: once a value is published, or the
// held rise is accepted, a restart doesn't hold the old misread's value
// again.
func TestTooFastHoldClearedWhenItEnds(t *testing.T) {
	for _, end := range []string{"publish", "accept"} {
		t.Run(end, func(t *testing.T) {
			g, w, r := holdRig(t, 15*time.Minute)
			switch end {
			case "publish":
				for i := 0; i < 5; i++ {
					g.now = g.now.Add(30 * time.Second)
					g.show(r, "4815.3", 1)
				}
			case "accept":
				if err := r.AcceptRise(4915.1); err != nil {
					t.Fatal(err)
				}
				g.now = g.now.Add(30 * time.Second)
				g.show(r, "4915.1", 1)
			}
			c, _, _ := g.store.LoadCounter(w.Name)
			if c.HasHeld {
				t.Errorf("the hold is still saved after a %s: %+v", end, c.Held)
			}
			if st := r.Value(); st.Held != nil {
				t.Errorf("still held after a %s: %+v", end, st.Held)
			}
		})
	}
}

// One frame that doesn't agree with the held misread (a different
// misread) starts the run again, and the misread coming back after it
// carries the hold on. Before, it was timed over the whole hold and the
// misread went through after one odd frame.
func TestTooFastHoldInterruptedByOneOddFrame(t *testing.T) {
	for _, odd := range []string{"4995.1", "4875.1", "9915.1", "2915.1"} {
		t.Run(odd, func(t *testing.T) {
			g, _, r := holdRig(t, 15*time.Minute)
			since := r.Value().HeldSince
			g.now = g.now.Add(30 * time.Second)
			g.show(r, odd, 1)
			if pub := readMisread(g, r, 20); pub > 0 {
				t.Errorf("after one %s frame the misread 4915.1 was published %d times in 20 polls", odd, pub)
			}
			st := r.Value()
			if st.Held == nil || !st.Held.TooFast {
				t.Fatalf("the misread isn't held as too fast: %+v", st.Held)
			}
			if !st.HeldSince.Equal(since) {
				t.Errorf("the hold's since moved from %v to %v after one odd frame", since, st.HeldSince)
			}
		})
	}
}

// A misread that follows the meter up (a ghost top digit) is held for
// hours; then the watch restarts, or one odd frame shows, and the real
// meter is read again. The counter follows the real meter at once: the
// real reading is well below the held one, so it doesn't carry the hold
// on, and it is timed from the last value published, over all the hours
// the meter climbed under the misread.
func TestRealMeterFollowsAfterAHeldMisread(t *testing.T) {
	for _, how := range []string{"restart", "low frame", "garbled frame"} {
		t.Run(how, func(t *testing.T) {
			store := openStore(t)
			g := newRig(t, store)
			g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
			w := meterWatch(3, 2)
			w.Interval = config.Duration(30 * time.Second)
			r := g.start(w)
			v := 4815.0
			read := func(s float64) {
				g.now = g.now.Add(30 * time.Second)
				g.show(r, strconv.FormatFloat(s, 'f', 0, 64), 1)
			}
			for i := 0; i < 12; i++ {
				v++
				read(v)
			}
			for i := 0; i < 240; i++ { // 2 h of +1 a poll under a +1000 ghost
				v++
				read(v + 1000)
			}
			if st := r.Value(); st.Held == nil || !st.Held.TooFast {
				t.Fatalf("the ghost isn't held as too fast: %+v", st.Held)
			}
			switch how {
			case "restart":
				g.now = g.now.Add(5 * time.Second)
				r = g.start(w)
			case "low frame":
				read(v - 3000)
			case "garbled frame":
				read(v + 30000)
			}
			for i := 0; i < 20; i++ {
				v++
				read(v)
			}
			st := r.Value()
			if st.Held != nil || st.Last < v-5 {
				t.Errorf("after the %s the counter doesn't follow the meter: last %v, meter %v, held %+v", how, st.Last, v, st.Held)
			}
		})
	}
}

// A meter that climbs on to about the value of a misread held as too fast,
// during a restart, is followed again without an accept, while the
// misread, still read after the restart, stays held. The docs' house
// setup (30 s, max_rise 5, confirm 3), the meter at +4 a poll and a +30
// misread that follows it up. Before, any reading within max_rise below
// the held value carried the hold on for 10 min, and every later reading
// agreed with it: stopped 2, 4 or 8 min, the counter stayed at 4880 with
// the meter at 5080 to 5128. The pace the meter kept is saved with the
// hold, so the restart knows where the meter could be.
func TestMeterClimbingToAHeldMisreadIsFollowed(t *testing.T) {
	for _, stop := range []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
		for _, after := range []string{"real", "misread"} {
			t.Run(fmt.Sprintf("stop %v/%s", stop, after), func(t *testing.T) {
				store := openStore(t)
				g := newRig(t, store)
				g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
				w := meterWatch(3, 5)
				w.Interval = config.Duration(30 * time.Second)
				r := g.start(w)
				v := 4800.0
				read := func(s float64) bool {
					g.now = g.now.Add(30 * time.Second)
					ev := g.show(r, strconv.FormatFloat(s, 'f', 0, 64), 1)
					return ev.HasValue && ev.Value > v+5
				}
				for i := 0; i < 20; i++ {
					v += 4
					read(v)
				}
				for i := 0; i < 6; i++ {
					v += 4
					read(v + 30)
				}
				if st := r.Value(); st.Held == nil || !st.Held.TooFast {
					t.Fatalf("the misread isn't held as too fast: %+v", st.Held)
				}
				g.now = g.now.Add(stop)
				v += 4 * float64(stop/(30*time.Second))
				r = g.start(w)
				pub := 0
				for i := 0; i < 40; i++ {
					v += 4
					if after == "real" {
						read(v)
					} else if read(v + 30) {
						pub++
					}
				}
				st := r.Value()
				switch after {
				case "real":
					if st.Held != nil || st.Last < v-12 {
						t.Errorf("the meter isn't followed after the stop: last %v, meter %v, held %+v", st.Last, v, st.Held)
					}
				case "misread":
					if pub > 0 || st.Held == nil || !st.Held.TooFast {
						t.Errorf("the misread was published %d times after the stop, or isn't held as too fast: last %v, held %+v", pub, st.Last, st.Held)
					}
				}
			})
		}
	}
}
