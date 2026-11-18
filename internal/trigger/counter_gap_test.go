package trigger

// A gap before a reading (unreadable polls, a camera outage, a restart)
// widens what a counter lets through as the meter climbing. It must widen
// it enough for a real climb, and no more than that for a misread.

import (
	"testing"
	"time"
)

// The meter read cleanly for a while, then n unreadable polls, then a
// misread that stays for 8 polls, then the right value again. The misread
// is never published, however many unreadable polls came before it (0 to
// 6). Before, the whole too-fast slack scaled with the time since the
// last trusted reading, so 3 unreadable polls let a +30 misread at
// max_rise 2 through, and 4 a +100 misread at max_rise 5: Home Assistant
// got the misread and the counter then held every right reading as lower.
func TestMisreadAfterUnreadablePollsIsHeld(t *testing.T) {
	for _, c := range []struct {
		name         string
		maxRise      float64
		ivl          time.Duration
		base, unread string
		mis, right   string
		misV, rightV float64
	}{
		{"+30 at max_rise 2, 5 s", 2, 5 * time.Second, "004859", "0048??", "004889", "004860", 4889, 4860},
		{"+100 at max_rise 5, 30 s", 5, 30 * time.Second, "004815", "00??15", "004915", "004816", 4915, 4816},
		{"+100 at max_rise 5, 30 s, blank", 5, 30 * time.Second, "004815", "", "004915", "004816", 4915, 4816},
	} {
		for n := 0; n <= 6; n++ {
			m := newMeterSim(t, 3, c.maxRise, c.ivl)
			for i := 0; i < 12; i++ {
				m.read(c.base)
			}
			for i := 0; i < n; i++ {
				m.read(c.unread)
			}
			for i := 0; i < 8; i++ {
				m.read(c.mis)
			}
			for i := 0; i < 8; i++ {
				m.read(c.right)
			}
			for _, p := range m.pubs {
				if p == c.misV {
					t.Errorf("%s after %d unreadable polls: the misread %v was published", c.name, n, c.misV)
					break
				}
			}
			if m.last != c.rightV {
				t.Errorf("%s after %d unreadable polls: counter at %v, want %v", c.name, n, m.last, c.rightV)
			}
		}
	}
}

// A camera that froze on 4859 and then shows the meter at 4871 (+12, more
// than 4 x max_rise 2 in one poll) is held for an accept, with or without
// one unreadable frame before the catch-up. Before, one '?' frame let it
// through after 5 agreeing readings, and no Accept was offered.
func TestFreezeCatchUpAfterOneUnreadableIsHeld(t *testing.T) {
	for n := 0; n <= 1; n++ {
		m := newMeterSim(t, 3, 2, 5*time.Second)
		for i := 0; i < 30; i++ {
			m.read("004859")
		}
		for i := 0; i < n; i++ {
			m.read("0048??")
		}
		var h *Hold
		for i := 0; i < 8; i++ {
			h = m.read("004871").Held
		}
		if m.last != 4859 || h == nil || !h.TooFast {
			t.Errorf("after %d unreadable frames: counter at %v, hold %+v; want 4859 and held as too fast", n, m.last, h)
		}
		if !m.e.AcceptRise(4871) {
			t.Errorf("after %d unreadable frames: the catch-up can't be accepted", n)
		}
	}
}

// climbsThrough reports whether a meter climbing step a poll was still
// followed at the end (not held, and the counter within a few readings of
// the meter, which the median lags by).
func climbsThrough(m *meterSim, v, step float64) bool {
	var h *Hold
	for i := 0; i < 40; i++ {
		v += step
		h = m.read(num0(v)).Held
	}
	return h == nil && m.last >= v-5*step
}

