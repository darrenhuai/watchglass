package trigger

import (
	"fmt"
	"math"
	"testing"
	"time"
)

// A second misread while a first one is held as too fast: the docs' house
// setup, 30 s polls, max_rise 5, confirm 3 (5 readings to agree). The
// meter reads 4815; a first misread is held; then a second, different one
// stays on the display.

// secondText is f as the display shows it, to a tenth.
func secondText(f float64) string { return fmt.Sprintf("%08.1f", math.Floor(f*10+1e-9)/10) }

// A second misread below the held one is timed from the meter as last
// seen, not from a reading of the held run: it is held unless the meter
// could have climbed to it since, at 4 x max_rise in one interval plus
// max_rise for each further one (the Rise limit section). Before, a
// reading that agreed with the held run was trusted, so a drop from the
// held misread was never too fast, and a held +1000 let a +500 through
// after a few polls. An odd frame, a dark spell or a restart in between
// changes nothing.
func TestSecondLowerMisreadUnderAHeldOne(t *testing.T) {
	const real, maxRise = 4815.0, 5.0
	type row struct {
		first float64
		k     int // polls the first misread is read
		dark  int
		low   bool // the first is a single frame below the meter
		s     float64
	}
	var rows []row
	for _, f := range []float64{4915, 5815} {
		for _, k := range []int{1, 2, 3, 5, 10, 20} {
			for _, s := range []float64{4845, 4875, 4915, 5315} {
				if s < f-maxRise {
					rows = append(rows, row{first: f, k: k, s: s})
				}
			}
		}
	}
	rows = append(rows,
		row{first: 4915, k: 10, dark: 4, s: 4875},
		row{first: 4615, k: 1, low: true, s: 4875},
		row{first: 4615, k: 1, low: true, s: 4880},
		row{first: 4615, k: 1, low: true, s: 4915},
	)
	for _, r := range rows {
		for _, restart := range []bool{false, true} {
			if restart && (r.low || r.k < 3) {
				// No hold to put back yet: a plain restart, timed from
				// the last value published (the Rise limit section).
				continue
			}
			name := fmt.Sprintf("first %v x%d, dark %d, restart %v, then %v", r.first, r.k, r.dark, restart, r.s)
			m := newMeterSim(t, 3, maxRise, 30*time.Second)
			for i := 0; i < 12; i++ {
				m.read(num0(real))
			}
			realAt := m.now.Add(-m.ivl)
			for i := 0; i < r.k; i++ {
				m.read(num0(r.first))
			}
			for i := 0; i < r.dark; i++ {
				m.read("00????")
			}
			if restart {
				// The runner saves the time of an unchanged last value at
				// most a minute apart (counterRefresh).
				m.lastAt = realAt.Add(-time.Minute)
				m.restartHeld(20 * time.Second)
			}
			pub := 0
			var held *Hold
			for i := 0; i < 10; i++ {
				ev := m.read(num0(r.s))
				if ev.HasValue && ev.Value > real+maxRise {
					pub++
				}
				held = ev.Held
			}
			// Intervals from the last real reading to the second misread;
			// after a restart, from up to a minute before it, and the stop.
			n := float64(r.k + r.dark + 1)
			allowed := r.s-real <= stepBand*maxRise+maxRise*(n-1)
			if restart && !allowed {
				allowed = r.s-real <= stepBand*maxRise+maxRise*(n+2)
				if allowed {
					continue // within the minute the saved time may be stale
				}
			}
			switch {
			case !allowed && pub > 0:
				t.Errorf("%s: published %d times, beyond what the meter could have climbed since it was last read (counter %v)", name, pub, m.last)
			case !allowed && (held == nil || !held.TooFast):
				t.Errorf("%s: not held as too fast for an accept: %+v", name, held)
			case allowed && pub == 0:
				// Within the documented allowance: the meter could have
				// climbed that far, so it is published once it agrees.
				t.Errorf("%s: held, though the meter could have climbed that far since it was last read", name)
			}
		}
	}
}

// What timing every run from the meter as last seen would open: a
// different misread above one held for long, with no restart, is held as
// the first one was. Max_rise per interval since the last real reading
// would cover it.
func TestHigherMisreadAfterALongHold(t *testing.T) {
	for _, c := range []struct {
		polls  int
		second float64
	}{
		{60, 4995}, {60, 5115}, {240, 5915}, {240, 4995}, {20, 4995}, {20, 5915},
	} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.read(num0(4815))
		}
		for i := 0; i < c.polls; i++ {
			m.read(num0(4915))
		}
		for i := 0; i < 10; i++ {
			if ev := m.read(num0(c.second)); ev.HasValue && ev.Value > 4820 {
				t.Fatalf("4915 held %d polls, then %v: published (counter %v)", c.polls, c.second, m.last)
			}
		}
	}
}

