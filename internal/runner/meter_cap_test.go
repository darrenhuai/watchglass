package runner

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// What a counter publishes without an accept, through the store: never a
// rise of more than 100 x max_rise, and never a held misread because
// watchglass was stopped for long.

// heldOnPage checks that r holds value for an accept on every surface:
// the watch page's status with since, and Home Assistant's Problem with
// reason and the same since.
func heldOnPage(t *testing.T, when string, r *Runner, value float64, since time.Time, reason string) {
	t.Helper()
	st := r.Value()
	if st.Held == nil || !st.Held.Waits() || st.Held.Value != value || st.HeldSince.Unix() != since.Unix() {
		t.Errorf("%s: the watch page shows %+v since %v, want %v held for an accept since %v", when, st.Held, st.HeldSince, value, since)
	}
	if rp, ok := r.LastReport(); ok && (!rp.Problem || !strings.Contains(rp.Reason, reason) || rp.Since.Unix() != since.Unix()) {
		t.Errorf("%s: Problem %v %q since %v, want on, %q since %v", when, rp.Problem, rp.Reason, rp.Since, reason, since)
	}
}

// bigRig is the house meter at 4815.1 with watchglass off for two months
// and the meter at 5415.1 (+600) since: held as too big.
func bigRig(t *testing.T) (*rig, config.Watch, *Runner) {
	t.Helper()
	g := newRig(t, openQuickStore(t))
	g.now = time.Date(2026, 9, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	for i := 0; i < 12; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "4815.1", 1)
	}
	g.now = g.now.Add(60 * 24 * time.Hour)
	r = g.start(w)
	for i := 0; i < 20; i++ {
		g.now = g.now.Add(30 * time.Second)
		if ev := g.show(r, "5415.1", 1); ev.HasValue {
			t.Fatalf("a +600 rise was published on reading %d: %+v", i+1, ev)
		}
	}
	return g, w, r
}

const bigReason = "held: 5415.1 kWh is 600 kWh above 4815.1 kWh, and a rise this big always waits for Accept"

// A real meter that climbed past the limit while watchglass was off is
// held for its size, whatever happens next, and says so in the log, on
// the watch page and in Home Assistant. One accept publishes it.
func TestBigRiseIsHeldForItsSize(t *testing.T) {
	g, w, r := bigRig(t)
	st := r.Value()
	if st.Held == nil || !st.Held.TooBig || st.Held.TooFast || st.Last != 4815.1 {
		t.Fatalf("counter at %v, held %+v; want +600 held as too big", st.Last, st.Held)
	}
	since := st.HeldSince
	heldOnPage(t, "held", r, 5415.1, since, bigReason)
	line := "held back 5415.1: it is 600 above the last value 4815.1. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. If the meter really shows it, accept it on the watch page"
	if n := g.logs.count(line); n != 1 {
		t.Errorf("the log says so %d times, want once:\n%s", n, strings.Join(g.logs.lines, "\n"))
	}

	// Through restarts of any length, a Save, another interval, and
	// "Move the box with it", in a row: shown from the start with its
	// since, and never published.
	for _, c := range []struct {
		how  string
		stop time.Duration
		ivl  time.Duration
	}{
		{"restart", 5 * time.Second, 30 * time.Second},
		{"restart", time.Hour, 30 * time.Second},
		{"move-box", 2 * time.Second, 30 * time.Second},
		{"restart", 2 * time.Second, 5 * time.Minute},
		{"restart", 24 * time.Hour, time.Minute},
	} {
		name := fmt.Sprintf("%s after %v, now every %v", c.how, c.stop, c.ivl)
		g.now = g.now.Add(c.stop)
		w.Interval = config.Duration(c.ivl)
		w, r = restartAs(t, g, w, c.how)
		heldOnPage(t, name+", before the first poll", r, 5415.1, since, bigReason)
		if st := r.Value(); !HeldForSize(*st.Held) || st.Held.TooFast {
			t.Errorf("%s, before the first poll: held as %+v, want too big and not too fast", name, st.Held)
		}
		for i := 0; i < 10; i++ {
			g.now = g.now.Add(c.ivl)
			if ev := g.show(r, "5415.1", 1); ev.HasValue {
				t.Fatalf("%s: published %v", name, ev.Value)
			}
		}
		heldOnPage(t, name, r, 5415.1, since, bigReason)
		if st := r.Value(); !st.Held.TooBig || st.Held.TooFast {
			t.Errorf("%s: held as %+v, want too big and not too fast", name, st.Held)
		}
	}

	if err := r.AcceptRise(5415.1); err != nil {
		t.Fatalf("Accept isn't offered: %v", err)
	}
	g.now = g.now.Add(time.Minute)
	if ev := g.show(r, "5415.2", 1); !ev.HasValue || ev.Value != 5415.1 {
		t.Fatalf("after Accept: %+v", ev)
	}
	if rp, _ := r.LastReport(); rp.Problem {
		t.Errorf("after Accept the Problem is still on: %+v", rp)
	}
	if c, _, _ := g.store.LoadCounter(w.Name); c.HasHeld || c.HasAccept || c.Last != 5415.1 {
		t.Errorf("after Accept the store has %+v", c)
	}
	// The limit counts from the accepted value.
	g.now = g.now.Add(60 * 24 * time.Hour)
	r = g.start(w)
	for i := 0; i < 10; i++ {
		g.now = g.now.Add(time.Minute)
		g.show(r, "5915.1", 1)
	}
	if st := r.Value(); st.Last != 5915.1 {
		t.Errorf("+500 over the accepted value isn't published: last %v, held %+v", st.Last, st.Held)
	}
}

