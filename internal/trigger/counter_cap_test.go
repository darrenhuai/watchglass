package trigger

// What a counter may publish without an accept: never a value more than
// riseCap times max_rise above the last one (tooBig), whatever the
// timing; and a misread's own readings give a later one no head start.

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// poll is one poll as the runner makes it: s is what the display shows,
// "" for a poll that reads nothing (a dark display, a closed gate).
func (m *meterSim) poll(s string) Event {
	m.e.CounterPolled()
	if s == "" {
		m.now = m.now.Add(m.ivl)
		return Event{}
	}
	return m.read(s)
}

// shown is one text on the display for n polls.
type shown struct {
	text string
	n    int
}

// A run a little above a misread's own readings is timed from the meter
// as last seen too. Two readings of a misread that agree with each other
// count as the latest trusted reading, and with the default confirm
// nothing is held until the third, so a third misread a little above them
// was timed from the misread and published: 8722 for 3702, and after a
// night in the dark 804834 for 4834. Each row is held as too fast, the
// small ones too, which the limit on size doesn't cover.
func TestRunAboveAMisreadIsTimedFromTheMeter(t *testing.T) {
	for _, c := range []struct {
		name    string
		confirm int
		maxRise float64
		ivl     time.Duration
		real    string
		then    []shown
	}{
		{"8702 twice, then 8722", 3, 5, 30 * time.Second, "003702", []shown{{"008702", 2}, {"008722", 5}}},
		{"8702 twice, 3 min unreadable, then 8742", 3, 5, 30 * time.Second, "003702", []shown{{"008702", 2}, {"0?????", 6}, {"008742", 5}}},
		{"a ghost leading 8 at dusk and at dawn, 8 h dark", 3, 5, 30 * time.Second, "004815", []shown{{"804815", 2}, {"", 960}, {"804834", 5}}},
		{"confirm 5 at 10 s, 3762 twice, then 3782", 5, 5, 10 * time.Second, "003702", []shown{{"003762", 2}, {"003782", 9}}},
		{"water, +50 three times, 30 min dark, again", 5, 0.05, 30 * time.Second, "123.456", []shown{{"173.456", 3}, {"", 60}, {"173.656", 9}}},
		{"3902 twice, then 3922", 3, 5, 30 * time.Second, "003702", []shown{{"003902", 2}, {"003922", 5}}},
	} {
		heldMisread(t, c.name, newMeterSim(t, c.confirm, c.maxRise, c.ivl), c.real, c.then)
	}
}

// The steps of a run held as too fast never make the meter's pace faster.
// A second, higher misread whose step was that of the first agreed with
// it, so its step (+1000 here) became the pace, and the first misread,
// back on the display, was then within what the meter could climb in one
// reading. 8 for a 7, then 9, then 8 again was published.
func TestMisreadStepsAreNotThePace(t *testing.T) {
	for _, c := range []struct {
		name, real string
		then       []shown
	}{
		{"8702, 9702, then 8702", "007702", []shown{{"008702", 1}, {"009702", 1}, {"008702", 5}}},
		{"+60, +120, then +60", "003702", []shown{{"003762", 1}, {"003822", 1}, {"003762", 5}}},
	} {
		heldMisread(t, c.name, newMeterSim(t, 3, 5, 30*time.Second), c.real, c.then)
	}
}

// heldMisread reads the real meter for a while and then what c shows, and
// checks that nothing but the real value is published and the misread is
// held as too fast.
func heldMisread(t *testing.T, name string, m *meterSim, real string, then []shown) {
	t.Helper()
	for i := 0; i < 20; i++ {
		m.poll(real)
	}
	last := m.last
	var held *Hold
	for _, s := range then {
		for i := 0; i < s.n; i++ {
			held = m.poll(s.text).Held
		}
	}
	if m.last != last {
		t.Errorf("%s: published %v (the meter is at %s)", name, m.last, real)
	} else if held == nil || !held.TooFast {
		t.Errorf("%s: not held as too fast: %+v", name, held)
	}
}

// A held misread whose last digits flicker lets a smaller one through no
// sooner than a steady one: after a 10 minute hold of a +1000 misread, up
// to 120 above the meter as last read, as configuration.md says. The
// steps up of a flicker counted as the meter's pace, and +230 (flickering
// by 10) and +340 (by 15) got through.
func TestFlickeringHoldGivesNoMore(t *testing.T) {
	for _, flicker := range []int{0, 10, 15} {
		best := 0
		for rise := 20; rise <= 600; rise += 10 {
			m := newMeterSim(t, 3, 5, 30*time.Second)
			for i := 0; i < 20; i++ {
				m.poll("003702")
			}
			for i := 0; i < 20; i++ {
				m.poll(fmt.Sprintf("%06d", 4702+(i%2)*flicker))
			}
			for i := 0; i < 8; i++ {
				m.poll(fmt.Sprintf("%06d", 3702+rise))
			}
			if m.last > 3702 {
				best = rise
			}
		}
		if best != 120 {
			t.Errorf("+1000 held for 10 min, flickering by %d: a misread up to +%d gets through, want +120", flicker, best)
		}
	}
}

// capCase is a rise of exactly the limit, which is published, and one a
// little above it, which waits for an accept. gap gets the watch there
// with all the time a meter could want: the display dark, or watchglass
// stopped.
type capCase struct {
	confirm int
	maxRise float64
	ivl     time.Duration
	last    float64
	limit   float64
	over    float64
	dec     int
}

var capCases = []capCase{
	{3, 5, 30 * time.Second, 4815.1, 500, 500.1, 1},
	{1, 5, 30 * time.Second, 4815.1, 500, 500.1, 1},
	{5, 1, 5 * time.Second, 4815.1, 100, 100.1, 1},
	{3, 0.05, 30 * time.Second, 123.456, 5, 5.001, 3},
	{3, 0.07, 30 * time.Second, 123.456, 7, 7.001, 3},
	{3, 25, time.Hour, 4815.1, 2500, 2500.1, 1},
}

