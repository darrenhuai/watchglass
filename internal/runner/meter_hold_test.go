package runner

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// openQuickStore is openStore without a flush to disk after each write.
// These tests poll a watch hundreds of times and restart it on the same
// store in the same process, so nothing they check needs the flush, and
// on Windows the flushes took most of the runner package's test time.
func openQuickStore(t *testing.T) *history.Store {
	t.Helper()
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "t.db"))
	store, err := history.Open("file:" + path + "?_pragma=synchronous(off)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// A rise held as too fast to be the meter stays held however it is
// interrupted. House meter at 4815.1 kWh, polled every 30 s, confirm 3;
// a digit is misread (a ghost segment) and stays misread.

// holdRigAt is a counter watch with maxRise that read 4815.1 for a while
// and then the misread mis for hold, held as too fast all along.
func holdRigAt(t *testing.T, maxRise float64, mis string, hold time.Duration) (*rig, config.Watch, *Runner) {
	t.Helper()
	store := openQuickStore(t)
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

// A restart, a Save, "Move the box with it" or one real frame, and then a
// display that can't be read for 10 min or more (a reflective LCD at
// night), doesn't let the held misread through when it shows again: the
// held value read again is still the misread, as it is when nothing broke
// the run. The docs' house setup, the meter idle at 4815.1 and a +100
// ghost. Before, the hold was only carried on within 10 min of when it was
// last read, so the ghost was published (+100 kWh in Home Assistant's
// Energy dashboard) and the real meter was then held as lower until Accept.
func TestTooFastHoldOutlastsADarkSpell(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []string
	}{
		{"restart, dark 10 min", []string{"restart", "dark 20"}},
		{"restart, dark 20 min", []string{"restart", "dark 40"}},
		{"move-box, dark 20 min", []string{"move-box", "dark 40"}},
		{"dark 20 min, restart", []string{"dark 40", "restart"}},
		{"real frame, dark 20 min", []string{"real", "dark 40"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, r := holdRigAt(t, 5, "4915.1", 5*time.Minute)
			since := r.Value().HeldSince
			for _, s := range c.steps {
				var n int
				switch s {
				case "restart", "move-box":
					g.now = g.now.Add(30 * time.Second)
					w, r = restartAs(t, g, w, s)
				case "real":
					g.now = g.now.Add(30 * time.Second)
					g.show(r, "4815.1", 1)
				default:
					if _, err := fmt.Sscanf(s, "dark %d", &n); err != nil {
						t.Fatalf("step %q", s)
					}
				}
				for i := 0; i < n; i++ {
					g.now = g.now.Add(30 * time.Second)
					g.show(r, "", 1)
				}
			}
			if pub := readMisread(g, r, 10); pub > 0 {
				t.Errorf("the misread was published %d times in 10 polls after the dark spell", pub)
			}
			st := r.Value()
			if st.Held == nil || !st.Held.TooFast || st.Last != 4815.1 || st.HeldSince.Unix() != since.Unix() {
				t.Fatalf("the misread isn't held as too fast for an accept: last %v, held %+v since %v (was %v)", st.Last, st.Held, st.HeldSince, since)
			}
			if err := r.AcceptRise(4915.1); err != nil {
				t.Errorf("Accept isn't offered: %v", err)
			}
		})
	}
}

// A ghost +100 that follows the meter up is held; then the display can't
// be read for 20 min, with or without a restart or "Move the box with it"
// before, while the meter climbs 40 kWh, more than 3 x max_rise. The ghost,
// read again 140 above the last value published, is still held with
// Accept and Problem shown, and the real meter is followed when it shows.
// Before, a hold last read more than 10 min ago carried on only a reading
// within 3 x max_rise of the held value: the ghost was published and the
// real meter was then held as lower until Accept lower.
func TestClimbingGhostHeldThroughADarkSpell(t *testing.T) {
	for _, how := range []string{"none", "restart", "move-box"} {
		t.Run(how, func(t *testing.T) {
			store := openQuickStore(t)
			g := newRig(t, store)
			g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
			w := meterWatch(3, 5)
			w.Interval = config.Duration(30 * time.Second)
			r := g.start(w)
			m := 4815.1
			// poll reads v (nothing when 0) as the meter climbs 1 kWh, and
			// reports whether a value above the meter was published.
			poll := func(v float64) bool {
				m++
				g.now = g.now.Add(30 * time.Second)
				text := ""
				if v > 0 {
					text = strconv.FormatFloat(v+1, 'f', 1, 64)
				}
				ev := g.show(r, text, 1)
				return ev.HasValue && ev.Value > m+50
			}
			for i := 0; i < 12; i++ {
				poll(m)
			}
			for i := 0; i < 10; i++ {
				if poll(m + 100) {
					t.Fatal("the ghost was published while it was read")
				}
			}
			since := r.Value().HeldSince
			if how != "none" {
				g.now = g.now.Add(30 * time.Second)
				m++
				w, r = restartAs(t, g, w, how)
			}
			for i := 0; i < 40; i++ {
				poll(0)
			}
			for i := 0; i < 10; i++ {
				if poll(m + 100) {
					t.Fatalf("the ghost was published after the dark spell, counter at %v, meter %v", r.Value().Last, m)
				}
			}
			st := r.Value()
			if st.Held == nil || !st.Held.TooFast || st.HeldSince.Unix() != since.Unix() {
				t.Fatalf("the ghost isn't held as too fast for an accept: last %v, held %+v since %v (was %v)", st.Last, st.Held, st.HeldSince, since)
			}
			if rp, _ := r.LastReport(); !rp.Problem {
				t.Errorf("Problem is off while the ghost is held: %+v", rp)
			}
			for i := 0; i < 12; i++ {
				poll(m)
			}
			if st := r.Value(); st.Held != nil || math.Abs(st.Last-m) > 3 {
				t.Errorf("the real meter isn't followed after the ghost: last %v, meter %v, held %+v", st.Last, m, st.Held)
			}
		})
	}
}

// A stop itself longer than 10 min still counts as time the meter could
// have climbed in: after watchglass was off for an hour, the meter read at
// about the held value is followed, as the docs say.
func TestTooFastHoldEndsAfterALongStop(t *testing.T) {
	g, w, r := holdRigAt(t, 5, "4845.1", 5*time.Minute)
	g.now = g.now.Add(time.Hour)
	r = g.start(w)
	for i := 0; i < 10; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4847.1", 1)
	}
	if st := r.Value(); st.Last != 4847.1 || st.Held != nil {
		t.Errorf("an hour after the hold the meter at 4847.1 isn't followed: last %v, held %+v", st.Last, st.Held)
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
			store := openQuickStore(t)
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
				store := openQuickStore(t)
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

// A restart, a Save or "Move the box with it" in the middle of a hold
// shows the hold from the start: the watch page offers Accept, and Home
// Assistant's Problem stays on with the same reason and since, at every
// poll. Before, both were gone for the polls the median takes to fill again
// (2 min at the house setup, 20 min at a 5 min interval), so Home
// Assistant saw the Problem go off and on again and the Accept button
// wasn't there. The log still says the misread is held after the restart.
func TestTooFastHoldShownFromTheStart(t *testing.T) {
	for _, how := range []string{"restart", "move-box"} {
		t.Run(how, func(t *testing.T) {
			g, w, r := holdRigAt(t, 5, "4915.1", 5*time.Minute)
			before, _ := r.LastReport()
			since := r.Value().HeldSince
			logged := g.logs.count("held back 4915.1")
			g.now = g.now.Add(30 * time.Second)
			_, r = restartAs(t, g, w, how)
			check := func(when string) {
				t.Helper()
				st := r.Value()
				// The store keeps whole seconds, as Home Assistant's since
				// attribute shows them.
				if st.Held == nil || !st.Held.TooFast || st.Held.Value != 4915.1 || st.Held.Last != 4815.1 || st.HeldSince.Unix() != since.Unix() {
					t.Errorf("%s: the watch page doesn't show the hold: %+v since %v (was %v)", when, st.Held, st.HeldSince, since)
				}
			}
			check("before the first poll")
			for i := 1; i <= 6; i++ {
				g.now = g.now.Add(30 * time.Second)
				g.show(r, "4915.1", 1)
				check(fmt.Sprintf("poll %d", i))
				rp, _ := r.LastReport()
				if !rp.Problem || rp.Reason != before.Reason || rp.Since.Unix() != before.Since.Unix() {
					t.Errorf("poll %d: Problem %v %q since %v, want on, %q since %v", i, rp.Problem, rp.Reason, rp.Since, before.Reason, before.Since)
				}
			}
			if n := g.logs.count("held back 4915.1"); n <= logged {
				t.Errorf("the log doesn't say the misread is still held after the %s", how)
			}
		})
	}
	t.Run("accept before the first poll", func(t *testing.T) {
		g, w, r := holdRigAt(t, 5, "4915.1", 5*time.Minute)
		g.now = g.now.Add(30 * time.Second)
		r = g.start(w)
		if err := r.AcceptRise(4915.1); err != nil {
			t.Fatalf("Accept on the page shown after the restart: %v", err)
		}
		pub := false
		for i := 0; i < 6; i++ {
			g.now = g.now.Add(30 * time.Second)
			if ev := g.show(r, "4915.1", 1); ev.HasValue && ev.Value == 4915.1 {
				pub = true
			}
		}
		if st := r.Value(); !pub || st.Held != nil || st.Last != 4915.1 {
			t.Errorf("the accepted value isn't published: last %v, held %+v", st.Last, st.Held)
		}
	})
}

// lowerRig is the house meter at 4815.1 that is then replaced: the new
// one reads 12.4, held as lower than the last value until it is accepted.
func lowerRig(t *testing.T) (*rig, config.Watch, *Runner) {
	t.Helper()
	store := openQuickStore(t)
	g := newRig(t, store)
	g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	for i := 0; i < 12; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4815.1", 1)
	}
	for i := 0; i < 10; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "12.4", 1)
	}
	if st := r.Value(); st.Held == nil || !st.Held.Lower {
		t.Fatalf("the new meter isn't held as lower: %+v", st.Held)
	}
	return g, w, r
}