// A meter that climbs faster than max_rise (a limit set a little low)
// keeps being published across a gap: unreadable polls, a camera that
// doesn't answer, watchglass stopped. configuration.md says such a limit
// only makes the climb reach Home Assistant late; a fix that added only
// max_rise per interval of the gap froze these meters until an accept.
func TestFastClimbAcrossGaps(t *testing.T) {
	// +7 a poll at max_rise 5, as TestB3FastClimbAcrossRestart.
	for _, unreadable := range []bool{false, true} {
		for _, gap := range []int{1, 3, 6, 10, 120} {
			m := newMeterSim(t, 3, 5, 30*time.Second)
			v := 1000.0
			for i := 0; i < 100; i++ {
				v += 7
				m.read(num0(v))
			}
			for i := 0; i < gap; i++ {
				v += 7
				if unreadable {
					m.read("00????")
				} else {
					m.now = m.now.Add(m.ivl)
				}
			}
			if !climbsThrough(m, v, 7) {
				t.Errorf("+7 a poll at max_rise 5, %d polls missed (unreadable %v): counter stuck at %v", gap, unreadable, m.last)
			}
		}
	}
	for _, stop := range []time.Duration{time.Minute, 10 * time.Minute, time.Hour, 24 * time.Hour} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		v := 1000.0
		for i := 0; i < 100; i++ {
			v += 7
			m.read(num0(v))
		}
		m.restart(stop)
		v += 7 * float64(stop/m.ivl)
		if !climbsThrough(m, v, 7) {
			t.Errorf("+7 a poll at max_rise 5, watchglass stopped %v: counter stuck at %v", stop, m.last)
		}
	}
	// +3 a poll at max_rise 1, with unreadable polls or an outage.
	for n := 0; n <= 3; n++ {
		m := newMeterSim(t, 3, 1, 30*time.Second)
		v := 1000.0
		for i := 0; i < 30; i++ {
			v += 3
			m.read(num0(v))
		}
		for i := 0; i < n; i++ {
			v += 3
			m.read("00????")
		}
		if !climbsThrough(m, v, 3) {
			t.Errorf("+3 a poll at max_rise 1 after %d unreadable polls: counter stuck at %v", n, m.last)
		}
	}
	for _, gap := range []int{2, 5, 10, 60} {
		m := newMeterSim(t, 3, 1, 30*time.Second)
		v := 1000.0
		for i := 0; i < 30; i++ {
			v += 3
			m.read(num0(v))
		}
		m.now = m.now.Add(time.Duration(gap) * m.ivl)
		v += 3 * float64(gap)
		if !climbsThrough(m, v, 3) {
			t.Errorf("+3 a poll at max_rise 1 after a %d-poll outage: counter stuck at %v", gap, m.last)
		}
	}
}

// The slack a misread read with no gap has to beat is 4 x max_rise,
// whatever the meter's pace: a meter climbing +7 a poll at max_rise 5 (a
// limit set a little low), then a misread +26 above the last reading,
// read at once and kept. Before, the slack was 4 x the pace (28), and the
// misread was published; every right reading after it was then held as
// lower.
func TestPaceDoesNotWidenTheNoGapSlack(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v := 1000.0
	for i := 0; i < 60; i++ {
		v += 7
		m.read(num0(v))
	}
	mis := v + 26
	var h *Hold
	for i := 0; i < 10; i++ {
		h = m.read(num0(mis)).Held
	}
	for _, p := range m.pubs {
		if p == mis {
			t.Fatalf("the +26 misread with no gap (over 4 x max_rise 20) was published; counter now %v", m.last)
		}
	}
	if h == nil || !h.TooFast {
		t.Errorf("the misread isn't held as too fast: %+v", h)
	}
}