func (c capCase) text(v float64) string { return fmt.Sprintf("%08.*f", c.dec, v) }

var capGaps = map[string]func(m *meterSim, d time.Duration){
	"stopped": func(m *meterSim, d time.Duration) { m.restartHeld(d) },
	"dark": func(m *meterSim, d time.Duration) {
		for end := m.now.Add(d); m.now.Before(end); {
			m.poll("")
		}
	},
	"camera down": func(m *meterSim, d time.Duration) { m.now = m.now.Add(d) },
}

// A rise of more than 100 x max_rise is never published without an
// accept, however long it has been (two months with watchglass off, the
// display dark, or the camera down) and however many readings agree. A
// rise of 100 x max_rise is. Held, it says it is too big, not too fast,
// and after the accept the limit counts from the accepted value.
func TestBigRiseWaitsForAccept(t *testing.T) {
	for _, c := range capCases {
		for how, gap := range capGaps {
			d := 60 * 24 * time.Hour
			if how == "dark" {
				d = 30000 * c.ivl
			}
			name := fmt.Sprintf("confirm %d, max_rise %v, %s", c.confirm, c.maxRise, how)
			start := func() *meterSim {
				m := newMeterSim(t, c.confirm, c.maxRise, c.ivl)
				for i := 0; i < 12; i++ {
					m.poll(c.text(c.last))
				}
				gap(m, d)
				return m
			}

			m := start()
			for i := 0; i < 12; i++ {
				m.poll(c.text(c.last + c.limit))
			}
			if m.last != mustParse(t, c.text(c.last+c.limit)) {
				t.Errorf("%s: a rise of %v, 100 x max_rise, isn't published: counter at %v", name, c.limit, m.last)
			}

			m = start()
			var h *Hold
			for i := 0; i < 200; i++ {
				h = m.poll(c.text(c.last + c.over)).Held
				if m.last != c.last {
					t.Fatalf("%s: a rise of %v was published (%v) after %d readings", name, c.over, m.last, i+1)
				}
				if h != nil && (!h.TooBig || h.TooFast || !h.Waits()) {
					t.Fatalf("%s: a rise of %v is held as %+v, want too big and not too fast", name, c.over, h)
				}
			}
			if h == nil {
				t.Fatalf("%s: a rise of %v isn't held", name, c.over)
			}
			if r, ok := m.e.CounterHeld(); !ok || !r.Big || r.Value != h.Value {
				t.Errorf("%s: the hold isn't kept for a restart: %+v (%v)", name, r, ok)
			}
			if !m.e.AcceptRise(h.Value) {
				t.Fatalf("%s: the held %v can't be accepted", name, h.Value)
			}
			if ev := m.poll(c.text(h.Value)); !ev.HasValue || ev.Value != h.Value {
				t.Errorf("%s: after the accept %v isn't published: %+v", name, h.Value, ev)
			}
			// The limit counts from the accepted value now.
			gap(m, d)
			for i := 0; i < 12; i++ {
				m.poll(c.text(h.Value + c.limit))
			}
			want := mustParse(t, c.text(h.Value+c.limit))
			if m.last != want {
				t.Errorf("%s: a second rise of %v after the accept isn't published: counter at %v, want %v", name, c.limit, m.last, want)
			}
			gap(m, d)
			for i := 0; i < 12; i++ {
				m.poll(c.text(want + c.over))
			}
			if m.last != want {
				t.Errorf("%s: a rise of %v from %v was published: %v", name, c.over, want, m.last)
			}
		}
	}
}