// A value held as lower (a replaced meter) is shown from the start after a
// restart, a Save or "Move the box with it", as a rise held as too fast
// is: the watch page offers Accept, and Home Assistant's Problem stays on
// with the same reason and since. Before, both were gone for the polls the
// median takes to fill again (20 min at a 5 min interval), on a counter
// that can't move on until someone accepts the new meter.
func TestLowerHoldShownFromTheStart(t *testing.T) {
	for _, how := range []string{"restart", "move-box"} {
		t.Run(how, func(t *testing.T) {
			g, w, r := lowerRig(t)
			before, _ := r.LastReport()
			since := r.Value().HeldSince
			g.now = g.now.Add(30 * time.Second)
			_, r = restartAs(t, g, w, how)
			check := func(when string) {
				t.Helper()
				st := r.Value()
				if st.Held == nil || !st.Held.Lower || st.Held.Value != 12.4 || st.Held.Last != 4815.1 || st.HeldSince.Unix() != since.Unix() {
					t.Errorf("%s: the watch page doesn't show the hold: %+v since %v (was %v)", when, st.Held, st.HeldSince, since)
				}
			}
			check("before the first poll")
			for i := 1; i <= 6; i++ {
				g.now = g.now.Add(30 * time.Second)
				g.show(r, "12.4", 1)
				check(fmt.Sprintf("poll %d", i))
				rp, _ := r.LastReport()
				if !rp.Problem || rp.Reason != before.Reason || rp.Since.Unix() != before.Since.Unix() {
					t.Errorf("poll %d: Problem %v %q since %v, want on, %q since %v", i, rp.Problem, rp.Reason, rp.Since, before.Reason, before.Since)
				}
			}
		})
	}
	t.Run("accept before the first poll", func(t *testing.T) {
		g, w, r := lowerRig(t)
		g.now = g.now.Add(30 * time.Second)
		r = g.start(w)
		if err := r.AcceptLower(12.4); err != nil {
			t.Fatalf("Accept on the page shown after the restart: %v", err)
		}
		for i := 0; i < 6; i++ {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, "12.4", 1)
		}
		if st := r.Value(); st.Held != nil || st.Last != 12.4 {
			t.Errorf("the accepted value isn't published: last %v, held %+v", st.Last, st.Held)
		}
		g.now = g.now.Add(30 * time.Second)
		if r = g.start(w); r.Value().Held != nil {
			t.Errorf("a restart after the accept shows a hold: %+v", r.Value().Held)
		}
	})
	t.Run("display back at the old meter", func(t *testing.T) {
		g, w, r := lowerRig(t)
		for i := 0; i < 6; i++ {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, "4815.1", 1)
		}
		g.now = g.now.Add(30 * time.Second)
		if r = g.start(w); r.Value().Held != nil {
			t.Errorf("a restart after the hold ended shows it again: %+v", r.Value().Held)
		}
	})
}

