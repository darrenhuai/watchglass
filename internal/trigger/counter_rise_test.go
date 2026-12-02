package trigger

// A counter that follows a real climb and refuses a persistent misread
// (counter.go: never down within reason, too fast to be the meter). The
// tests marked "v0.1.13:" say what that version did instead.

import (
	"fmt"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// meterSim is a counter value watch fed one reading per tick of a clock.
type meterSim struct {
	t       *testing.T
	e       *Evaluator
	now     time.Time
	ivl     time.Duration
	confirm int
	maxRise float64
	pubs    []float64
	lastAt  time.Time // when CounterLast last moved (what counter_state.updated keeps)
	last    float64
}

func newMeterSim(t *testing.T, confirm int, maxRise float64, ivl time.Duration) *meterSim {
	m := &meterSim{t: t, now: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), ivl: ivl, confirm: confirm, maxRise: maxRise}
	m.e = m.fresh()
	return m
}

func (m *meterSim) fresh() *Evaluator {
	e, err := New(config.Trigger{Type: "value", Confirm: m.confirm})
	if err != nil {
		m.t.Fatal(err)
	}
	e.SevenSeg = true
	e.Now = func() time.Time { return m.now }
	e.SetCounter(m.maxRise, config.Watch{Trigger: config.Trigger{Confirm: m.confirm}}.RiseConfirm())
	e.SetCounterBase(m.ivl)
	return e
}

// read shows s for one poll and advances the clock by the interval.
func (m *meterSim) read(s string) Event {
	ev := m.e.ObserveText(s)
	if ev.HasValue {
		m.pubs = append(m.pubs, ev.Value)
	}
	if l, ok := m.e.CounterLast(); ok && (l != m.last || m.lastAt.IsZero()) {
		m.last, m.lastAt = l, m.now
	}
	m.now = m.now.Add(m.ivl)
	return ev
}

// restart is what the runner does on boot: a new evaluator with the saved
// last value, the time it was saved and when it was read.
func (m *meterSim) restart(after time.Duration) {
	m.now = m.now.Add(after)
	l, _ := m.e.CounterLast()
	read := m.e.CounterLastRead()
	m.e = m.fresh()
	m.e.RestoreCounterAt(l, m.lastAt)
	m.e.RestoreCounterRead(read)
}

func num0(v float64) string { return fmt.Sprintf("%06.0f", v) }

// v0.1.13: 9 of 200 published, held for the whole climb. A rise
// per reading that swings past max_rise (3, 15, 3, 15 at max_rise 5) is
// a real climb and gets through.
func TestB3IrregularClimbGetsThrough(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v := 1000.0
	for i := 0; i < 10; i++ {
		m.read(num0(v))
	}
	held, longest := 0, 0
	for i := 0; i < 190; i++ {
		v += []float64{3, 15}[i%2]
		ev := m.read(num0(v))
		if ev.Held != nil {
			held++
			if held > longest {
				longest = held
			}
		} else {
			held = 0
		}
	}
	if len(m.pubs) < 180 || longest > 5 {
		t.Fatalf("irregular climb: %d values published, longest hold %d readings", len(m.pubs), longest)
	}
}

// v0.1.13: held from the restart to the end of the run. A meter
// climbing a steady +7 per reading at max_rise 5 keeps being published
// across a restart (v0.1.13 forgot the pace on a restart and never
// trusted a run's first step again).
func TestB3FastClimbAcrossRestart(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	v := 1000.0
	for i := 0; i < 100; i++ {
		v += 7
		m.read(num0(v))
	}
	m.restart(10 * time.Second)
	before := len(m.pubs)
	for i := 0; i < 100; i++ {
		v += 7
		m.read(num0(v))
	}
	if got := len(m.pubs) - before; got < 90 {
		t.Fatalf("after the restart only %d of 100 readings published (last %v, meter %v)", got, m.last, v)
	}
}

// v0.1.13: published after RiseConfirm readings. A top digit read
// the same wrong way for 30 minutes (a ghost segment, sun on the glass) is
// never published, at confirm 1, 2 and 3; the right value carries on after.
func TestB3PersistentTopDigitMisreadNeverPublished(t *testing.T) {
	for confirm := 1; confirm <= 3; confirm++ {
		m := newMeterSim(t, confirm, 20, 30*time.Second)
		for i := 0; i < 10; i++ {
			m.read("004815")
		}
		for i := 0; i < 60; i++ {
			m.read("804815")
		}
		for i := 0; i < 10; i++ {
			m.read("004816")
		}
		for _, p := range m.pubs {
			if p > 100000 {
				t.Fatalf("confirm %d: misread %v published", confirm, p)
			}
		}
		if m.last != 4816 {
			t.Fatalf("confirm %d: last %v, want 4816", confirm, m.last)
		}
	}
}

