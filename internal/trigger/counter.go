package trigger

import (
	"math"
	"time"
)

// A counter is a number that only goes up: the kWh on an electricity
// meter, the m³ on a water meter. Home Assistant sums it (state_class
// total_increasing) and takes any drop as a new meter, so one misread
// frame that reaches it either adds a meter's worth of energy to the
// Energy dashboard (a top digit read 8 for 3) or starts a fake new cycle
// (a drop). The gate below stands between the filtered Value and
// everything that publishes it.
//
// Never down: a value lower than the last one published is held back.
// It is not published and not recorded as the value until the display
// shows the last value or more again, or someone accepts it on the watch
// page (a replaced meter, AcceptLower).
//
// Rise limit: with MaxRise set, a value more than MaxRise above the last
// one is held until need readings in a row, as read, agree on the jump
// (agrees), and then published. The count is of readings, not of
// filtered values: the median keeps a burst of misreads for as many
// readings as the burst was long, so counting its output would let a
// burst of confirm misreads through. need is the whole median window
// (config.Watch.RiseConfirm), so a jump has to be read on every reading
// the Value is taken from, where an ordinary change only needs most of
// them. A misread top digit is gone again by the next reading; a real
// jump (the camera was off for a day) stays and gets through. So does a
// meter that climbs faster than MaxRise on every reading (a limit set a
// little low, a long poll in heavy use): it keeps a pace, and a reading
// that carries on at that pace agrees too.
//
// The pace only ever comes from readings already trusted (paceOf): a
// step between two readings within the limit, or a step that agreed. The
// reading that starts a jump never widens its own window, so a second
// misread higher than the first doesn't agree with it just because the
// first one was a big step.
//
// Never down, within reason: a reading at or above the jump by no more
// than monoBand times MaxRise also agrees. A meter whose rise per reading
// swings past the limit (3, 15, 3 with MaxRise 5), or that climbs faster
// than MaxRise right after a restart (when the pace is gone), still gets
// through once need readings agree.
//
// Too fast to be the meter: a reading that starts a run by rising faster
// than stepBand times MaxRise per interval (SetCounterBase) can't be a
// meter turning, however long it is read: a top digit misread the same
// way for minutes (a ghost segment, glare, a nudged box). Such a run is
// never released by agreement; it is held until someone accepts it on the
// watch page (AcceptRise). The rise is timed from the latest reading when
// that one was trusted, or else from the last value published, so a gap
// (a camera outage, a restart, a closed gate, unreadable readings) widens
// the allowance by the time it lasted, and a real jump after the camera
// was off for a day still gets through. A camera that froze on one frame
// and then shows the meter far ahead in one poll is held: nothing tells
// it from a misread.

// Hold says why a counter's value was held back, for the log and the
// watch page.
type Hold struct {
	// Value is the value held back, Last the last one published.
	Value float64
	Last  float64
	// Lower: Value is below Last (never down). Otherwise it rose more than
	// MaxRise, and Count of Need readings in a row have agreed on it.
	Lower bool
	Count int
	Need  int
	// MaxRise is the limit the jump went over (not Lower).
	MaxRise float64
	// TooFast: the jump rose faster than the meter can, so agreeing
	// readings don't release it; only an accept does (AcceptRise). The
	// rise was timed over one reading (OneReading), or else over Over, the
	// time since Last was published.
	TooFast    bool
	OneReading bool
	Over       time.Duration
}

type counterGate struct {
	maxRise float64
	need    int
	last    float64
	has     bool
	// jump is the latest reading of a rise over maxRise being confirmed,
	// and run how many readings in a row have agreed on it (observe).
	jump float64
	run  int
	// jumpStep is how far jump rose from the reading before it, and
	// jumpPaced whether that step can be taken as the meter's pace: the
	// reading before was trusted, or jump itself agreed with the run.
	jumpStep  float64
	jumpPaced bool
	// prev is the latest reading, and prevOK whether it was trusted:
	// within the limit and not below the last value, or agreeing with a
	// run. A step is only a pace when it starts at a trusted reading.
	prev   float64
	prevOK bool
	// paces are the latest trusted steps (addPace), the pace the meter
	// has been keeping. The largest of them counts (paceOf), so a meter
	// that alternates small and large steps keeps its large one.
	paces [4]float64
	np    int
	// base is the watch's interval (0 turns the too-fast test off).
	// lastAt is when last was published, restored or accepted, and prevAt
	// when prev was read. runBad marks a run that started too fast to be
	// the meter, and runOne and runOver say what it was timed over.
	base    time.Duration
	lastAt  time.Time
	prevAt  time.Time
	runBad  bool
	runOne  bool
	runOver time.Duration
}