// The pace a hold keeps is per interval, and the hold keeps the interval
// it was taken at: a Save that changes the interval in the middle of the
// hold scales the pace, so a meter that climbed on to the misread's value
// while the watch was stopped is still followed, and the misread itself
// is still held. House setup, the meter at 4 kWh per 30 s and a +30
// misread that follows it. Before, the pace was taken per new interval:
// at 1 min the meter was taken to climb half as fast as it does, and the
// real meter was held as too fast until Accept.
func TestHeldPaceKeepsItsInterval(t *testing.T) {
	for _, ni := range []time.Duration{10 * time.Second, time.Minute} {
		for _, after := range []string{"real", "misread"} {
			t.Run(fmt.Sprintf("%v/%s", ni, after), func(t *testing.T) {
				store := openQuickStore(t)
				g := newRig(t, store)
				g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
				w := meterWatch(3, 5)
				w.Interval = config.Duration(30 * time.Second)
				r := g.start(w)
				v, ivl := 4800.0, 30*time.Second
				read := func(s float64) bool {
					g.now = g.now.Add(ivl)
					ev := g.show(r, strconv.FormatFloat(math.Round(s), 'f', 0, 64), 1)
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
				g.now = g.now.Add(4 * time.Minute)
				v += 4 * 8
				w.Interval, ivl = config.Duration(ni), ni
				r = g.start(w)
				step := 4 * float64(ni) / float64(30*time.Second)
				pub := 0
				for i := 0; i < 40; i++ {
					v += step
					if after == "real" {
						read(v)
					} else if read(v + 30) {
						pub++
					}
				}
				st := r.Value()
				switch after {
				case "real":
					if st.Held != nil || st.Last < v-3*step-6 {
						t.Errorf("the meter isn't followed after the Save: last %v, meter %v, held %+v", st.Last, v, st.Held)
					}
				case "misread":
					if pub > 0 || st.Held == nil || !st.Held.TooFast {
						t.Errorf("the misread was published %d times after the Save, or isn't held as too fast: last %v, held %+v", pub, st.Last, st.Held)
					}
				}
			})
		}
	}
}

// pacer polls a watch the way Run does: after each poll it waits what
// NextInterval gives for pollChanged, from interval up to max_interval.
type pacer struct {
	base, max, gap time.Duration
	last           string
}

func newPacer(w config.Watch) *pacer {
	b := time.Duration(w.Interval)
	return &pacer{base: b, max: time.Duration(w.MaxInterval), gap: b}
}

// poll shows text for one poll at g.now, then moves g.now on to when the
// next poll is due.
func (p *pacer) poll(g *rig, r *Runner, text string) trigger.Event {
	ev := g.show(r, text, 1)
	p.gap = NextInterval(p.base, p.max, p.gap, r.pollChanged(ev, nil, p.last))
	p.last = ev.Reading
	g.now = g.now.Add(p.gap)
	return ev
}

// A counter with max_interval keeps a rise held as too fast through a
// short restart, Save or "Move the box with it", wherever it lands. The
// docs' house setup with max_interval; a +100 misread is held over an
// idle meter, then stays on the display (or the display goes dark) for
// 30 min, polled as Run polls; watchglass is stopped at a moment that was
// late in a backed-off wait and started again. Before, the polls backed
// off to max_interval while the reading didn't change, and the stop was
// timed from the last poll: a 20 s restart 10 min into a 15 min wait
// counted as a stop of more than 10 min, the hold carried nothing on, and
// the misread was published (+100 kWh in the Energy dashboard).
func TestTooFastHoldKeptWithMaxInterval(t *testing.T) {
	for _, c := range []struct {
		maxIvl, since, stop time.Duration
		dark                bool
		how                 string
	}{
		{15 * time.Minute, 10*time.Minute + 40*time.Second, 20 * time.Second, false, "restart"},
		{15 * time.Minute, 10*time.Minute + 40*time.Second, 20 * time.Second, true, "restart"},
		{15 * time.Minute, 12 * time.Minute, 20 * time.Second, false, "move-box"},
		{10 * time.Minute, 9*time.Minute + 50*time.Second, 20 * time.Second, false, "restart"},
		{5 * time.Minute, 4*time.Minute + 50*time.Second, 6 * time.Minute, false, "restart"},
	} {
		t.Run(fmt.Sprintf("max_interval %v, dark %v, stopped %v after a poll for %v, %s", c.maxIvl, c.dark, c.since, c.stop, c.how), func(t *testing.T) {
			t.Parallel() // each row has its own store and rig
			store := openQuickStore(t)
			g := newRig(t, store)
			g.now = time.Date(2026, 11, 12, 1, 0, 0, 0, time.Local)
			w := meterWatch(3, 5)
			w.Interval = config.Duration(30 * time.Second)
			w.MaxInterval = config.Duration(c.maxIvl)
			r := g.start(w)
			p := newPacer(w)
			for i := 0; i < 12; i++ {
				p.poll(g, r, fmt.Sprintf("%.1f", 4813.9+0.1*float64(i)))
			}
			text := "4915.1"
			for i := 0; i < 6; i++ {
				p.poll(g, r, text)
			}
			if st := r.Value(); st.Held == nil || !st.Held.TooFast {
				t.Fatalf("the misread isn't held as too fast: %+v", st.Held)
			}
			since := r.Value().HeldSince
			if c.dark {
				text = ""
			}
			for start := g.now; g.now.Sub(start) < 30*time.Minute; {
				if ev := p.poll(g, r, text); ev.HasValue && ev.Value > 4820 {
					t.Fatalf("the misread was published during the hold")
				}
			}
			// Stopped c.since after the latest poll; polls due before then run.
			kill := g.now.Add(-p.gap).Add(c.since)
			for !g.now.After(kill) {
				p.poll(g, r, text)
			}
			g.now = kill.Add(c.stop)
			w, r = restartAs(t, g, w, c.how)
			p = newPacer(w)
			pub := 0
			for i := 0; i < 10; i++ {
				if ev := p.poll(g, r, "4915.1"); ev.HasValue && ev.Value > 4820 {
					pub++
				}
			}
			st := r.Value()
			if pub > 0 || st.Held == nil || !st.Held.TooFast || st.Last > 4815 {
				t.Fatalf("after the %s the misread was published %d times, or isn't held for an accept: last %v, held %+v", c.how, pub, st.Last, st.Held)
			}
			if st.HeldSince.Unix() != since.Unix() {
				t.Errorf("the hold's since moved from %v to %v", since, st.HeldSince)
			}
			if rp, _ := r.LastReport(); !rp.Problem {
				t.Errorf("Problem is off while the misread is held: %+v", rp)
			}
			if err := r.AcceptRise(4915.1); err != nil {
				t.Errorf("Accept isn't offered: %v", err)
			}
		})
	}
}

// A counter with max_rise polls at interval whatever max_interval says;
// one without it still backs off. With the backoff, an idle meter's polls
// slowed to 15 min, the rise limit allowed max_rise for every interval of
// the wait, and a +100 misread read after it wasn't too fast: five
// agreeing readings published it.
func TestCounterWithRiseLimitDoesntBackOff(t *testing.T) {
	for _, maxRise := range []float64{5, 0} {
		t.Run(fmt.Sprintf("max_rise %v", maxRise), func(t *testing.T) {
			t.Parallel() // each row has its own store and rig
			store := openQuickStore(t)
			g := newRig(t, store)
			g.now = time.Date(2026, 11, 12, 1, 0, 0, 0, time.Local)
			w := meterWatch(3, maxRise)
			w.Interval = config.Duration(30 * time.Second)
			w.MaxInterval = config.Duration(15 * time.Minute)
			r := g.start(w)
			p := newPacer(w)
			longest := time.Duration(0)
			for start := g.now; g.now.Sub(start) < time.Hour; {
				p.poll(g, r, "4815.1")
				longest = max(longest, p.gap)
			}
			if maxRise == 0 {
				if longest != 15*time.Minute {
					t.Errorf("without max_rise the polls backed off to %v, want 15m", longest)
				}
				return
			}
			if longest != 30*time.Second {
				t.Errorf("with max_rise the polls backed off to %v", longest)
			}
			pub := 0
			for i := 0; i < 8; i++ {
				if ev := p.poll(g, r, "4915.1"); ev.HasValue && ev.Value > 4820 {
					pub++
				}
			}
			if st := r.Value(); pub > 0 || st.Held == nil || !st.Held.TooFast {
				t.Errorf("a +100 misread after an idle hour was published %d times, or isn't held as too fast: last %v, held %+v", pub, st.Last, st.Held)
			}
		})
	}
}

// A misread +30 that follows the meter up is held through a night of a
// dark display, with or without a restart or "Move the box with it" as
// the night begins, though the house uses half as much at night as in the
// evening; the real meter is followed when it shows in the morning. A 5
// min interval keeps the night to 96 polls. Before, the hold's evening
// pace was projected over the whole night and the misread landed where it
// put the meter: it was taken for the meter and published.
func TestTrackingMisreadHeldThroughANightInTheStore(t *testing.T) {
	for _, how := range []string{"none", "restart", "move-box"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel() // each row has its own store and rig
			store := openQuickStore(t)
			g := newRig(t, store)
			g.now = time.Date(2026, 11, 12, 18, 0, 0, 0, time.Local)
			w := meterWatch(3, 5)
			w.Interval = config.Duration(5 * time.Minute)
			r := g.start(w)
			m := 4815.3
			shown := func(f float64) float64 { return math.Floor(f*10+1e-9) / 10 }
			// poll: the meter climbs pace, and the display shows it plus lead
			// (nothing when dark); it reports whether a misread was published.
			poll := func(pace, lead float64, dark bool) bool {
				m += pace
				g.now = g.now.Add(5 * time.Minute)
				text := ""
				if !dark {
					text = strconv.FormatFloat(shown(m)+lead, 'f', 1, 64)
				}
				ev := g.show(r, text, 1)
				return ev.HasValue && ev.Value > shown(m)+5
			}
			for i := 0; i < 20; i++ {
				poll(0.5, 0, false) // 6 kW
			}
			for i := 0; i < 12; i++ {
				if poll(0.5, 30, false) {
					t.Fatal("the misread was published in the evening")
				}
			}
			st := r.Value()
			if st.Held == nil || !st.Held.TooFast {
				t.Fatalf("the misread isn't held as too fast: %+v", st.Held)
			}
			since := st.HeldSince
			if how != "none" {
				g.now = g.now.Add(30 * time.Second)
				w, r = restartAs(t, g, w, how)
			}
			for i := 0; i < 96; i++ {
				poll(0.25, 0, true) // 3 kW, 8 h dark
			}
			for i := 0; i < 10; i++ {
				if poll(0.5, 30, false) {
					t.Fatalf("the misread was published after the night: counter %v, meter %v", r.Value().Last, shown(m))
				}
			}
			st = r.Value()
			if st.Held == nil || !st.Held.TooFast || st.HeldSince.Unix() != since.Unix() {
				t.Fatalf("the misread isn't held as too fast for an accept: last %v, held %+v since %v (was %v)", st.Last, st.Held, st.HeldSince, since)
			}
			if rp, _ := r.LastReport(); !rp.Problem {
				t.Errorf("Problem is off while the misread is held: %+v", rp)
			}
			for i := 0; i < 12; i++ {
				poll(0.5, 0, false)
			}
			if st := r.Value(); st.Held != nil || math.Abs(st.Last-shown(m)) > 3 {
				t.Errorf("the real meter isn't followed after the misread: last %v, meter %v, held %+v", st.Last, shown(m), st.Held)
			}
		})
	}
}