func mustParse(t *testing.T, s string) float64 {
	t.Helper()
	var v float64
	if _, err := fmt.Sscanf(s, "%g", &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The limit doesn't apply to the first value a counter publishes, to a
// counter without max_rise, or to a lower value that is accepted.
func TestBigRiseLimitStaysOutOfTheWay(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 5; i++ {
		m.poll("804815")
	}
	if m.last != 804815 {
		t.Errorf("the first value, 804815, isn't published: counter at %v", m.last)
	}
	for i := 0; i < 5; i++ {
		m.poll("000012")
	}
	if !m.e.AcceptLower(12) {
		t.Fatal("the lower value can't be accepted")
	}
	if ev := m.poll("000012"); !ev.HasValue || ev.Value != 12 {
		t.Errorf("a lower value isn't published after its accept: %+v", ev)
	}

	e, err := New(config.Trigger{Type: "value", Confirm: 1})
	if err != nil {
		t.Fatal(err)
	}
	e.SetCounter(0, 2)
	e.SetCounterBase(30 * time.Second)
	for _, s := range []string{"4815", "904815"} {
		if ev := e.ObserveText(s); !ev.HasValue {
			t.Errorf("without max_rise %s isn't published: %+v", s, ev)
		}
	}
}

// A run that begins under the limit and climbs past it before enough
// readings agree stops there, and waits for an accept like any other.
func TestRunThatClimbsPastTheLimitWaits(t *testing.T) {
	m := newMeterSim(t, 5, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	m.restart(30 * 24 * time.Hour)
	v := 4815.0 + 490
	var h *Hold
	for i := 0; i < 40; i++ {
		h = m.poll(num0(v)).Held
		v += 4
	}
	if m.last != 4815 || h == nil || !h.TooBig || h.TooFast {
		t.Fatalf("counter at %v, held %+v; want it held as too big at 4815", m.last, h)
	}
	if r, ok := m.e.CounterHeld(); !ok || !r.Big {
		t.Errorf("the hold isn't kept for a restart: %+v (%v)", r, ok)
	}
	if !m.e.AcceptRise(h.Value) {
		t.Fatal("it can't be accepted")
	}
	for i := 0; i < 12; i++ {
		m.poll(num0(v))
		v += 4
	}
	if m.last < v-30 {
		t.Errorf("after the accept the counter doesn't follow: %v, meter %v", m.last, v)
	}

	// With confirm 1 the second reading is over the limit, and agrees
	// with the first: a numeric watch must not count it either.
	m = newMeterSim(t, 1, 5, 30*time.Second)
	m.poll("004815")
	m.restart(30 * 24 * time.Hour)
	m.poll("005314")
	if !m.e.counter.holds(5316, m.now) {
		t.Error("holds lets 5316 through, 501 above the last value")
	}
	if ev := m.poll("005316"); ev.HasValue {
		t.Errorf("5316, 501 above the last value, was published: %+v", ev)
	}
}

// One reading just over the limit doesn't keep the meter, just under it,
// waiting for an accept: the smaller value is judged by itself.
func TestJustUnderTheLimitAfterJustOverIt(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("4815.1")
	}
	m.restart(30 * 24 * time.Hour)
	m.poll("5315.2")
	for i := 0; i < 5; i++ {
		m.poll("5315.1")
	}
	if m.last != 5315.1 {
		t.Errorf("5315.1, 500 above the last value, isn't published after one reading of 5315.2: counter at %v", m.last)
	}
}

// A rise held for its size is put back after a restart of any length with
// the value it began with, and stays held. A Save with a larger max_rise
// that makes the rise small enough lets it go: it is judged by the new
// limit.
func TestBigRiseKeptThroughARestart(t *testing.T) {
	for _, stop := range []time.Duration{5 * time.Second, 9 * time.Minute, time.Hour, 24 * time.Hour} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.poll("004815")
		}
		m.restart(30 * 24 * time.Hour)
		for i := 0; i < 10; i++ {
			m.poll("005415")
		}
		m.restartHeld(stop)
		r, ok := m.e.CounterHeld()
		if !ok || !r.Big || r.Value != 5415 || r.First != 5415 {
			t.Fatalf("stopped %v: the hold put back is %+v (%v)", stop, r, ok)
		}
		var h *Hold
		for i := 0; i < 20; i++ {
			h = m.poll("005416").Held
		}
		if m.last != 4815 || h == nil || !h.TooBig || h.TooFast || !h.Resumed {
			t.Errorf("stopped %v: counter at %v, held %+v; want the same hold carried on", stop, m.last, h)
		}
		// The real meter after all, under the limit: judged by itself.
		for i := 0; i < 5; i++ {
			m.poll("004835")
		}
		if m.last != 4835 {
			t.Errorf("stopped %v: the meter at 4835 under a big rise isn't followed: counter at %v", stop, m.last)
		}
	}

	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	m.restart(30 * 24 * time.Hour)
	for i := 0; i < 10; i++ {
		m.poll("005415")
	}
	m.maxRise = 10
	m.restartHeld(5 * time.Second)
	if r, ok := m.e.CounterHeld(); ok {
		t.Errorf("after a Save with max_rise 10 (limit 1000) the +600 hold is still there: %+v", r)
	}
	for i := 0; i < 10; i++ {
		m.poll("005415")
	}
	if m.last != 5415 {
		t.Errorf("after a Save with max_rise 10 a +600 rise isn't published: counter at %v", m.last)
	}
}

// A meter that climbs more than 3 x max_rise on every reading is followed
// again after its rise is accepted: the latest reading, which the hold
// didn't trust, still gives its pace. A misread right after the accept is
// held as before.
func TestFastMeterFollowsAfterAccept(t *testing.T) {
	start := func() (*meterSim, float64) {
		m := newMeterSim(t, 1, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.poll("004815")
		}
		m.restart(30 * 24 * time.Hour)
		v := 5500.0
		var h *Hold
		for i := 0; i < 10; i++ {
			v += 16
			h = m.poll(num0(v)).Held
		}
		if h == nil || !h.TooBig || !m.e.AcceptRise(h.Value) {
			t.Fatalf("not held for an accept: %+v", h)
		}
		return m, v
	}
	m, v := start()
	for i := 0; i < 20; i++ {
		v += 16
		m.poll(num0(v))
	}
	if m.last < v-5*16 {
		t.Errorf("+16 a reading at max_rise 5 isn't followed after the accept: counter at %v, meter %v", m.last, v)
	}
	m, v = start()
	for i := 0; i < 20; i++ {
		m.poll(num0(v + 300))
	}
	if m.last > v {
		t.Errorf("a +300 misread right after the accept was published: %v", m.last)
	}

	// The latest reading before the accept was a misread, and stays: it is
	// timed from the accepted value, not only from itself.
	m = newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	m.restart(30 * 24 * time.Hour)
	for i := 0; i < 10; i++ {
		m.poll("005415")
	}
	m.poll("005715")
	if !m.e.AcceptRise(5415) {
		t.Fatal("5415 can't be accepted")
	}
	for i := 0; i < 20; i++ {
		m.poll("005715")
	}
	if m.last != 5415 {
		t.Errorf("5715, first read before 5415 was accepted, was published: %v", m.last)
	}
}