// monoBand is how far above a jump, in MaxRise, a reading still agrees
// with it. stepBand is how fast, in MaxRise per interval, a run may start
// and still be the meter: 3 holds a real jump read with no time gap in a
// live replay of round 8's verifier, and 10 lets persistent glare through.
const (
	monoBand = 3
	stepBand = 4
)

// observe counts v, one number as read (before the median), toward a
// jump: run grows while readings over the limit agree with each other
// (agrees) and starts again at anything else.
func (c *counterGate) observe(v float64, now time.Time) {
	step, fromOK := v-c.prev, c.prevOK
	if !c.has || c.maxRise <= 0 || v-c.last <= c.maxRise {
		c.run = 0
		ok := !c.has || v >= c.last
		if ok && fromOK && c.has {
			c.addPace(step)
		}
		c.prev, c.prevOK, c.prevAt = v, ok, now
		return
	}
	agreed := c.run > 0 && c.agrees(v)
	if agreed {
		c.run++
		c.addPace(step)
	} else {
		c.run = 1
		c.runBad, c.runOne, c.runOver = c.tooFast(v, now)
	}
	c.jump, c.jumpStep, c.jumpPaced = v, step, fromOK || agreed
	c.prev, c.prevOK, c.prevAt = v, agreed, now
}

func (c *counterGate) addPace(step float64) {
	c.paces[c.np%len(c.paces)] = math.Max(step, 0)
	c.np++
}

// paceOf is the meter's pace: the largest of its latest trusted steps.
func (c *counterGate) paceOf() float64 {
	p := 0.0
	for _, s := range c.paces {
		p = math.Max(p, s)
	}
	return p
}

// agrees reports whether v, read after jump, carries on the same jump:
// it is within maxRise of jump (the display shows the same number); or
// it is above jump by no more than monoBand times maxRise (a meter only
// goes up, at an uneven pace); or by no more than maxRise plus twice the
// meter's pace (paceOf); or it rose from jump by about as much as jump
// rose from the trusted reading before it (a meter that went over the
// limit at its first step and keeps that pace). A misread top digit is
// none of these: the next reading drops back to the real number, and a
// second, different misread doesn't repeat the first one's step.
func (c *counterGate) agrees(v float64) bool {
	d := v - c.jump
	if math.Abs(d) <= c.maxRise {
		return true
	}
	if d < 0 {
		return false
	}
	if d <= monoBand*c.maxRise {
		return true
	}
	return d <= c.maxRise+2*c.paceOf() ||
		(c.jumpPaced && math.Abs(d-c.jumpStep) <= c.maxRise)
}

// holds reports whether v, read now and not yet observed, is a number
// the gate doesn't trust yet: lower than the last value, or over the rise
// limit with fewer than need readings, v among them, agreeing on it, or
// in a run that started too fast to be the meter. A numeric watch with a
// counter skips such a reading for its condition, so an alert never fires
// on a misread the Value holds back.
func (c *counterGate) holds(v float64, now time.Time) bool {
	if !c.has {
		return false
	}
	if v < c.last {
		return true
	}
	if c.maxRise <= 0 || v-c.last <= c.maxRise {
		return false
	}
	run := 1
	bad, _, _ := c.tooFast(v, now)
	if c.run > 0 && c.agrees(v) {
		run, bad = c.run+1, c.runBad
	}
	return run < c.need || bad
}

// SetCounter makes the Value a counter: never down, and, with maxRise
// above 0, held on a rise larger than that until need readings in a row
// agree. Call it before the first reading; it keeps the last value of an
// earlier SetCounter or RestoreCounter.
func (e *Evaluator) SetCounter(maxRise float64, need int) {
	if need < 1 {
		need = 1
	}
	if e.counter == nil {
		e.counter = &counterGate{}
	}
	e.counter.maxRise, e.counter.need = maxRise, need
}