// The hold keeps the value it began with, across a restart too, so the log
// and the watch page can say what jumped in one reading once a misread
// that follows the meter has moved the held value on from it.
func TestHeldRiseKeepsItsFirstValue(t *testing.T) {
	store := openQuickStore(t)
	g := newRig(t, store)
	g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	v := 4800.0
	read := func(s float64) {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, strconv.FormatFloat(s, 'f', 0, 64), 1)
	}
	for i := 0; i < 12; i++ {
		v += 4
		read(v)
	}
	var first float64
	for i := 0; i < 20; i++ {
		v += 4
		read(v + 100)
		if st := r.Value(); first == 0 && st.Held != nil && st.Held.TooFast {
			first = st.Held.Value
		}
	}
	st := r.Value()
	if first == 0 || st.Held == nil || st.Held.First != first || !RiseMoved(*st.Held) {
		t.Fatalf("the hold doesn't keep its first value %v: %+v", first, st.Held)
	}
	g.now = g.now.Add(30 * time.Second)
	r = g.start(w)
	if st := r.Value(); st.Held == nil || st.Held.First != first {
		t.Fatalf("after a restart the hold lost its first value %v: %+v", first, st.Held)
	}
	for i := 0; i < 6; i++ {
		v += 4
		read(v + 100)
	}
	if st := r.Value(); st.Held == nil || st.Held.First != first {
		t.Errorf("after a restart and more readings the first value isn't %v: %+v", first, st.Held)
	}
	if !g.logs.has(fmt.Sprintf("and it first jumped to %s in one reading, faster than a meter climbs", num(first))) {
		t.Errorf("the log doesn't name the first jump after the restart: %q", g.logs.lines)
	}
}