// A misread that follows the meter up (a ghost top digit, +100000) is held
// as too fast for a long time; it ends with one transitional frame (lower,
// or garbled higher) or a '?', or none, and the real meter shows again.
// The counter follows the real meter without an accept: the real reading
// is well below the held one, so it is timed from the last value
// published, over all the time the meter climbed under the misread.
// Before, the hold moved that time on with every held poll, and one
// transitional frame left the counter stuck and held until an accept.
func TestRealMeterFollowsAfterAHeldGhost(t *testing.T) {
	for _, odd := range []string{"", "low", "garble", "q"} {
		for _, c := range []struct {
			name          string
			maxRise, pace float64
			hold          int
		}{
			{"max_rise 50, +1 a poll, 8 h", 50, 1, 960},
			{"max_rise 2, +1 a poll", 2, 1, 120},
			{"max_rise 5, +7 a poll", 5, 7, 60},
		} {
			m := newMeterSim(t, 3, c.maxRise, 30*time.Second)
			v := 100000.0
			for i := 0; i < 60; i++ {
				v += c.pace
				m.read(num0(v))
			}
			for i := 0; i < c.hold; i++ {
				v += c.pace
				m.read(num0(v + 100000))
			}
			if _, ok := m.e.CounterHeld(); !ok {
				t.Fatalf("%s: the ghost isn't held as too fast", c.name)
			}
			switch odd {
			case "low":
				m.read(num0(v - 50000))
			case "garble":
				m.read(num0(v + 300000))
			case "q":
				m.read("00????")
			}
			if !climbsThrough(m, v, c.pace) {
				t.Errorf("%s, odd frame %q: counter stuck at %v, meter at %v", c.name, odd, m.last, v+40*c.pace)
			}
		}
	}
}

// restartHeld is restart with the hold the runner saved (CounterHeld,
// RestoreCounterHeld), as it was when the watch stopped.
func (m *meterSim) restartHeld(after time.Duration) {
	h, ok := m.e.CounterHeld()
	m.restart(after)
	if ok {
		m.e.RestoreCounterHeld(h)
	}
}

// A rise held as too fast is held again after a restart when the same
// misread is read (the docs' house setup: 30 s, max_rise 5, confirm 3),
// for any misread too fast in one reading and a stop of up to a few
// minutes. The real meter read after the restart is published as before.
func TestHeldRiseCarriesOnAcrossARestart(t *testing.T) {
	for _, mis := range []float64{4845, 4865, 4895, 4915} {
		for _, stop := range []time.Duration{5 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute} {
			for _, after := range []string{"misread", "real"} {
				m := newMeterSim(t, 3, 5, 30*time.Second)
				for i := 0; i < 12; i++ {
					m.read("004815")
				}
				for i := 0; i < 30; i++ {
					m.read(num0(mis))
				}
				m.restartHeld(stop)
				var h *Hold
				switch after {
				case "misread":
					for i := 0; i < 20; i++ {
						h = m.read(num0(mis)).Held
					}
					if m.last != 4815 || h == nil || !h.TooFast || !h.Resumed {
						t.Errorf("misread %v, stop %v: counter at %v, hold %+v; want 4815, held as too fast", mis, stop, m.last, h)
					}
				case "real":
					for i := 0; i < 10; i++ {
						h = m.read("004816").Held
					}
					if m.last != 4816 || h != nil {
						t.Errorf("real reading after misread %v, stop %v: counter at %v, hold %+v; want 4816", mis, stop, m.last, h)
					}
					if _, ok := m.e.CounterHeld(); ok {
						t.Errorf("real reading after misread %v, stop %v: the hold is still kept after a publish", mis, stop)
					}
				}
			}
		}
	}
}

// A hold isn't carried on by a reading long after it (heldResume): after
// a long stop, the meter may well have climbed to about the held value,
// and a reading is timed from the last value published, as any rise.
func TestHeldRiseNotCarriedOnAfterALongStop(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.read("004815")
	}
	for i := 0; i < 30; i++ {
		m.read("004845")
	}
	m.restartHeld(time.Hour)
	for i := 0; i < 10; i++ {
		m.read("004847")
	}
	if m.last != 4847 {
		t.Errorf("an hour after the hold the meter at 4847 isn't followed: counter at %v", m.last)
	}
}