// A misread held as too fast that follows the meter past the limit is
// told by its size from then on, and the log says so once, but it is the
// same hold: its since, on the page and in Home Assistant, stays.
func TestHoldThatPassesTheLimitKeepsItsSince(t *testing.T) {
	g := newRig(t, openQuickStore(t))
	g.now = time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	show := func(v float64, n int) {
		for i := 0; i < n; i++ {
			g.now = g.now.Add(30 * time.Second)
			text := ""
			if v > 0 {
				text = fmt.Sprintf("%.1f", v)
			}
			g.show(r, text, 1)
		}
	}
	show(4815.1, 12)
	show(0, 120)
	show(4875.1, 3) // the meter, not agreed on yet
	show(5275.1, 4)
	st := r.Value()
	if st.Held == nil || !st.Held.TooFast || st.Held.From != 4875.1 || HeldForSize(*st.Held) {
		t.Fatalf("5275.1 is held as %+v, want too fast, from 4875.1", st.Held)
	}
	since := st.HeldSince
	for v := 5285.1; v < 5360; v += 10 {
		show(v, 1)
	}
	st = r.Value()
	if st.Held == nil || !HeldForSize(*st.Held) {
		t.Fatalf("past the limit it is held as %+v, want for its size", st.Held)
	}
	heldOnPage(t, "past the limit", r, st.Held.Value, since, "always waits for Accept")
	for _, line := range []string{
		"held back 4875.1: it is more than max_rise 5 above the last value 4815.1, and another value, too fast to be the meter, showed before 5 readings in a row agreed on it",
		"held back 5275.1: it is more than max_rise 5 above the last value 4815.1, and it jumped there from 4875.1, faster than a meter climbs",
		"always waits for Accept, however long it took",
	} {
		if n := g.logs.count(line); n != 1 {
			t.Errorf("%q is logged %d times, want once:\n%s", line, n, strings.Join(g.logs.lines, "\n"))
		}
	}
}