// A numeric watch that is a counter doesn't fire on a rise that is too
// big, however many readings agree, and does once it is accepted.
func TestNumericCounterIgnoresABigRise(t *testing.T) {
	e, err := New(config.Trigger{Type: "numeric", Op: "gt", Threshold: 5000, Confirm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	e.SetCounter(5, 3)
	e.SetCounterBase(30 * time.Second)
	read := func(s string) Event {
		now = now.Add(30 * time.Second)
		return e.ObserveText(s)
	}
	for i := 0; i < 6; i++ {
		read("4815")
	}
	now = now.Add(60 * 24 * time.Hour)
	for i := 0; i < 20; i++ {
		// After the first one the middle of the last three is 4815 still.
		if ev := read("5415"); ev.Fired || ev.HasValue && (i > 0 || ev.Value != 4815) {
			t.Fatalf("reading %d of a +600 rise: fired %v, value %v", i+1, ev.Fired, ev.HasValue)
		}
	}
	if !e.AcceptRise(5415) {
		t.Fatal("the rise can't be accepted")
	}
	fired := 0
	for i := 0; i < 4; i++ {
		if read("5415").Fired {
			fired++
		}
	}
	if fired != 1 {
		t.Errorf("after the accept it fired %d times, want 1", fired)
	}
}

// holds, which a numeric watch asks before a reading counts toward its
// alert, says what check does with the same reading when the Value is the
// latest reading (confirm 1), for random meters, misreads, gaps and
// restarts.
func TestHoldsSaysWhatCheckDoes(t *testing.T) {
	for seed := int64(0); seed < 300; seed++ {
		r := rand.New(rand.NewSource(seed))
		m := newMeterSim(t, 1, 5, 30*time.Second)
		v := 4815.0
		mis := 0.0
		for i := 0; i < 120; i++ {
			switch r.Intn(12) {
			case 0:
				mis = []float64{0, 0, 30, 100, 450, 600, 1000, -400}[r.Intn(8)]
			case 1:
				d := time.Duration(r.Intn(40)) * time.Hour
				m.now = m.now.Add(d)
				v += d.Hours() * []float64{0, 1, 30}[r.Intn(3)]
			case 2:
				m.restartHeld([]time.Duration{5 * time.Second, 5 * time.Minute, 5 * time.Hour}[r.Intn(3)])
			}
			v += r.Float64()
			x := math.Floor(v + mis)
			want := m.e.counter.holds(x, m.now)
			ev := m.poll(num0(x))
			if got := ev.Held != nil; got != want {
				t.Fatalf("seed %d, reading %d, %v (counter at %v): holds says %v, the Value is held: %v (%+v)", seed, i, x, m.last, want, got, ev.Held)
			}
		}
	}
}

// A misread held as too fast stays held after a stop of any length, as it
// does over a dark spell: it was published after 5 readings once the stop
// was over 10 minutes. The misread stays put or keeps its lead; after a
// 2 minute or a half hour hold, with or without an hour of dark before
// the stop.
func TestHeldRiseCarriesOnAfterALongStop(t *testing.T) {
	for _, lead := range []float64{30, 100, 300, 1000} {
		for _, hold := range []int{4, 60} {
			for _, dark := range []int{0, 120} {
				for _, stop := range []time.Duration{9 * time.Minute, 12 * time.Minute, time.Hour, 24 * time.Hour} {
					for _, tracking := range []bool{false, true} {
						const pace = 0.01 // 1.2 kW
						m := newMeterSim(t, 3, 5, 30*time.Second)
						v := 4815.1
						for i := 0; i < 12; i++ {
							v += pace
							m.poll(secondText(v))
						}
						at := v
						mis := func() string {
							if tracking {
								return secondText(v + lead)
							}
							return secondText(at + lead)
						}
						for i := 0; i < hold; i++ {
							v += pace
							m.poll(mis())
						}
						for i := 0; i < dark; i++ {
							v += pace
							m.poll("")
						}
						m.restartSeen(stop)
						v += pace * float64(stop/m.ivl)
						var h *Hold
						last := m.last
						for i := 0; i < 20; i++ {
							v += pace
							h = m.poll(mis()).Held
						}
						name := fmt.Sprintf("+%v (tracking %v) held %d polls, %d dark, stopped %v", lead, tracking, hold, dark, stop)
						if m.last != last || h == nil || !h.TooFast || !h.Resumed {
							t.Errorf("%s: counter at %v (was %v), held %+v", name, m.last, last, h)
							continue
						}
						// The real meter: followed where it is below the held
						// value's band, or else held for an accept and followed
						// after it.
						for i := 0; i < 12; i++ {
							v += pace
							h = m.poll(secondText(v)).Held
						}
						if m.last >= v-1 {
							continue
						}
						held, _ := m.e.CounterHeld()
						if h == nil || !h.Waits() || v < held.Value-5-1 {
							t.Errorf("%s: the meter at %v isn't followed: counter at %v, held %+v", name, v, m.last, h)
							continue
						}
						if !m.e.AcceptRise(h.Value) {
							t.Errorf("%s: the meter at %v can't be accepted: %+v", name, v, h)
						}
						for i := 0; i < 6; i++ {
							v += pace
							m.poll(secondText(v))
						}
						if m.last < v-1 {
							t.Errorf("%s: after the accept the counter is at %v, the meter at %v", name, m.last, v)
						}
					}
				}
			}
		}
	}
}

// A second misread above a held one is held after a stop of any length,
// as with nothing between, and after a dark spell that an odd frame ends.
// The time watchglass was stopped (and up to a minute before it, as the
// last save tells it) counted at 4 x max_rise per interval above the held
// value: after a 2 hour hold of +100, a 20 s restart let +140 through, a
// 3 minute one +260 and a 9 minute one +500.
func TestBiggerMisreadAfterAStopIsHeld(t *testing.T) {
	for _, hold := range []int{4, 20, 240} {
		for _, how := range []string{"stop", "dark, odd frame"} {
			for _, gap := range []time.Duration{20 * time.Second, 3 * time.Minute, 9 * time.Minute, 12 * time.Minute, time.Hour, 8 * time.Hour} {
				for rise := 120; rise <= 500; rise += 20 {
					m := newMeterSim(t, 3, 5, 30*time.Second)
					for i := 0; i < 12; i++ {
						m.poll("004815")
					}
					for i := 0; i < hold; i++ {
						m.poll("004915")
					}
					if how == "stop" {
						h, _ := m.e.CounterHeld()
						h.Seen = m.now.Add(-time.Minute)
						m.restart(gap)
						m.e.RestoreCounterHeld(h)
					} else {
						for end := m.now.Add(gap); m.now.Before(end); {
							m.poll("")
						}
						m.poll("004814")
					}
					var h *Hold
					for i := 0; i < 12; i++ {
						h = m.poll(num0(4815 + float64(rise))).Held
					}
					if m.last != 4815 || h == nil || !h.TooFast {
						t.Errorf("+100 held %d polls, %s %v, then +%d: counter at %v, held %+v", hold, how, gap, rise, m.last, h)
					}
				}
			}
		}
	}
}

// Below the held value's band a reading is judged by the time, as before:
// from the meter as last read after a stop of up to 10 minutes, and from
// the last value published, at 4 x max_rise per interval, after a longer
// one, where nobody knows how fast the meter climbed (configuration.md).
func TestBelowAHeldValueAfterAStop(t *testing.T) {
	for _, c := range []struct {
		stop time.Duration
		rise int
		pub  bool
	}{
		{9 * time.Minute, 100, true},
		{9 * time.Minute, 300, false},
		{12 * time.Minute, 300, true},
		{12 * time.Minute, 390, true},
		{12 * time.Minute, 395, false}, // max_rise below the held value: the band
	} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		for i := 0; i < 12; i++ {
			m.poll("004815")
		}
		for i := 0; i < 4; i++ {
			m.poll("005215")
		}
		m.restartSeen(c.stop)
		for i := 0; i < 8; i++ {
			m.poll(num0(4815 + float64(c.rise)))
		}
		if pub := m.last > 4815; pub != c.pub {
			t.Errorf("+400 held, stopped %v, then +%d: published %v, want %v", c.stop, c.rise, pub, c.pub)
		}
	}
}

// What a hold says of itself is true. A jump from a value other than the
// last one names it (From) instead of saying the value rose from the last
// one in one reading; and while the median still shows a value from
// before the jump, that value isn't said to have made it.
func TestHoldSaysWhatItJumpedFrom(t *testing.T) {
	// The real meter is back after a dark spell, 60 above the last value
	// and not agreed on yet, when a misread 400 above it shows.
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	for i := 0; i < 120; i++ {
		m.poll("")
	}
	for i := 0; i < 3; i++ {
		m.poll("004875")
	}
	ev := m.poll("005275") // the median is 4875 still
	if h := ev.Held; h == nil || h.Value != 4875 || !h.Cut || !h.Waits() || h.OneReading || h.From != 0 || h.First != 0 {
		t.Errorf("4875, read before the jump to 5275, is described by it: %+v", ev.Held)
	}
	for i := 0; i < 4; i++ {
		ev = m.poll("005275")
	}
	h := ev.Held
	if h == nil || !h.TooFast || h.Cut || h.Value != 5275 || h.First != 5275 {
		t.Fatalf("5275 isn't held as too fast: %+v", h)
	}
	if h.From != 4875 || h.OneReading || h.Over < time.Minute {
		t.Errorf("5275 jumped from 4875, more than a minute after 4815 was published; the hold says from %v, one reading %v, over %v", h.From, h.OneReading, h.Over)
	}

	// Only one frame of it: the meter, which carries on, still waits for
	// an accept, and says it was cut off, after a restart too.
	m = newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	for i := 0; i < 120; i++ {
		m.poll("")
	}
	for _, s := range []string{"004875", "004875", "004875", "005275", "004875", "004875", "004875", "004876"} {
		ev = m.poll(s)
	}
	if h := ev.Held; m.last != 4815 || h == nil || !h.Waits() || !h.Cut || h.OneReading || h.From != 0 {
		t.Errorf("4876, cut off by one frame of 5275: counter at %v, held %+v", m.last, ev.Held)
	}
	m.restartHeld(20 * time.Second)
	for i := 0; i < 6; i++ {
		ev = m.poll("004884")
	}
	if h := ev.Held; m.last != 4815 || h == nil || !h.Waits() || !h.Cut || h.OneReading || h.From != 0 {
		t.Errorf("4884, cut off, after a restart: counter at %v, held %+v", m.last, ev.Held)
	}

	// The real meter, over max_rise above the last value, after a held
	// misread: while the median still shows the misread, it is told as it
	// was held, not as a value that readings release.
	m = newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	for i := 0; i < 60; i++ {
		ev = m.poll("005115")
	}
	was := *ev.Held
	for i := 0; i < 2; i++ {
		h := m.poll("004835").Held
		if h == nil || h.Value != 5115 || !h.TooFast || !h.Resumed || h.OneReading != was.OneReading || h.Over != was.Over || h.First != was.First {
			t.Errorf("the misread 5115 in the median while the meter reads 4835: %+v, want it told as %+v", h, was)
		}
	}
}

// Once a held misread hasn't been read for more than 10 minutes, what
// carries it on may be the misread or the meter, which climbed there
// unseen. The hold then says which value it may be again (Before), not how
// the first one rose: "4847 is 32 above 4815 in one reading" was said of
// a meter at 1.3 kW after a day with watchglass stopped or the display
// dark. It stays so through a restart, an odd frame and a second gap.
func TestHoldAfterALongGapMayBeEither(t *testing.T) {
	const day = 24 * time.Hour
	stop := func(d time.Duration) func(*meterSim) { return func(m *meterSim) { m.restartSeen(d) } }
	dark := func(d time.Duration) func(*meterSim) {
		return func(m *meterSim) {
			for end := m.now.Add(d); m.now.Before(end); {
				m.poll("")
			}
		}
	}
	show := func(s string, n int) func(*meterSim) {
		return func(m *meterSim) {
			for i := 0; i < n; i++ {
				m.poll(s)
			}
		}
	}
	for _, confirm := range []int{1, 3, 5} {
		for _, c := range []struct {
			name   string
			steps  []func(*meterSim) // after 4815, before 8 readings of meter
			meter  string
			before float64
		}{
			{"stopped a day", []func(*meterSim){show("004845", 10), stop(day)}, "004847", 4845},
			{"dark a day", []func(*meterSim){show("004845", 10), dark(day)}, "004847", 4845},
			{"stopped two days, 60 up", []func(*meterSim){show("004845", 10), stop(2 * day)}, "004875", 4845},
			{"dark two days, 60 up", []func(*meterSim){show("004845", 10), dark(2 * day)}, "004875", 4845},
			{"stopped 20 days, 385 up", []func(*meterSim){show("005115", 10), stop(20 * day)}, "005200", 5115},
			{"the same misread, dark 20 min", []func(*meterSim){show("004845", 10), dark(20 * time.Minute)}, "004845", 4845},
			{"then a short restart", []func(*meterSim){show("004845", 10), stop(day), show("004847", 10), stop(20 * time.Second)}, "004848", 4845},
			{"then an odd frame", []func(*meterSim){show("004845", 10), stop(day), show("004847", 10), show("009847", 1)}, "004848", 4845},
			{"then another day", []func(*meterSim){show("004845", 10), stop(day), show("004847", 10), dark(day)}, "004850", 4845},
			{"an odd frame first, after the dark", []func(*meterSim){show("004845", 10), dark(day), show("009847", 1)}, "004847", 4845},
			{"an odd frame first, after the stop", []func(*meterSim){show("004845", 10), stop(day), show("009847", 1)}, "004847", 4845},
			{"a lower frame first, after the dark", []func(*meterSim){show("004845", 10), dark(day), show("000847", 1)}, "004847", 4845},
			{"an odd frame second, after the dark", []func(*meterSim){show("004845", 10), dark(2 * day), show("004875", 1), show("009875", 1)}, "004875", 4845},

			// Less than 10 minutes: it can only be the misread, or where
			// the meter's pace puts it, so how it rose is still said.
			{"stopped 9 min", []func(*meterSim){show("004845", 10), stop(9 * time.Minute)}, "004847", 0},
			{"dark 9 min", []func(*meterSim){show("004845", 10), dark(9 * time.Minute)}, "004847", 0},
			// Another misread says how it rose itself.
			{"another misread after it", []func(*meterSim){show("004845", 10), stop(day), show("004847", 10)}, "005147", 0},
		} {
			name := fmt.Sprintf("confirm %d, %s", confirm, c.name)
			if confirm == 1 && strings.Contains(c.name, "odd frame") {
				continue // the odd frame is the Value itself
			}
			m := newMeterSim(t, confirm, 5, 30*time.Second)
			show("004815", 12)(m)
			for _, step := range c.steps {
				step(m)
			}
			var h *Hold
			for i := 0; i < 2*confirm+4; i++ {
				h = m.poll(c.meter).Held
				// Until the Value is from after the gap, it is told as it
				// was held.
				if h != nil && h.Before != 0 && h.Value == 4845 && c.meter != "004845" {
					t.Errorf("%s, reading %d: %v is from before the gap, and says it may be %v again", name, i+1, h.Value, h.Before)
				}
				// 4847 is from after the first gap, also while it is the
				// median from before a second one.
				if h != nil && h.Value == 4847 && c.before != 0 && h.Before != 4845 {
					t.Errorf("%s, reading %d: 4847 has Before %v, want 4845", name, i+1, h.Before)
				}
			}
			if m.last != 4815 {
				t.Errorf("%s: published %v", name, m.last)
				continue
			}
			if h == nil || !h.TooFast || h.Value != mustParse(t, c.meter) || h.Before != c.before {
				t.Errorf("%s: held %+v, want %s held with Before %v", name, h, c.meter, c.before)
			}
			if r, ok := m.e.CounterHeld(); !ok || r.Before != c.before {
				t.Errorf("%s: the hold kept for a restart has Before %v (%v), want %v", name, r.Before, ok, c.before)
			}
		}
	}

	// A misread read only twice at dusk isn't held yet, the Value is still
	// the meter's, but the meter in its band at dawn isn't its jump either.
	m := newMeterSim(t, 3, 5, 30*time.Second)
	show("004815", 12)(m)
	show("004845", 2)(m)
	dark(day)(m)
	var h *Hold
	for i := 0; i < 6; i++ {
		h = m.poll("004847").Held
	}
	if m.last != 4815 || h == nil || !h.TooFast || h.Before != 4845 {
		t.Errorf("4845 read twice, a day dark, then 4847: counter at %v, held %+v; want it held with Before 4845", m.last, h)
	}
}

// A misread that shows right after an accept gets no more than it did
// without the limit. The accept is timed from the latest reading only
// when that one was the meter at the accepted value; timed from it always,
// one more interval (4 x max_rise) got through when another misread had
// shown last, or nothing had been read since a restart.
func TestMisreadRightAfterAnAccept(t *testing.T) {
	for _, c := range []struct {
		how  string
		then func(m *meterSim, mis string)
		max  [3]int // the largest rise published, confirm 1, 3 and 5
	}{
		{"accepted while the meter shows", func(m *meterSim, mis string) {}, [3]int{20, 20, 20}},
		{"restart after 1 h, accepted before a reading", func(m *meterSim, mis string) { m.restartSeen(time.Hour) }, [3]int{20, 40, 80}},
		{"restart after 24 h, accepted before a reading", func(m *meterSim, mis string) { m.restartSeen(24 * time.Hour) }, [3]int{20, 40, 80}},
		{"the misread was read once already", func(m *meterSim, mis string) { m.poll(mis) }, [3]int{20, 40, 80}},
		{"another misread was read once", func(m *meterSim, mis string) { m.poll("006115") }, [3]int{20, 40, 80}},
		{"a reading below the accepted value", func(m *meterSim, mis string) { m.poll("004815") }, [3]int{20, 40, 80}},
	} {
		for i, confirm := range []int{1, 3, 5} {
			best := 0
			for rise := 6; rise <= 200; rise++ {
				m := newMeterSim(t, confirm, 5, 30*time.Second)
				for k := 0; k < 12; k++ {
					m.poll("004815")
				}
				for k := 0; k < 20; k++ {
					m.poll("005115")
				}
				mis := num0(5115 + float64(rise))
				c.then(m, mis)
				if !m.e.AcceptRise(5115) {
					t.Fatalf("%s: 5115 can't be accepted", c.how)
				}
				for k := 0; k < 15; k++ {
					m.poll(mis)
				}
				if m.last > 5115 {
					best = rise
				}
			}
			if best > c.max[i] {
				t.Errorf("confirm %d, %s: a misread up to +%d is published right after the accept, want no more than +%d", confirm, c.how, best, c.max[i])
			}
		}
	}
}

// Over a gap only a value the meter, or the same misread, could have
// reached may be either. While the median still shows readings from before
// the gap they make the hold look recent, and a meter 90 up after two days
// was told as a jump from one of them. One the meter can't have reached
// jumped, after a stop too, and a value from before the run never takes the
// run's Before.
func TestOnlyWhatTheGapAllowsMayBeEither(t *testing.T) {
	show := func(m *meterSim, s string, n int) (h *Hold) {
		for i := 0; i < n; i++ {
			h = m.poll(s).Held
		}
		return h
	}
	start := func(confirm int) *meterSim {
		m := newMeterSim(t, confirm, 5, 30*time.Second)
		show(m, "004815", 12)
		return m
	}

	// 4845 held, 4875 read twice, two days dark, the meter, an odd frame.
	m := start(3)
	show(m, "004845", 10)
	show(m, "004875", 2)
	show(m, "", 5760)
	show(m, "004935", 1)
	show(m, "009935", 1)
	if h := show(m, "004935", 6); m.last != 4815 || h == nil || h.Value != 4935 || h.Before != 4875 {
		t.Errorf("the meter, 120 up after two days dark: counter at %v, held %+v; want Before 4875", m.last, h)
	}

	// A restart (or a Save, once the light is fixed) two readings after the
	// dark, while the median is still the misread.
	for _, confirm := range []int{3, 5} {
		m = start(confirm)
		show(m, "004845", 10)
		show(m, "", 5760)
		show(m, "004905", 2)
		m.restartSeen(20 * time.Second)
		if h := show(m, "004905", 12); m.last != 4815 || h == nil || h.Value != 4905 || h.Before != 4845 {
			t.Errorf("confirm %d, the meter 90 up after two days dark, and a restart then: counter at %v, held %+v; want Before 4845", confirm, m.last, h)
		}
	}

	// Nothing was held before the dark: the meter there (a stop kept the
	// median from showing it) is first held after it, as the median.
	m = start(5)
	show(m, "", 5760)
	show(m, "004988", 3)
	m.restartSeen(12 * time.Minute)
	show(m, "004989", 7)
	show(m, "", 2880)
	show(m, "005076", 3)
	show(m, "009076", 1)
	if h := show(m, "005076", 10); m.last != 4815 || h == nil || h.Value != 5076 || h.Before != 4989 {
		t.Errorf("the meter 87 up after a day dark, with nothing held before: counter at %v, held %+v; want Before 4989", m.last, h)
	}

	// +100 held for 2 h, a 20 s or a 12 min stop, and +400: no meter climbs
	// 300 in that.
	for _, stop := range []time.Duration{20 * time.Second, 12 * time.Minute} {
		m = start(3)
		show(m, "004915", 240)
		m.restartSeen(stop)
		if h := show(m, "005215", 8); m.last != 4815 || h == nil || h.Value != 5215 || h.Before != 0 || h.From != 4915 {
			t.Errorf("+100 held, stopped %v, then +400: counter at %v, held %+v; want it from 4915", stop, m.last, h)
		}
	}

	// +30 held for 2 h, 20 min dark, and a lower frame, which makes the
	// hold look recent: no meter climbs 400 in 20 min either.
	m = start(3)
	show(m, "004845", 240)
	show(m, "", 40)
	show(m, "000845", 1)
	if h := show(m, "005245", 8); m.last != 4815 || h == nil || h.Value != 5245 || h.Before != 0 || h.From != 4845 {
		t.Errorf("+30 held, 20 min dark, then +430: counter at %v, held %+v; want it from 4845", m.last, h)
	}

	// The median is always a few readings behind a misread that climbs with
	// the meter. That is no gap.
	m = start(5)
	v := 4815.0
	for i := 0; i < 240; i++ {
		v++
		m.poll(num0(v + 100))
	}
	var h *Hold
	for i := 0; i < 10; i++ {
		v++
		h = m.poll(num0(v + 119)).Held
	}
	if m.last != 4815 || h == nil || h.Before != 0 || h.From == 0 {
		t.Errorf("+100 climbing, then +119 with nothing unread: counter at %v, held %+v; want it from the held value", m.last, h)
	}

	// The meter after a day dark is still not held, with an odd frame in
	// between, when the display is dark again for 15 min.
	m = start(5)
	show(m, "004836", 4)
	show(m, "", 2880)
	show(m, "004902", 2)
	show(m, "009902", 1)
	show(m, "004902", 1)
	show(m, "", 30)
	for i := 0; i < 3; i++ {
		if h := show(m, "004903", 1); h == nil || h.Value != 4836 && h.Before != 4836 {
			t.Errorf("the meter 87 up after a day and 15 min dark, reading %d: held %+v, want Before 4836", i+1, h)
		}
	}

	// 4875, the meter, isn't agreed on yet when 5275 shows; a day dark, and
	// 5275 again: 4875, now the median, is still cut off by 5275, not it.
	m = start(5)
	show(m, "", 240)
	show(m, "004875", 3)
	show(m, "005275", 1)
	show(m, "", 2880)
	if h := show(m, "005275", 1); h == nil || h.Value != 4875 || !h.Cut || h.Before != 0 {
		t.Errorf("4875, cut off by 5275 a day before: %+v", h)
	}
}

// A frame below the last value ends a misread's run, but the median can
// still be the meter's value from before it: that one didn't jump. It said
// 4873 was "a jump from 4873 kWh".
func TestLowerFrameAfterAMisreadDoesntDescribeTheMeter(t *testing.T) {
	m := newMeterSim(t, 5, 5, 30*time.Second)
	for i := 0; i < 12; i++ {
		m.poll("004815")
	}
	for i := 0; i < 240; i++ {
		m.poll("")
	}
	for i := 0; i < 8; i++ {
		m.poll("004873") // the meter, one reading short of agreed on
	}
	for _, s := range []string{"004973", "004973", "004973", "000873"} {
		h := m.poll(s).Held
		if h == nil || h.Value != 4873 || h.From != 0 || h.OneReading {
			t.Errorf("after %s, 4873 from before the misread is held as %+v, want it not told as a jump", s, h)
		}
	}
}

// Nothing above 100 x max_rise is ever published without an accept:
// random meters, misreads, dark spells, stops, Saves that change the
// interval, "Move the box with it" and accepts, on the settings people
// use. The one check is on every value published.
func TestNothingBigIsPublishedWithoutAnAccept(t *testing.T) {
	const sequences = 1500
	published, accepts, held := 0, 0, 0
	for seed := 0; seed < sequences; seed++ {
		p, a, h := capSequence(t, seed)
		published, accepts, held = published+p, accepts+a, held+h
	}
	// The sequences do reach the limit, and get past it by an accept.
	if published < sequences*10 || accepts < sequences/20 || held < sequences/4 {
		t.Errorf("%d sequences published %d values, held %d readings as too big and accepted %d: too few to say anything", sequences, published, held, accepts)
	}
	t.Logf("%d sequences: %d values published, %d readings held as too big, %d of them accepted", sequences, published, held, accepts)
}

func capSequence(t *testing.T, seed int) (published, accepts, held int) {
	t.Helper()
	r := rand.New(rand.NewSource(int64(seed)))
	set := []struct {
		maxRise float64
		ivl     time.Duration
		dec     int
		last    float64
		paces   []float64
	}{
		{5, 30 * time.Second, 1, 4815.1, []float64{0, 0.02, 0.5, 4, 12}},
		{1, 5 * time.Second, 1, 4815.1, []float64{0, 0.003, 0.2, 2}},
		{0.05, 30 * time.Second, 3, 123.456, []float64{0, 0.002, 0.04, 0.2}},
		{10, 15 * time.Minute, 0, 37020, []float64{0, 0.3, 6, 30}},
		{25, time.Hour, 1, 4815.1, []float64{0, 1, 12, 60}},
	}[r.Intn(5)]
	m := newMeterSim(t, []int{1, 2, 3, 3, 5}[r.Intn(5)], set.maxRise, set.ivl)
	v, pace := set.last, set.paces[r.Intn(len(set.paces))]/float64(set.ivl)
	text := func(v float64) string {
		p := math.Pow(10, float64(set.dec))
		return fmt.Sprintf("%0*.*f", 8, set.dec, math.Floor(math.Max(v, 0)*p+1e-6)/p)
	}
	last, has, seen := 0.0, false, m.now
	limit := func() float64 { return 100*set.maxRise + 1e-6 }
	poll := func(s string) *Hold {
		if _, ok := m.e.CounterHeld(); ok && m.now.Sub(seen) >= time.Minute {
			seen = m.now
		}
		before := m.now
		ev := m.poll(s)
		v += pace * float64(m.now.Sub(before))
		if ev.HasValue {
			if has && ev.Value-last > limit() {
				t.Errorf("seed %d: published %v, %v above the last value %v (%.1f x max_rise) with no accept", seed, ev.Value, ev.Value-last, last, (ev.Value-last)/set.maxRise)
			}
			last, has = ev.Value, true
			published++
		}
		if ev.Held != nil && ev.Held.TooBig {
			held++
			if !BigRise(ev.Held.Value-ev.Held.Last, set.maxRise) || !ev.Held.Waits() {
				t.Errorf("seed %d: held as too big: %+v", seed, ev.Held)
			}
		}
		return ev.Held
	}
	restart := func(stop, ivl time.Duration) {
		h, ok := m.e.CounterHeld()
		per := m.ivl
		v += pace * float64(stop)
		m.ivl = ivl
		m.restart(stop)
		if ok {
			h.Seen, h.Per = seen, per
			h.Pace *= float64(ivl) / float64(per)
			m.e.RestoreCounterHeld(h)
		}
	}
	for i := 0; i < 8; i++ {
		poll(text(v))
	}
	var off float64
	static := ""
	for i := 0; i < 90; i++ {
		switch x := r.Float64(); {
		case x < 0.10: // another misread, or the real meter again
			off, static = 0, ""
			switch r.Intn(4) {
			case 0:
				off = set.maxRise * []float64{6, 20, 60, 99, 101, 130, 300, 2000, 160000}[r.Intn(9)]
			case 1:
				off = set.maxRise * float64(r.Intn(150))
				static = text(v + off)
			}
		case x < 0.13: // a dark spell
			for k := 1 + r.Intn(300); k > 0; k-- {
				poll("")
			}
		case x < 0.15: // the camera down for up to ten days
			d := time.Duration(r.Int63n(int64(240 * time.Hour)))
			m.now, v = m.now.Add(d), v+pace*float64(d)
		case x < 0.17:
			restart([]time.Duration{time.Second, 20 * time.Second, 5 * time.Minute, 40 * time.Minute, 24 * time.Hour, 720 * time.Hour}[r.Intn(6)], m.ivl)
		case x < 0.18: // a Save with another interval
			restart(2*time.Second, max(set.ivl*time.Duration(1+r.Intn(8))/4, time.Second))
		case x < 0.19: // Move the box with it
			restart(time.Second, m.ivl)
		case x < 0.22: // one odd frame
			poll(text(v + set.maxRise*float64(r.Intn(4000)-1000)))
		case x < 0.24:
			poll("0?????")
		}
		s := static
		if s == "" {
			s = text(v + off)
		}
		if h := poll(s); h != nil && r.Float64() < 0.03 {
			if h.Lower && m.e.AcceptLower(h.Value) || !h.Lower && m.e.AcceptRise(h.Value) {
				last = h.Value
				m.last, m.lastAt = last, m.now
				if h.TooBig {
					accepts++
				}
			}
		}
	}
	return published, accepts, held
}