// restartSeen is restartHeld with the hold's Seen at the last poll, as the
// runner saves it.
func (m *meterSim) restartSeen(after time.Duration) {
	h, ok := m.e.CounterHeld()
	if ok {
		if seen := m.now.Add(-m.ivl); seen.After(h.At) {
			h.Seen = seen
		}
	}
	m.restart(after)
	if ok {
		m.e.RestoreCounterHeld(h)
	}
}

// secondHow puts what comes between the two misreads: nothing, a 20 s
// restart, one frame below the last value, or one frame of a third
// misread. v is the meter, climbing at pace a poll.
func secondHow(m *meterSim, how string, v *float64, pace float64) {
	switch how {
	case "restart":
		m.restartSeen(20 * time.Second)
	case "odd-low":
		*v += pace
		m.e.CounterPolled()
		m.read(secondText(m.last - 1))
	case "odd-third":
		*v += pace
		m.e.CounterPolled()
		m.read(secondText(*v + 5100))
	}
}

// A second misread above one held as too fast is held too, whatever comes
// between them: a restart, a frame below the last value, a third misread,
// or a dark spell. Before, anything that broke the run of agreeing
// readings timed the second misread from the last value published, at 4 x
// max_rise per interval over the whole hold, so after one odd frame +180
// got through after a 5 minute hold and +2100 after a dark hour.
func TestSecondMisreadAboveAHeldOne(t *testing.T) {
	for _, pace := range []float64{0, 0.025} {
		for _, hold := range []int{10, 60, 240} {
			for _, dark := range []int{0, 20, 60} {
				for _, how := range []string{"none", "restart", "odd-low", "odd-third"} {
					for _, lead := range []float64{180, 400, 1000, 5000} {
						m := newMeterSim(t, 3, 5, 30*time.Second)
						v := 4815.1
						for i := 0; i < 12; i++ {
							v += pace
							m.e.CounterPolled()
							m.read(secondText(v))
						}
						for i := 0; i < hold; i++ {
							v += pace
							m.e.CounterPolled()
							m.read(secondText(v + 100))
						}
						for i := 0; i < dark; i++ {
							v += pace
							m.e.CounterPolled()
							m.now = m.now.Add(m.ivl)
						}
						secondHow(m, how, &v, pace)
						var held *Hold
						for i := 0; i < 10; i++ {
							v += pace
							m.e.CounterPolled()
							ev := m.read(secondText(v + lead))
							if ev.HasValue && ev.Value > v+50 {
								t.Fatalf("pace %v, +100 held %d polls, %d dark, %s, then +%v: published (counter %v)", pace, hold, dark, how, lead, m.last)
							}
							held = ev.Held
						}
						if held == nil || !held.TooFast {
							t.Errorf("pace %v, +100 held %d polls, %d dark, %s, then +%v: not held for an accept: %+v", pace, hold, dark, how, lead, held)
						}
					}
				}
			}
		}
	}
}

// The real meter after a misread that stayed put while it climbed: at a
// house's pace it is followed whatever came between, and where it isn't
// (a meter climbing a good part of max_rise every poll, which the held
// value can't be told from, or one that climbed more than 100 x max_rise
// under it), it is held for an accept, as too fast or as too big, so the
// watch page offers Accept.
func TestRealMeterAfterAStaticMisread(t *testing.T) {
	for _, pace := range []float64{0.025, 0.5, 1.25, 2.5, 4, 6} {
		for _, hold := range []int{20, 60, 240} {
			for _, dark := range []int{0, 20} {
				for _, how := range []string{"none", "restart", "odd-low", "odd-third"} {
					m := newMeterSim(t, 3, 5, 30*time.Second)
					v := 4815.1
					for i := 0; i < 12; i++ {
						v += pace
						m.e.CounterPolled()
						m.read(secondText(v))
					}
					mis := v + 100
					for i := 0; i < hold; i++ {
						v += pace
						m.e.CounterPolled()
						m.read(secondText(mis))
					}
					for i := 0; i < dark; i++ {
						v += pace
						m.e.CounterPolled()
						m.now = m.now.Add(m.ivl)
					}
					secondHow(m, how, &v, pace)
					var held *Hold
					for i := 0; i < 30; i++ {
						v += pace
						m.e.CounterPolled()
						held = m.read(secondText(v)).Held
					}
					l, _ := m.e.CounterLast()
					if v-l <= 5+8*pace {
						continue // followed
					}
					name := fmt.Sprintf("pace %v, static +100 held %d polls, %d dark, %s", pace, hold, dark, how)
					if pace < 0.5 {
						t.Errorf("%s: a house meter isn't followed (counter %v, meter %v)", name, l, v)
					}
					if held == nil || !held.Waits() {
						t.Errorf("%s: stuck with no accept (counter %v, meter %v, held %+v)", name, l, v, held)
					}
				}
			}
		}
	}
}