// The since of a hold is when it began, also for one held for its size:
// on the page at every reading, in the store at every save, when a too
// fast hold passes the limit, and after a restart. Tick takes a poll's
// time from the machine's clock, so this feeds the readings itself.
func TestHoldsKeepTheirSince(t *testing.T) {
	for _, c := range []struct {
		name  string
		off   time.Duration // watchglass off before the readings
		first float64
		step  float64
	}{
		{"for its size, from the start", 60 * 24 * time.Hour, 5415.1, 0},
		{"too fast, then past the limit", 0, 5295.1, 1},
		{"too fast from a reading, then past the limit", -time.Hour, 5275.1, 2},
	} {
		g := newRig(t, openQuickStore(t))
		g.now = time.Date(2026, 9, 12, 10, 0, 0, 0, time.Local)
		w := meterWatch(3, 5)
		w.Interval = config.Duration(30 * time.Second)
		r := g.start(w)
		poll := func(v float64) {
			g.now = g.now.Add(30 * time.Second)
			r.takeAccept()
			r.noteValue(r.eval.ObserveText(fmt.Sprintf("%.1f", v)), g.now)
		}
		for i := 0; i < 12; i++ {
			poll(4815.1)
		}
		switch {
		case c.off > 0:
			g.now = g.now.Add(c.off)
			r = g.start(w)
		case c.off < 0:
			// The display dark, then three readings of the meter, 60 on.
			g.now = g.now.Add(-c.off)
			for i := 0; i < 3; i++ {
				poll(4875.1)
			}
		}
		v := c.first
		var since time.Time
		for i := 0; i < 40; i++ {
			poll(v)
			v += c.step
			st := r.Value()
			if st.Held == nil || !st.Held.Waits() {
				continue
			}
			if since.IsZero() {
				since = st.HeldSince
			}
			if !st.HeldSince.Equal(since) {
				t.Errorf("%s: after %d readings the hold is since %v, was %v", c.name, i+1, st.HeldSince, since)
				break
			}
		}
		if st := r.Value(); since.IsZero() || st.Held == nil || !HeldForSize(*st.Held) && c.off != 0 || !st.Held.TooBig {
			t.Errorf("%s: at the end it is held as %+v", c.name, st.Held)
		}
		if s, _, _ := g.store.LoadCounter(w.Name); !s.HasHeld || !s.Held.Since.Equal(since) {
			t.Errorf("%s: the store has the hold since %v, want %v", c.name, s.Held.Since, since)
		}
		g.now = g.now.Add(time.Hour)
		r = g.start(w)
		poll(v)
		poll(v)
		if st := r.Value(); !st.HeldSince.Equal(since) {
			t.Errorf("%s: after a restart the hold is since %v, want %v", c.name, st.HeldSince, since)
		}
	}
}

// A Save with a max_rise that makes the rise small enough lets it go:
// nothing is shown as held, and it is published once the readings agree.
func TestBigRiseAfterASaveWithMoreMaxRise(t *testing.T) {
	g, w, _ := bigRig(t)
	g.now = g.now.Add(2 * time.Second)
	w.MaxRise = 6
	r := g.start(w)
	if st := r.Value(); st.Held != nil {
		t.Errorf("with max_rise 6 (limit 600) the +600 hold is still shown: %+v", st.Held)
	}
	for i := 0; i < 6; i++ {
		g.now = g.now.Add(30 * time.Second)
		g.show(r, "5415.1", 1)
	}
	if st := r.Value(); st.Last != 5415.1 || st.Held != nil {
		t.Errorf("with max_rise 6 a +600 rise isn't published: last %v, held %+v", st.Last, st.Held)
	}
	if c, _, _ := g.store.LoadCounter(w.Name); c.HasHeld {
		t.Errorf("the hold is still in the store: %+v", c.Held)
	}
}

// The worst case the limit and the timing close together: a ghost leading
// 8 for two readings at dusk, the display dark for 8 hours, and the same
// ghost at dawn. 804834 was published for 4834. It is held, the real
// meter is followed after it, and Home Assistant only ever gets the
// night's 19 kWh.
func TestGhostDigitAtDuskAndDawn(t *testing.T) {
	g := newRig(t, openQuickStore(t))
	g.now = time.Date(2026, 11, 12, 16, 0, 0, 0, time.Local)
	w := meterWatch(3, 5)
	w.Interval = config.Duration(30 * time.Second)
	r := g.start(w)
	v, sum, last := 4815.0, 0.0, 0.0
	show := func(text string) {
		g.now = g.now.Add(30 * time.Second)
		v += 0.02
		if ev := g.show(r, text, 1); ev.HasValue {
			if last > 0 {
				sum += ev.Value - last
			}
			last = ev.Value
		}
	}
	for i := 0; i < 12; i++ {
		show(fmt.Sprintf("%06.0f", v))
	}
	show("804815")
	show("804815")
	for i := 0; i < 960; i++ {
		show("")
	}
	for i := 0; i < 20; i++ {
		show(fmt.Sprintf("8%05.0f", v))
	}
	if st := r.Value(); st.Held == nil || !st.Held.Waits() || st.Last > 4816 {
		t.Errorf("the ghost at dawn: last %v, held %+v; want it held", st.Last, st.Held)
	}
	for i := 0; i < 20; i++ {
		show(fmt.Sprintf("%06.0f", v))
	}
	if st := r.Value(); st.Held != nil || st.Last < v-2 || sum > 25 {
		t.Errorf("after the ghost: last %v (meter %v), held %+v, %v kWh sent on; want the meter followed and about 20 kWh", st.Last, v, st.Held, sum)
	}
}