// As in v0.1.13: a real jump after the camera was off for a day, and
// after watchglass itself was down for a day, is published within
// RiseConfirm readings and the climb carries on.
func TestB3RealJumpAfterGap(t *testing.T) {
	for _, restart := range []bool{false, true} {
		m := newMeterSim(t, 3, 5, 30*time.Second)
		v := 1000.0
		for i := 0; i < 20; i++ {
			v++
			m.read(num0(v))
		}
		if restart {
			m.restart(24 * time.Hour)
		} else {
			m.now = m.now.Add(24 * time.Hour)
		}
		v += 300
		n := len(m.pubs)
		for i := 0; i < 10; i++ {
			v += 2
			m.read(num0(v))
		}
		if m.last < 1300 {
			t.Fatalf("restart %v: real jump not published after 10 readings (last %v, meter %v, %d published)", restart, m.last, v, len(m.pubs)-n)
		}
	}
}

// The rising misreads of TestCounterRisingMisreadsDontAgree, with the
// interval known: still never published.
func TestB3RisingMisreadsWithInterval(t *testing.T) {
	mis := []string{"804815", "904815", "914815", "954815", "984815"}
	for confirm := 1; confirm <= 3; confirm++ {
		m := newMeterSim(t, confirm, 20, 2*time.Second)
		for i := 0; i < 2*confirm+2; i++ {
			m.read("4815")
		}
		need := config.Watch{Trigger: config.Trigger{Confirm: confirm}}.RiseConfirm()
		for _, s := range mis[:need] {
			m.read(s)
		}
		for i := 0; i < 6; i++ {
			m.read("4816")
		}
		for _, p := range m.pubs {
			if p > 100000 {
				t.Fatalf("confirm %d: misread %v published", confirm, p)
			}
		}
	}
}

// The cost of the too-fast test, kept on purpose: a camera that froze on
// one frame and then shows the meter 300 kWh on, in one 30 s poll, is held
// until someone accepts it (AcceptRise, the watch page's Accept). v0.1.13
// published it after RiseConfirm readings.
func TestB3FrozenCameraJumpIsHeld(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 20; i++ {
		m.read("001000")
	}
	for i := 0; i < 20; i++ {
		m.read(num0(1300 + float64(i)))
	}
	if m.last != 1000 {
		t.Fatalf("frozen-camera jump published: last %v", m.last)
	}
}

// The held jump says it is too fast (one reading), and AcceptRise takes
// it: the next reading at or above it is published and the climb carries
// on. An accept of a value the counter has passed changes nothing.
func TestAcceptRiseReleasesAHeldJump(t *testing.T) {
	m := newMeterSim(t, 3, 5, 30*time.Second)
	for i := 0; i < 20; i++ {
		m.read("001000")
	}
	var ev Event
	for i := 0; i < 5; i++ {
		ev = m.read("001300")
	}
	h := ev.Held
	if h == nil || h.Lower || !h.TooFast || !h.OneReading || h.Value != 1300 || h.Last != 1000 {
		t.Fatalf("held jump: %+v", h)
	}
	if !m.e.AcceptRise(h.Value) {
		t.Fatal("AcceptRise(1300) refused")
	}
	if l, _ := m.e.CounterLast(); l != 1300 {
		t.Fatalf("last after the accept: %v", l)
	}
	if ev := m.read("001300"); !ev.HasValue || ev.Value != 1300 {
		t.Fatalf("the reading after the accept: %+v", ev)
	}
	for v := 1301.0; v < 1310; v++ {
		if ev := m.read(num0(v)); !ev.HasValue {
			t.Fatalf("%v after the accept: %+v", v, ev)
		}
	}
	if l, _ := m.e.CounterLast(); m.e.AcceptRise(l) || m.e.AcceptRise(l-1) {
		t.Fatal("AcceptRise took a value the counter has passed")
	}
	// A jump timed from the last value published, after a gap with
	// nothing read, says how long it was timed over.
	m.now = m.now.Add(10 * time.Minute)
	m.restart(0)
	for i := 0; i < 5; i++ {
		ev = m.read("009999")
	}
	if h := ev.Held; h == nil || !h.TooFast || h.OneReading || h.Over < 10*time.Minute {
		t.Fatalf("jump after a restart: %+v", ev.Held)
	}
}

// A numeric watch on a counter doesn't fire on a misread the counter
// holds as too fast, however long it is read.
func TestTooFastRunDoesntFire(t *testing.T) {
	e, err := New(config.Trigger{Type: "numeric", Op: "gt", Threshold: 5000, Confirm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	e.SevenSeg = true
	e.SetCounter(20, 3)
	e.SetCounterBase(30 * time.Second)
	read := func(s string) Event {
		ev := e.ObserveText(s)
		now = now.Add(30 * time.Second)
		return ev
	}
	for i := 0; i < 10; i++ {
		read("004815")
	}
	for i := 0; i < 60; i++ {
		if ev := read("804815"); ev.Fired || (ev.HasValue && ev.Value > 5000) {
			t.Fatalf("reading %d of the misread: %+v", i, ev)
		}
	}
}