// Unreadable polls after a short stop, or after one real reading, are not
// a stop: the held value read again 20 min later is still the misread,
// held as it is when nothing broke the run. The meter idle at 4815 and a
// +100 ghost. Before, a hold last read more than 10 min ago carried
// nothing on, and the ghost was published.
func TestHeldRiseOutlastsUnreadablePolls(t *testing.T) {
	for _, before := range []string{"restart", "real"} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.read("004815")
		}
		for i := 0; i < 12; i++ {
			m.read("004915")
		}
		if before == "restart" {
			m.restartHeld(30 * time.Second)
		} else {
			m.read("004815")
		}
		for i := 0; i < 40; i++ {
			m.e.CounterPolled()
			m.read("??????")
		}
		for i := 0; i < 10; i++ {
			m.e.CounterPolled()
			m.read("004915")
		}
		if m.last != 4815 {
			t.Errorf("%s, then 20 min unreadable: the ghost was published, counter at %v", before, m.last)
		}
		if _, ok := m.e.CounterHeld(); !ok {
			t.Errorf("%s, then 20 min unreadable: the ghost isn't held as too fast", before)
		}
	}
}

// heldMisreadThen is the house setup (30 s, max_rise 5, confirm 3) with
// the meter climbing at pace (a poll index gives the step), a misread x
// above it held as too fast for 6 polls (following the meter up, or
// staying put), then gap polls unread ('?', or a restart as long), then
// 40 polls of the real meter (real) or of the misread. It returns the
// sim, the meter's value at the end and how often the misread was
// published above the meter.
func heldMisreadThen(t *testing.T, pace func(i int) float64, x float64, tracking, restart bool, gap int, real bool) (*meterSim, float64, int) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v, i := 4800.0, 0
	step := func() { v += pace(i); i++ }
	for k := 0; k < 20; k++ {
		step()
		m.read(num0(v))
	}
	at := v + x
	mis := func() float64 {
		if tracking {
			return v + x
		}
		return at
	}
	for k := 0; k < 6; k++ {
		step()
		m.read(num0(mis()))
	}
	if _, ok := m.e.CounterHeld(); !ok {
		t.Fatalf("+%v isn't held as too fast", x)
	}
	if restart {
		m.restartHeld(time.Duration(gap) * m.ivl)
	}
	for k := 0; k < gap; k++ {
		step()
		if !restart {
			m.read("00????")
		}
	}
	pub := 0
	for k := 0; k < 40; k++ {
		step()
		r := v
		if !real {
			if r = mis(); r < v {
				break // the meter got past a misread that stays put
			}
		}
		if ev := m.read(num0(r)); ev.HasValue && ev.Value > v+5 {
			pub++
		}
	}
	return m, v, pub
}

// A meter that climbs on to about the value of a misread held as too fast,
// during unreadable polls or a restart, is followed again without an
// accept. Before, a reading within max_rise below the held value carried
// the hold on for 10 min and every later reading agreed with it: a +30
// misread, the meter at +4 a poll and 4 '?' polls, or a restart of 2 to 8
// min, left the counter at 4880 with the meter past 5080. The hold keeps
// the pace the meter kept, and a reading about where the meter has got to
// at that pace isn't the misread.
func TestMeterClimbingToAHeldMisreadIsFollowed(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, x := range []float64{30, 50, 100} {
			for _, p := range []float64{1, 2, 4} {
				for _, gap := range []int{0, 4, 8, 12, 16, 19} {
					if restart && gap == 0 {
						continue
					}
					m, v, _ := heldMisreadThen(t, func(int) float64 { return p }, x, true, restart, gap, true)
					if v-m.last > 3*p+6 {
						t.Errorf("+%v misread, meter +%v a poll, %d polls %s: counter %v, meter %v", x, p, gap, map[bool]string{false: "unread", true: "stopped"}[restart], m.last, v)
					}
				}
			}
		}
	}
}