// A misread held as too fast is held through a stop of any length, as
// through a dark spell of any length, and keeps its since, Accept and
// Problem. Before, after a stop of more than 10 minutes it was published
// once 5 readings agreed: +300 held for 2 minutes and then a 12 minute
// stop was enough.
func TestTooFastHoldOutlastsALongStop(t *testing.T) {
	for _, lead := range []float64{100, 300, 1000} {
		for _, hold := range []time.Duration{2 * time.Minute, 30 * time.Minute} {
			for _, dark := range []time.Duration{0, time.Hour} {
				for _, stop := range []time.Duration{12 * time.Minute, 24 * time.Hour} {
					for _, how := range []string{"restart", "move-box"} {
						name := fmt.Sprintf("+%v held %v, %v dark, %s after %v", lead, hold, dark, how, stop)
						t.Run(name, func(t *testing.T) {
							t.Parallel()
							mis := fmt.Sprintf("%.1f", 4815.1+lead)
							g, w, r := holdRigAt(t, 5, mis, hold)
							since := r.Value().HeldSince
							for el := time.Duration(0); el < dark; el += 30 * time.Second {
								g.now = g.now.Add(30 * time.Second)
								g.show(r, "", 1)
							}
							g.now = g.now.Add(stop)
							_, r = restartAs(t, g, w, how)
							heldOnPage(t, "before the first poll", r, mustFloat(t, mis), since, "too fast for the meter")
							if pub := readMisreadOf(g, r, mis, 20); pub > 0 {
								t.Fatalf("the misread was published %d times in 20 polls", pub)
							}
							// After the stop it may be the meter, so it isn't told as
							// a jump any more.
							reason := "and may be the same misread as before (" + mis + " kWh then)"
							if lead == 1000 {
								reason = "always waits for Accept"
							}
							heldOnPage(t, "20 polls later", r, mustFloat(t, mis), since, reason)
							// The real meter, a little on, is followed.
							for i := 0; i < 6; i++ {
								g.now = g.now.Add(30 * time.Second)
								g.show(r, "4825.1", 1)
							}
							if st := r.Value(); st.Last != 4825.1 || st.Held != nil {
								t.Errorf("the real meter at 4825.1 isn't followed: last %v, held %+v", st.Last, st.Held)
							}
						})
					}
				}
			}
		}
	}
}

// What that costs: a meter that really climbed to about the held value
// while watchglass was stopped is held until someone accepts it, with
// Accept on the page and the Problem on, and is followed after it.
func TestRealMeterAfterALongStopWaitsForAccept(t *testing.T) {
	for _, stop := range []time.Duration{20 * time.Minute, 5 * time.Hour, 24 * time.Hour} {
		g, w, r := holdRigAt(t, 5, "4845.1", 5*time.Minute)
		since := r.Value().HeldSince
		g.now = g.now.Add(stop)
		r = g.start(w)
		for i := 0; i < 20; i++ {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, "4847.1", 1)
		}
		name := fmt.Sprintf("stopped %v", stop)
		if st := r.Value(); st.Last != 4815.1 {
			t.Errorf("%s: published %v", name, st.Last)
		}
		heldOnPage(t, name, r, 4847.1, since, "held: 4847.1 kWh is 32 kWh above 4815.1 kWh, and may be the same misread as before (4845.1 kWh then)")
		if err := r.AcceptRise(4847.1); err != nil {
			t.Errorf("%s: Accept isn't offered: %v", name, err)
		}
		for i := 0; i < 6; i++ {
			g.now = g.now.Add(30 * time.Second)
			g.show(r, "4847.3", 1)
		}
		if st := r.Value(); st.Last != 4847.3 || st.Held != nil {
			t.Errorf("%s: after Accept the meter at 4847.3 isn't followed: last %v, held %+v", name, st.Last, st.Held)
		}
		if rp, _ := r.LastReport(); rp.Problem {
			t.Errorf("%s: after Accept the Problem is still on: %+v", name, rp)
		}
	}
}