// A second misread held while a first one is says how it rose itself,
// not what the first one jumped to: 4995.1 after 4915.1 is 180 above the
// last value, timed from the held 4915.1; 5315.1 under 5815.1 never
// jumped to 5815.1. Neither rose from the last value in one reading, so
// the hold names the second value and the time since the last value was
// published, and carries on the first hold's since.
func TestSecondMisreadSaysWhatJumped(t *testing.T) {
	for _, c := range []struct{ first, second float64 }{{4915.1, 4995.1}, {5815.1, 5315.1}} {
		for _, how := range []string{"none", "restart", "odd-low", "odd-third"} {
			secondSaysWhatJumped(t, c.first, c.second, how)
		}
	}
}

func secondSaysWhatJumped(t *testing.T, first, second float64, how string) {
	t.Helper()
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v := 4815.1
	for i := 0; i < 12; i++ {
		m.read(secondText(v))
	}
	for i := 0; i < 10; i++ {
		m.read(secondText(first))
	}
	secondHow(m, how, &v, 0)
	var h *Hold
	for i := 0; i < 10; i++ {
		h = m.read(secondText(second)).Held
		if h != nil && h.First != 0 && h.First != h.Value {
			t.Errorf("%v then %v, %s: %v held says it jumped to %v", first, second, how, h.Value, h.First)
		}
	}
	if h == nil || !h.TooFast || h.Value != second {
		t.Fatalf("%v then %v, %s: not held as too fast: %+v", first, second, how, h)
	}
	if h.First != second || h.OneReading || h.Over < 4*time.Minute || !h.Resumed {
		t.Errorf("%v then %v, %s: the hold says it began with %v (one reading %v, over %v, resumed %v), want %v over the 4 min or more since the last value, carried on", first, second, how, h.First, h.OneReading, h.Over, h.Resumed, second)
	}
}

// A display dark for a while with the camera polling, then one or two
// real readings of a meter that climbed more than max_rise meanwhile, then
// a misread that stays. No restart and nothing held before it. The first
// real reading starts a run and isn't trusted, while the median publishes
// the value from before the dark spell; a misread on the next poll is
// timed from that value too, not only from the meter as last read before
// the spell, so the spell gives it no head start. Before, timing it from
// the meter as last read alone let a +60 to +300 misread through after a
// 3 or 8 hour dark spell at a house's pace.
func TestMisreadAfterADarkSpellAndARealReading(t *testing.T) {
	for _, pace := range []float64{0.02, 0.25, 0.5} {
		for _, dark := range []int{10, 40, 360, 960} {
			for _, real := range []int{1, 2} {
				for _, lead := range []float64{60, 180, 300} {
					if math.Abs(lead-pace*float64(dark+real)) <= 10 {
						// The misread's lead over the meter is about what the
						// meter climbed in the dark, so it rises from the first
						// real reading as far as that rose from the one before
						// the spell, and agrees with it as a meter keeping its
						// pace (agrees, jumpStep). A matter for the pace rule,
						// not for the timing this test is about.
						continue
					}
					name := fmt.Sprintf("pace %v, %d polls dark, %d real, then +%v", pace, dark, real, lead)
					m := newMeterSim(t, 3, 5, 30*time.Second)
					v := 4815.1
					for i := 0; i < 12; i++ {
						v += pace
						m.e.CounterPolled()
						m.read(secondText(v))
					}
					for i := 0; i < dark; i++ {
						v += pace
						m.e.CounterPolled()
						m.now = m.now.Add(m.ivl)
					}
					for i := 0; i < real; i++ {
						v += pace
						m.e.CounterPolled()
						m.read(secondText(v))
					}
					var held *Hold
					pub := 0
					for i := 0; i < 10; i++ {
						v += pace
						m.e.CounterPolled()
						ev := m.read(secondText(v + lead))
						if ev.HasValue && ev.Value > v+6 {
							pub++
						}
						held = ev.Held
					}
					if pub > 0 || held == nil || !held.TooFast {
						t.Errorf("%s: published %d times, held %+v", name, pub, held)
					}
					// The real meter when the misread goes: followed, or held
					// for an accept.
					for i := 0; i < 12; i++ {
						v += pace
						m.e.CounterPolled()
						held = m.read(secondText(v)).Held
					}
					if l, _ := m.e.CounterLast(); v-l > 5+8*pace {
						t.Logf("%s: the real meter is held (counter %v, meter %v)", name, l, v)
						if held == nil || !held.TooFast {
							t.Errorf("%s: the real meter is stuck with no accept (counter %v, meter %v, held %+v)", name, l, v, held)
						}
					}
				}
			}
		}
	}
}