// A misread held as too fast is still held after unreadable polls or a
// restart when it is read again: one that follows the meter up keeps its
// lead over where the meter is, and one that stays put, or follows a meter
// that slowed or stopped as it showed, isn't taken for a meter that
// climbed on to it.
func TestHeldMisreadStillHeldAfterAGap(t *testing.T) {
	paces := map[string]func(i int) float64{
		"+4":         func(int) float64 { return 4 },
		"+2/+6":      func(i int) float64 { return float64(2 + 4*(i%2)) },
		"+4 then 0":  func(i int) float64 { return float64(4 * min(1, max(0, 20-i))) },
		"+4 then +1": func(i int) float64 { return float64(1 + 3*min(1, max(0, 20-i))) },
	}
	for name, pace := range paces {
		for _, tracking := range []bool{true, false} {
			for _, restart := range []bool{false, true} {
				for _, x := range []float64{30, 50, 100} {
					for _, gap := range []int{1, 4, 8, 12, 16, 19} {
						m, v, pub := heldMisreadThen(t, pace, x, tracking, restart, gap, false)
						if pub > 0 {
							t.Errorf("meter %s, +%v misread (tracking %v), %d polls (restart %v): published %d times, counter %v, meter %v", name, x, tracking, gap, restart, pub, m.last, v)
						}
					}
				}
			}
		}
	}
}

// A misread that follows the meter up (a ghost +100) is held, then the
// display can't be read for hours while the meter climbs more than
// monoBand times max_rise, then the ghost shows again: it is still held,
// with or without a short restart or one real frame before the dark
// spell, and the real meter is followed when it shows. Before, a hold last
// read more than 10 min ago carried on only a reading within monoBand
// times max_rise of the held value, so the ghost, risen with the meter,
// was timed as an ordinary climb and published, and the real meter was
// then held as lower until Accept lower.
func TestClimbingGhostHeldThroughALongDarkSpell(t *testing.T) {
	for _, c := range []struct {
		name  string
		every int // polls per 1 kWh
		dark  int
	}{
		{"1 a poll, dark 20 min", 1, 40},
		{"6 kW, dark 3.3 h", 20, 400},
		{"3 kW, dark 5.8 h", 40, 700},
	} {
		for _, before := range []string{"none", "restart", "real"} {
			m := newMeterSim(t, 3, 5, 30*time.Second)
			v, i := 4800.0, 0
			step := func() {
				if i++; i%c.every == 0 {
					v++
				}
			}
			for k := 0; k < 20; k++ {
				step()
				m.read(num0(v))
			}
			for k := 0; k < 10; k++ {
				step()
				m.read(num0(v + 100))
			}
			if _, ok := m.e.CounterHeld(); !ok {
				t.Fatalf("%s, %s: the +100 ghost isn't held as too fast", c.name, before)
			}
			switch before {
			case "restart":
				m.restartHeld(30 * time.Second)
			case "real":
				step()
				m.read(num0(v))
			}
			for k := 0; k < c.dark; k++ {
				step()
				m.e.CounterPolled()
				m.read("??????")
			}
			pub := 0
			for k := 0; k < 10; k++ {
				step()
				m.e.CounterPolled()
				if ev := m.read(num0(v + 100)); ev.HasValue && ev.Value > v+50 {
					pub++
				}
			}
			if _, ok := m.e.CounterHeld(); pub > 0 || !ok {
				t.Errorf("%s, %s: the ghost was published %d times after the dark spell (held %v), counter %v, meter %v", c.name, before, pub, ok, m.last, v)
				continue
			}
			for k := 0; k < 12; k++ {
				step()
				m.e.CounterPolled()
				m.read(num0(v))
			}
			if m.last < v-5 || m.last > v {
				t.Errorf("%s, %s: the real meter isn't followed after the ghost: counter %v, meter %v", c.name, before, m.last, v)
			}
		}
	}
}
