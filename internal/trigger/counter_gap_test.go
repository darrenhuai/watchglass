package trigger

// A gap before a reading (unreadable polls, a camera outage, a restart)
// widens what a counter lets through as the meter climbing. It must widen
// it enough for a real climb, and no more than that for a misread.

import (
	"fmt"
	"math"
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
// the meter, which the median lags by). A meter that climbed more than
// 100 x max_rise since the last value published must have been held as
// too big first, and is accepted then.
func climbsThrough(m *meterSim, v, step float64) bool {
	big := v+3*step-m.last > 100*m.maxRise
	var h *Hold
	for i := 0; i < 40; i++ {
		v += step
		h = m.read(num0(v)).Held
		if big && i == 20 {
			if h == nil || !h.TooBig || h.TooFast || !m.e.AcceptRise(h.Value) {
				return false
			}
		}
	}
	return h == nil && m.last >= v-5*step
}

// A meter that climbs faster than max_rise (a limit set a little low)
// keeps being published across a gap: unreadable polls, a camera that
// doesn't answer, watchglass stopped. configuration.md says such a limit
// only makes the climb reach Home Assistant late; a fix that added only
// max_rise per interval of the gap froze these meters until an accept.
// A climb of more than 100 x max_rise (840 kWh in an hour, here) waits for
// one accept, and is followed after it (climbsThrough).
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

// The cost of holding a misread through a stop of any length, as the docs
// give it: the meter climbed to about the held value while watchglass was
// stopped, and is held until it is accepted, then followed. Below the
// held value's band it is followed on its own. (A misread after the same
// stop is TestHeldRiseCarriesOnAfterALongStop.)
func TestRealMeterAfterALongStopWaitsForAccept(t *testing.T) {
	for _, c := range []struct {
		meter  string
		follow bool
	}{{"004847", false}, {"004840", false}, {"004839", true}, {"004825", true}} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.read("004815")
		}
		for i := 0; i < 30; i++ {
			m.read("004845")
		}
		m.restartHeld(time.Hour)
		var h *Hold
		for i := 0; i < 10; i++ {
			h = m.read(c.meter).Held
		}
		want := mustParse(t, c.meter)
		if c.follow {
			if m.last != want {
				t.Errorf("an hour after the hold the meter at %v isn't followed: counter at %v, held %+v", want, m.last, h)
			}
			continue
		}
		if m.last != 4815 || h == nil || !h.TooFast {
			t.Errorf("an hour after the hold the meter at %v: counter at %v, held %+v; want it held as too fast", want, m.last, h)
			continue
		}
		if !m.e.AcceptRise(h.Value) {
			t.Errorf("the meter at %v can't be accepted", want)
		}
		if ev := m.read(c.meter); !ev.HasValue || ev.Value != want {
			t.Errorf("after the accept %v isn't published: %+v", want, ev)
		}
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

// nightGhost is the docs' house setup (30 s, max_rise 5, confirm 3,
// tenths shown): the meter climbs pe a poll for 40 polls, then a +lead
// misread that follows it up is read for 60 polls and held as too fast;
// then a 30 s restart or not, dark polls while the meter climbs pn a poll,
// and the misread again for 20 polls at pe. It returns how often the
// misread was published.
func nightGhost(t *testing.T, pe, pn, lead float64, dark int, restart bool) (pub int, m *meterSim, v float64) {
	t.Helper()
	m = newMeterSim(t, 3, 5, 30*time.Second)
	shown := func(f float64) float64 { return math.Floor(f*10+1e-9) / 10 }
	text := func(f float64) string { return fmt.Sprintf("%08.1f", shown(f)) }
	v = 4815.3
	for k := 0; k < 40; k++ {
		v += pe
		m.read(text(v))
	}
	for k := 0; k < 60; k++ {
		v += pe
		m.read(text(shown(v) + lead))
	}
	if _, ok := m.e.CounterHeld(); !ok {
		t.Fatal("the misread isn't held as too fast")
	}
	if restart {
		m.restartHeld(30 * time.Second)
	}
	for k := 0; k < dark; k++ {
		v += pn
		m.e.CounterPolled()
		m.read("")
	}
	for k := 0; k < 20; k++ {
		v += pe
		m.e.CounterPolled()
		if ev := m.read(text(shown(v) + lead)); ev.HasValue && ev.Value > shown(v)+2 {
			pub++
		}
	}
	return pub, m, v
}

// A misread that follows the meter up is held through a night of a dark
// display, with or without a restart as the night begins, when the house
// uses less at night than in the evening. Before, the hold's evening pace
// was projected over the whole night: a +30 misread over a meter that
// slowed down landed where that pace put the meter, so it was taken for
// the meter and published (16 times; +30 kWh in the Energy dashboard).
// Without a restart it took a night at half the evening's pace; with one,
// any slower night did, as the restart started the held run again.
func TestTrackingMisreadHeldThroughANight(t *testing.T) {
	for _, c := range []struct {
		name   string
		pe, pn float64
	}{
		{"3 kW evening, 0.3 kW night", 0.025, 0.0025},
		{"6 kW evening, 3 kW night", 0.05, 0.025},
		{"7 kW evening, 3.5 kW night", 7.0 / 120, 3.5 / 120},
	} {
		for _, restart := range []bool{false, true} {
			pub, m, v := nightGhost(t, c.pe, c.pn, 30, 960, restart)
			if _, ok := m.e.CounterHeld(); pub > 0 || !ok {
				t.Errorf("%s, 8 h dark, restart %v: the misread was published %d times (held %v), counter %v, meter %v", c.name, restart, pub, ok, m.last, v)
			}
		}
	}
}

// The same at paces the matrices of the final check found: a misread that
// follows a fast meter, the meter slowing down in the dark. After the dark
// the held run's pace was worked out again from the misread's own steps
// and projected back over the whole spell, so after a few readings the
// misread was taken for the meter. A run that carried the hold across more
// than 10 min with nothing read now never leaves it by the pace.
func TestTrackingMisreadHeldWhenTheMeterSlows(t *testing.T) {
	for _, c := range []struct {
		p, q, x float64
		dark    int
	}{{1, 0.5, 30, 200}, {1, 0.5, 100, 200}, {0.5, 0.05, 30, 700}, {1, 0.05, 30, 700}, {4, 2, 50, 21}} {
		for _, restart := range []bool{false, true} {
			m := newMeterSim(t, 3, 5, 30*time.Second)
			v := 4800.0
			for k := 0; k < 20; k++ {
				v += c.p
				m.read(num0(v))
			}
			for k := 0; k < 8; k++ {
				v += c.p
				m.read(num0(v + c.x))
			}
			if restart {
				m.restartHeld(30 * time.Second)
			}
			for k := 0; k < c.dark; k++ {
				v += c.q
				m.e.CounterPolled()
				m.read("??????")
			}
			pub := 0
			for k := 0; k < 40; k++ {
				v += c.q
				m.e.CounterPolled()
				if ev := m.read(num0(v + c.x)); ev.HasValue && ev.Value > v+6 {
					pub++
				}
			}
			if _, ok := m.e.CounterHeld(); pub > 0 || !ok {
				t.Errorf("pace %v then %v, +%v, dark %d, restart %v: the misread was published %d times (held %v), counter %v, meter %v", c.p, c.q, c.x, c.dark, restart, pub, ok, m.last, v)
			}
		}
	}
}

// The cost, as the docs give it: a misread +30 that follows the meter up
// is held, and the meter climbs to and past the held value in the dark at
// the pace it kept. Read again less than 10 min after the hold, the meter
// is followed on its own, where its pace puts it; after a longer dark
// spell nothing tells it from the misread, so it is held as too fast until
// it is accepted, and followed after that.
func TestRealMeterAfterALongDarkSpellWaitsForAccept(t *testing.T) {
	for _, c := range []struct {
		dark   int
		follow bool
	}{{16, true}, {40, false}, {200, false}} {
		for _, restart := range []bool{false, true} {
			m := newMeterSim(t, 3, 5, 30*time.Second)
			v := 4800.0
			for k := 0; k < 20; k++ {
				v += 4
				m.read(num0(v))
			}
			for k := 0; k < 6; k++ {
				v += 4
				m.read(num0(v + 30))
			}
			if restart {
				m.restartHeld(30 * time.Second)
			}
			for k := 0; k < c.dark; k++ {
				v += 4
				m.e.CounterPolled()
				m.read("??????")
			}
			for k := 0; k < 20; k++ {
				v += 4
				m.e.CounterPolled()
				m.read(num0(v))
			}
			h, held := m.e.CounterHeld()
			followed := m.last >= v-12 && m.last <= v
			if followed != c.follow || held == c.follow {
				t.Errorf("dark %d, restart %v: followed %v (counter %v, meter %v), held as too fast %v; want followed %v", c.dark, restart, followed, m.last, v, held, c.follow)
				continue
			}
			if c.follow {
				continue
			}
			if !m.e.AcceptRise(h.Value) {
				t.Errorf("dark %d, restart %v: the held %v can't be accepted", c.dark, restart, h.Value)
			}
			for k := 0; k < 10; k++ {
				v += 4
				m.e.CounterPolled()
				m.read(num0(v))
			}
			if m.last < v-12 || m.last > v {
				t.Errorf("dark %d, restart %v: after Accept the counter doesn't follow: counter %v, meter %v", c.dark, restart, m.last, v)
			}
		}
	}
}

// A restart puts the held run back with the hold, but the held value is
// not a trusted reading: the first step after the restart is no pace.
// With the run put back and prev left at zero, the first misread read
// after a restart made a pace of about 4800 a poll, and a +1000 misread
// a few readings later agreed with it and was published.
func TestRestoredHoldGivesNoPace(t *testing.T) {
	for _, dark := range []int{0, 1, 2} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		text := func(f float64) string { return fmt.Sprintf("%08.1f", math.Floor(f*10+1e-9)/10) }
		v := 4815.3
		for k := 0; k < 40; k++ {
			v += 0.025
			m.read(text(v))
		}
		for k := 0; k < 30; k++ {
			v += 0.025
			m.read(text(v + 30))
		}
		m.restartHeld(30 * time.Second)
		v += 0.025
		m.e.CounterPolled()
		m.read(text(v + 30))
		if p := m.e.counter.paceOf(); p > 1 {
			t.Errorf("dark %d: the first reading after the restart made a pace of %v", dark, p)
		}
		for k := 0; k < 3; k++ {
			v += 0.025
			m.e.CounterPolled()
			m.read(text(v))
		}
		for k := 0; k < dark; k++ {
			v += 0.025
			m.e.CounterPolled()
			m.read("")
		}
		pub := 0
		for k := 0; k < 12; k++ {
			v += 0.025
			m.e.CounterPolled()
			if ev := m.read(text(v + 1000)); ev.HasValue && ev.Value > v+500 {
				pub++
			}
		}
		if pub > 0 {
			t.Errorf("dark %d: a +1000 misread after the restart was published %d times, counter %v", dark, pub, m.last)
		}
	}
}
