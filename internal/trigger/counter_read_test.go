package trigger

// A rise timed from when the last value was published, where that value
// was read long before: the median publishes a value from before a dark
// spell on the first readings after it, and a restart keeps that time. The
// hold must not say the rise took the minutes since then.

import (
	"fmt"
	"testing"
	"time"
)

// After a dark spell, one odd frame among the first readings holds the
// real meter for an accept (K14's rule: the rise is timed from the last
// value, which the median published again on the first reading after the
// spell). It said "72 above the last value in 2 min" of a meter at 1 kW
// that had three days. Now it says how fast it rose isn't known, and when
// the last value was read. Whether it is held doesn't change.
func TestRiseAfterADarkSpellIsntTimedFromThePublish(t *testing.T) {
	for _, c := range []struct {
		name    string
		confirm int
		dark    time.Duration
		first   []string // after the dark, before 12 readings of the meter
		meter   string
	}{
		{"an odd frame first", 3, 72 * time.Hour, []string{"9887.1"}, "4887.1"},
		{"a lower frame second", 3, 72 * time.Hour, []string{"4887.1", "4715.1"}, "4887.1"},
		{"an odd frame second", 3, 72 * time.Hour, []string{"4887.1", "9887.1"}, "4887.1"},
		{"confirm 5, a week", 5, 168 * time.Hour, []string{"9983.1"}, "4983.1"},
		{"a misread after the meter", 3, 72 * time.Hour, []string{"4887.1"}, "5187.1"},
	} {
		m := newMeterSim(t, c.confirm, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.poll("4815.1")
		}
		for end := m.now.Add(c.dark); m.now.Before(end); {
			m.poll("")
		}
		for _, s := range c.first {
			m.poll(s)
		}
		var h *Hold
		for i := 0; i < 12; i++ {
			h = m.poll(c.meter).Held
		}
		if m.last != 4815.1 || h == nil || !h.Waits() {
			t.Fatalf("%s: last %v, held %+v; want %s held for an accept", c.name, m.last, h, c.meter)
		}
		if !h.Unknown || h.OneReading || h.Before != 0 || h.Cut || h.From != 0 {
			t.Errorf("%s: held as %+v, want how fast it rose not known", c.name, *h)
		}
		// 4815.1 was read before the dark and published again on the first
		// reading after it.
		if lr := h.LastRead; lr < c.dark || lr > c.dark+time.Duration(2*c.confirm)*m.ivl {
			t.Errorf("%s: LastRead %v, want about %v", c.name, lr, c.dark)
		}
	}
}

// A restart (or a Save) in the first readings after a dark spell: the
// time saved with the last value is when the median published it again
// after the spell, so a rise read after the restart is held as too fast
// from then. It said "290 above the last value in 7 min" of a meter that
// had a day. The time the value was read is kept with it, so the hold says
// how fast it rose isn't known, also when the restart put a hold back.
func TestRestartAfterADarkSpellIsntTimedFromThePublish(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		v := 4815.0
		for i := 0; i < 12; i++ {
			m.poll(fmt.Sprintf("%.1f", v))
			v += 0.1
		}
		for i := 0; i < 2880; i++ { // a day dark, the meter at 12 kW
			m.poll("")
		}
		v += 288
		m.poll(fmt.Sprintf("%.1f", v))
		m.poll(fmt.Sprintf("%.1f", v+0.1))
		last := m.last
		if keep {
			m.restart(30 * time.Second)
		} else {
			// A database without the column: what the timing says.
			l, _ := m.e.CounterLast()
			m.now = m.now.Add(30 * time.Second)
			m.e = m.fresh()
			m.e.RestoreCounterAt(l, m.lastAt)
		}
		var h *Hold
		for i := 0; i < 10; i++ {
			v += 0.1
			h = m.poll(fmt.Sprintf("%.1f", v)).Held
		}
		if m.last != last || h == nil || !h.Waits() {
			t.Fatalf("keep %v: last %v (was %v), held %+v; want the meter held for an accept", keep, m.last, last, h)
		}
		if !keep {
			if h.Unknown || h.Over > 10*time.Minute {
				t.Errorf("without when it was read: %+v, want timed from the publish", *h)
			}
			continue
		}
		if !h.Unknown || h.LastRead < 24*time.Hour || h.LastRead > 25*time.Hour {
			t.Errorf("held as %+v, want how fast it rose not known, the last value read a day before it was published", *h)
		}
		// Put back with the hold after another short restart, it says the same.
		m.restartSeen(20 * time.Second)
		for i := 0; i < 10; i++ {
			v += 0.1
			h = m.poll(fmt.Sprintf("%.1f", v)).Held
		}
		if h == nil || !h.Unknown || h.LastRead < 24*time.Hour {
			t.Errorf("after the hold was put back: %+v", h)
		}
	}
}