// What the log and the Problem say of readings after a held misread
// wasn't read for more than 10 minutes, through the store: nothing that
// isn't true of the real meter too, which climbed there unseen. It said
// "it rose 32 in one reading, faster than a meter climbs" of 1.3 kW. The
// hold keeps its since. The page's sentence for these readings is in
// internal/web's TestHoldTextOfReadingsAfterALongGap.
func TestTextsAfterALongGap(t *testing.T) {
	for _, c := range []struct {
		name  string
		mis   string
		stop  time.Duration
		dark  int  // polls
		early bool // a 20 s restart after two readings of the meter
		again bool
		meter string
		rise  string
	}{
		{"stopped 24 h", "4845.1", 24 * time.Hour, 0, false, false, "4847.1", "32"},
		{"dark 24 h", "4845.1", 0, 2880, false, false, "4847.1", "32"},
		{"stopped 24 h, then a restart", "4845.1", 24 * time.Hour, 0, false, true, "4847.1", "32"},
		{"stopped 48 h", "4845.1", 48 * time.Hour, 0, false, false, "4875.1", "60"},
		{"dark 48 h, then a restart", "4845.1", 0, 5760, false, true, "4875.1", "60"},
		{"dark 48 h, a restart two readings after it", "4845.1", 0, 5760, true, false, "4905.1", "90"},
		{"stopped 20 days", "5115.1", 20 * 24 * time.Hour, 0, false, false, "5200.1", "385"},
	} {
		g, w, r := holdRigAt(t, 5, c.mis, 5*time.Minute)
		since := r.Value().HeldSince
		read := func(text string, n int) {
			for i := 0; i < n; i++ {
				g.now = g.now.Add(30 * time.Second)
				g.show(r, text, 1)
			}
		}
		if c.stop > 0 {
			g.now = g.now.Add(c.stop)
			r = g.start(w)
			heldOnPage(t, c.name+", before the first poll", r, mustFloat(t, c.mis), since, "too fast for the meter")
		}
		read("", c.dark)
		if c.early {
			read(c.meter, 2)
			g.now = g.now.Add(20 * time.Second)
			r = g.start(w)
		}
		read(c.meter, 10)
		reason := fmt.Sprintf("held: %s kWh is %s kWh above 4815.1 kWh, and may be the same misread as before (%s kWh then)", c.meter, c.rise, c.mis)
		heldOnPage(t, c.name, r, mustFloat(t, c.meter), since, reason)
		if c.again {
			g.now = g.now.Add(20 * time.Second)
			r = g.start(w)
			if st := r.Value(); st.Held == nil || st.Held.Before != mustFloat(t, c.mis) {
				t.Errorf("%s: shown from the start as %+v, want Before %s", c.name, st.Held, c.mis)
			}
			read(c.meter, 10)
			heldOnPage(t, c.name+", 10 readings later", r, mustFloat(t, c.meter), since, reason)
		}
		line := fmt.Sprintf("held back %s: it is more than max_rise 5 above the last value 4815.1, and it may be the same misread as before (%s then), so it isn't published however often it is read", c.meter, c.mis)
		want := 1
		if c.again {
			want = 2 // once more after the restart
		}
		if n := g.logs.count(line); n != want {
			t.Errorf("%s: %q is logged %d times, want %d:\n%s", c.name, line, n, want, strings.Join(g.logs.lines, "\n"))
		}
		for _, l := range g.logs.lines {
			if strings.Contains(l, "held back "+c.meter) && strings.Contains(l, "faster than a meter climbs") {
				t.Errorf("%s: the log calls the meter a jump: %s", c.name, l)
			}
		}
	}
}