// SetCounterBase gives the counter the watch's interval, which a rise is
// timed against (too fast to be the meter). Zero turns that test off.
func (e *Evaluator) SetCounterBase(base time.Duration) {
	if e.counter != nil {
		e.counter.base = base
	}
}

// RestoreCounter puts back the last value a counter published, kept
// across a restart, so a lower value read after it is still held back.
// It does nothing on a watch that isn't a counter.
func (e *Evaluator) RestoreCounter(last float64) {
	if e.counter == nil {
		return
	}
	e.counter.last, e.counter.has = last, true
	e.counter.run = 0
}

// RestoreCounterAt is RestoreCounter with the time the value was saved,
// so a rise read after the restart is timed from then.
func (e *Evaluator) RestoreCounterAt(last float64, at time.Time) {
	e.RestoreCounter(last)
	if e.counter != nil {
		e.counter.lastAt = at
	}
}

// CounterLast is the last value the counter published (or was restored
// or accepted), false before there is one or on a watch that isn't a
// counter.
func (e *Evaluator) CounterLast() (float64, bool) {
	if e.counter == nil || !e.counter.has {
		return 0, false
	}
	return e.counter.last, true
}

// AcceptLower takes v as the counter's last value although it is lower
// than the one published: the meter was replaced or reset. Values from v
// up are published from the next reading on. It reports false, changing
// nothing, when v isn't below the last value (a page shown before the
// display came back up) or the watch isn't a counter.
func (e *Evaluator) AcceptLower(v float64) bool {
	c := e.counter
	if c == nil || !c.has || !(v < c.last) {
		return false
	}
	c.last, c.run, c.lastAt = v, 0, e.Now()
	return true
}

// AcceptRise takes v as the counter's last value although it rose more
// than the counter lets through by itself: the meter really shows it (a
// camera that froze and caught up, a jump read with no time gap). Values
// from v up are published from the next reading on. It reports false,
// changing nothing, when v isn't above the last value (the counter has
// got there by itself) or the watch isn't a counter.
func (e *Evaluator) AcceptRise(v float64) bool {
	c := e.counter
	if c == nil || !c.has || !(v > c.last) {
		return false
	}
	c.last, c.lastAt, c.run, c.runBad = v, e.Now(), 0, false
	return true
}

// check passes v, the filtered value, (nil) when it may be published, and
// moves the last value to it; otherwise it says why it is held.
func (c *counterGate) check(v float64, now time.Time) *Hold {
	if !c.has {
		c.last, c.has, c.run, c.lastAt = v, true, 0, now
		return nil
	}
	// run is observe's: the median lags the readings, so a value passed
	// here while the readings already show a jump leaves the count alone.
	if v < c.last {
		return &Hold{Value: v, Last: c.last, Lower: true}
	}
	if c.maxRise <= 0 || v-c.last <= c.maxRise || (c.run >= c.need && !c.runBad) {
		c.last, c.lastAt = v, now
		return nil
	}
	h := &Hold{Value: v, Last: c.last, Count: c.run, Need: c.need, MaxRise: c.maxRise}
	if c.runBad {
		h.TooFast, h.OneReading, h.Over = true, c.runOne, c.runOver
	}
	return h
}

// tooFast reports whether v, starting a run, rose faster than stepBand
// times maxRise per base interval: from the latest reading when that one
// was trusted (one), or else from the last value published, timed half a
// median window before it was published (the median lags the readings it
// is taken from). over is the time the rise was timed over.
func (c *counterGate) tooFast(v float64, now time.Time) (bad, one bool, over time.Duration) {
	if c.base <= 0 || c.maxRise <= 0 {
		return false, false, 0
	}
	ref, at := c.prev, c.prevAt
	one = true
	if !c.prevOK || at.IsZero() {
		if c.lastAt.IsZero() {
			return false, false, 0
		}
		ref, at, one = c.last, c.lastAt.Add(-time.Duration(c.need/2)*c.base), false
	}
	over = now.Sub(at)
	f := 1.0
	if over > c.base {
		f = float64(over) / float64(c.base)
	}
	return v-ref > stepBand*c.maxRise*f, one, over
}