// A rise that is too fast even from when the last value was read says so
// over that time, not over the shorter time since it was published.
func TestRiseTooFastFromWhenTheLastValueWasRead(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v := 4815.0
	for i := 0; i < 12; i++ {
		m.poll(fmt.Sprintf("%.1f", v))
		v += 0.1
	}
	read := m.now.Add(-2 * m.ivl) // 4816.0, published once more after the gap
	for i := 0; i < 3; i++ {
		m.poll("")
	}
	m.poll("4835.1") // the meter, not agreed on yet
	if m.last != 4816 {
		t.Fatalf("last %v, want 4816 published on the reading after the gap", m.last)
	}
	m.restart(20 * time.Second)
	start := m.now
	var h *Hold
	for i := 0; i < 10; i++ {
		h = m.poll("5115.1").Held
	}
	if m.last != 4816 || h == nil || !h.TooFast || h.Unknown {
		t.Fatalf("last %v, held %+v; want 5115.1 held as too fast", m.last, h)
	}
	if want := start.Sub(read); h.Over != want || h.OneReading {
		t.Errorf("Over %v, want %v: since 4816 was read", h.Over, want)
	}
}

// A restart that puts a hold back takes the last value as the meter as last
// seen, at the time it was saved: when the median published that value
// again after a dark spell, a lower run after the restart was told "202
// above the last value in 14 min" of a meter that had two days. The
// readings of a fuzz seed (17244 of K18's text check), confirm 5.
func TestHoldPutBackAfterADarkSpellIsntTimedFromThePublish(t *testing.T) {
	m := newMeterSim(t, 5, 5, 30*time.Second)
	show := func(s string, n int) {
		for i := 0; i < n; i++ {
			m.poll(s)
		}
	}
	show("4815.3", 10)
	show("4815.4", 2)
	show("", 5760)
	show("4988.2", 1)
	show("", 960)
	show("5017.1", 1)
	show("5117.1", 3)
	show("5117.2", 3)
	show("5017.3", 3)
	show("5017.4", 4)
	show("5117.5", 10)
	show("5017.8", 1)
	m.restartSeen(20 * time.Second)
	show("5017.8", 2)
	show("5017.9", 1)
	show("1017.9", 1)
	show("5017.9", 1)
	show("5018", 3)
	h := m.poll("5018").Held
	if m.last != 4815.4 || h == nil || !h.Waits() || h.Value < 5017 || h.Value > 5019 {
		t.Fatalf("last %v, held %+v; want the meter held", m.last, h)
	}
	if !h.Unknown || h.LastRead < 48*time.Hour {
		t.Errorf("held as %+v, want how fast it rose not known, 4815.4 read two days before it was last published", *h)
	}
}

// A run that carries the hold on after an odd frame keeps saying how fast
// it rose isn't known.
func TestRiseNotTimedStaysSoAfterAnOddFrame(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	show := func(s string, n int) (h *Hold) {
		for i := 0; i < n; i++ {
			h = m.poll(s).Held
		}
		return h
	}
	show("4815.1", 12)
	show("", 8640)
	show("9887.1", 1)
	if h := show("4887.1", 12); h == nil || !h.Unknown {
		t.Fatalf("held %+v, want how fast it rose not known", h)
	}
	show("9887.1", 1)
	if h := show("4887.1", 6); m.last != 4815.1 || h == nil || !h.Unknown || !h.Resumed || h.LastRead < 72*time.Hour {
		t.Errorf("after an odd frame: last %v, held %+v", m.last, h)
	}
}

// An accepted value was read when it was accepted: a rise after it is
// timed from the accept, not from when the value before it was read.
func TestRiseAfterAnAcceptIsTimedFromIt(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("4815.1")
	}
	for i := 0; i < 6; i++ {
		m.poll("12.0") // a new meter
	}
	if !m.e.AcceptLower(12) {
		t.Fatal("AcceptLower(12) refused")
	}
	accepted := m.now
	var h *Hold
	for i := 0; i < 8; i++ {
		h = m.poll("312.0").Held
	}
	// The first readings of a number that long are taken for a misread of
	// the old form; the run starts at the fifth, two minutes after the
	// accept, timed from two intervals before it (the median's lag).
	if want := 3 * time.Minute; m.last != 12 || h == nil || !h.TooFast || h.Unknown || h.Over != want {
		t.Errorf("last %v, held %+v; want 312 held as too fast in %v since the accept at %v", m.last, h, want, accepted)
	}
}

// The same after AcceptRise: a misread right after the accept, with a
// lower frame read last, is timed from the accept, not from when the last
// value before it was read, three days before.
func TestMisreadAfterAnAcceptRiseIsTimedFromIt(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	show := func(s string, n int) (h *Hold) {
		for i := 0; i < n; i++ {
			h = m.poll(s).Held
		}
		return h
	}
	show("4815.1", 12)
	show("", 8640)
	show("9887.1", 1)
	if h := show("4887.1", 12); h == nil || !h.Unknown {
		t.Fatalf("held %+v, want how fast it rose not known", h)
	}
	show("4715.1", 1)
	if !m.e.AcceptRise(4887.1) {
		t.Fatal("AcceptRise(4887.1) refused")
	}
	h := show("5187.1", 6)
	if m.last != 4887.1 || h == nil || !h.TooFast || h.Unknown || h.Over > 2*time.Minute {
		t.Errorf("last %v, held %+v; want 5187.1 held as too fast since the accept", m.last, h)
	}
}