// The log line for each kind of hold. The Problem reason's are in
// TestHeldReasons, the watch page's in internal/web's TestHoldText tests.
func TestLogLineForEachHold(t *testing.T) {
	const accept = "If the meter really shows it, accept it on the watch page"
	for _, c := range []struct {
		h    trigger.Hold
		want string
	}{
		{trigger.Hold{Value: 4790, Last: 4815, Lower: true},
			"held back 4790: it is lower than the last value 4815, and a counter never goes down. If the meter was replaced, accept the new value on the watch page"},
		{trigger.Hold{Value: 4835, Last: 4815, MaxRise: 5, Count: 1, Need: 5},
			"held back 4835: it is more than max_rise 5 above the last value 4815. It is published once 5 readings in a row agree"},
		{trigger.Hold{Value: 5115, First: 5115, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true},
			"held back 5115: it is more than max_rise 5 above the last value 4815, and it rose 300 in one reading, faster than a meter climbs, so it isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 5135, First: 5115, Last: 4815, MaxRise: 5, TooFast: true, Over: 12 * time.Minute},
			"held back 5135: it is more than max_rise 5 above the last value 4815, and it first jumped to 5115 in 12 min, faster than a meter climbs, so it isn't published however often it is read. " + accept},
		// After a long hold, 400 over the last value is no more than the
		// meter could have climbed: the jump was from the held 5115.
		{trigger.Hold{Value: 5215, First: 5215, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour},
			"held back 5215: it is more than max_rise 5 above the last value 4815, and it jumped there from 5115, faster than a meter climbs, so it isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 5235, First: 5215, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour},
			"held back 5235: it is more than max_rise 5 above the last value 4815, and it first jumped to 5215 from 5115, faster than a meter climbs, so it isn't published however often it is read. " + accept},
		// Read before another value's jump, which isn't this one's.
		{trigger.Hold{Value: 4875, Last: 4815, MaxRise: 5, Need: 5, TooFast: true, Cut: true, Over: time.Hour},
			"held back 4875: it is more than max_rise 5 above the last value 4815, and another value, too fast to be the meter, showed before 5 readings in a row agreed on it, so it waits for Accept too. " + accept},
		{trigger.Hold{Value: 4895, First: 4875, Last: 4815, MaxRise: 5, Need: 5, TooFast: true, Cut: true, Over: time.Hour},
			"held back 4895: it is more than max_rise 5 above the last value 4815, and another value, too fast to be the meter, showed before 5 readings in a row agreed on it, so it waits for Accept too. " + accept},
		{trigger.Hold{Value: 5415, First: 4875, Last: 4815, MaxRise: 5, Need: 5, TooFast: true, Cut: true, Over: time.Hour, TooBig: true},
			"held back 5415: it is 600 above the last value 4815. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. " + accept},
		{trigger.Hold{Value: 5815, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true},
			"held back 5815: it is more than max_rise 5 above the last value 4815, and it rose 1000 in one reading, faster than a meter climbs, so it isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 5392.6, First: 5392.6, Last: 4816.5, MaxRise: 5, TooFast: true, Over: 90 * time.Second, TooBig: true},
			"held back 5392.6: it is 576.1 above the last value 4816.5. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. " + accept},
		// Carried on after a long gap: the misread or the meter.
		{trigger.Hold{Value: 4847.1, First: 4845.1, Last: 4815.1, MaxRise: 5, TooFast: true, OneReading: true, Before: 4845.1},
			"held back 4847.1: it is more than max_rise 5 above the last value 4815.1, and it may be the same misread as before (4845.1 then), so it isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 5200, First: 5115, Last: 4815, MaxRise: 5, Need: 5, TooFast: true, Cut: true, From: 4875, Before: 5115},
			"held back 5200: it is more than max_rise 5 above the last value 4815, and it may be the same misread as before (5115 then), so it isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 5820, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true, Before: 5815},
			"held back 5820: it is 1005 above the last value 4815. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. " + accept},
		{trigger.Hold{Value: 5415, Last: 4815, MaxRise: 5, TooBig: true},
			"held back 5415: it is 600 above the last value 4815. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. " + accept},
		{trigger.Hold{Value: 5815, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour, TooBig: true},
			"held back 5815: it is 1000 above the last value 4815. A rise of more than 500 (100 x max_rise) always waits for Accept, however long it took. " + accept},
		// Too fast only from when 4815.1 was published again after a dark
		// spell, three days after it was read.
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true, LastRead: 72 * time.Hour},
			"held back 4887.1: it is more than max_rise 5 above the last value 4815.1, which was read 3 days before it was last published. How fast it rose isn't known, so it may be a misread and isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true},
			"held back 4887.1: it is more than max_rise 5 above the last value 4815.1. How fast it rose isn't known, so it may be a misread and isn't published however often it is read. " + accept},
		{trigger.Hold{Value: 130.5, Last: 123.456, MaxRise: 0.07, TooBig: true},
			"held back 130.5: it is 7.044 above the last value 123.456. A rise of more than 7 (100 x max_rise) always waits for Accept, however long it took. " + accept},
	} {
		l := &logs{}
		r := &Runner{watch: config.Watch{Name: "house"}, logf: l.logf}
		r.logHold(c.h)
		if len(l.lines) != 1 || l.lines[0] != "watch house: "+c.want {
			t.Errorf("logHold(%+v)\n got %q\nwant %q", c.h, l.lines, c.want)
		}
	}
}
