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
// that one was trusted, or else from the latest trusted reading that
// wasn't a misread (the meter as last seen), and also from the last value
// published when that came later, or, with none since a restart or an
// accept, from the last value published (tooFast). So a
// gap (a camera outage, a restart, a closed gate, unreadable readings)
// widens the allowance by the time it lasted, and a real jump after the
// camera was off for a day still gets through. From a reading the gap
// adds MaxRise per interval, or the meter's pace when that is faster, to
// the slack, so a few unreadable readings before a misread add little;
// from the last value published (after a restart, where the pace is
// gone) the whole slack scales with the time. A camera that froze on one
// frame and then shows the meter far ahead in one poll is held: nothing
// tells it from a misread.
//
// A hold carries on: once a run is held as too fast, a run that starts
// again with about the same value (resumes) is held too, so one odd frame
// in the middle, or a restart, a Save or "Move the box with it" (the
// runner keeps the hold, RestoreCounterHeld), doesn't let the misread
// through as time the meter could have climbed in. A run well below the
// held value (the misread is gone, the real meter shows) is timed from
// the meter as last seen, before the misread, never from the misread: a
// meter that climbed for hours under a tracking misread follows again,
// while a second, smaller misread is held unless the meter could have
// climbed that far since. A run above the held value is timed from the
// held value, so a second, bigger misread is held whatever came between.
// The hold keeps the pace the
// meter kept (HeldRise.Pace, the slower of its pace before the misread
// and the misread's own), and a reading about where the meter has got to
// at that pace since the last value published (meterReaches) is the
// meter, not the misread: it neither carries the hold on nor agrees with
// a run held as too fast (leavesHold). So a meter that climbs on to about
// the held value during unreadable polls or a short restart is followed,
// while a misread that keeps its lead over the meter, or stays put while
// the meter stops, is held. That only holds for heldResume after the
// rise was last held: over a longer dark spell the meter's pace changes
// (it slows down for the night), and a misread that kept its lead lands
// where the old pace puts the meter. So however long nothing was read
// while watchglass ran, a run from maxRise below the held value up to
// what the misread could have climbed since carries the hold on, the
// real meter's too, until someone accepts it. A restart, a Save or "Move
// the box with it" puts the held run back too (RestoreCounterHeld), with
// the last value published as the meter as last seen, so the readings
// after it are judged as they would have been without it; so does one odd
// frame in between, whatever reading comes after it.
// The hold ends when a value is published or accepted. After watchglass
// was stopped longer than heldResume, nothing carries it on (timeStop).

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
	// Resumed: the run carries on a rise held as too fast before an odd
	// frame, a restart or another misread (HeldRise), so the hold keeps its
	// since. When it is the same misread again, First, OneReading and Over
	// are that hold's; a different misread says how it rose itself.
	Resumed bool
	// First is the value this too-fast hold began with, the one OneReading
	// and Over describe; Value moves on from it when a misread follows the
	// meter up.
	First float64
}

// HeldRise is a rise a counter holds as too fast to be the meter: the
// value held back, when it was last held (At), and what its rise was
// timed over (OneReading, Over, as in Hold). The runner keeps it across a
// restart (CounterHeld, RestoreCounterHeld).
type HeldRise struct {
	Value      float64
	At         time.Time
	OneReading bool
	Over       time.Duration
	// Pace is how much the meter rose per interval, as it was keeping
	// before the misread showed: resumes tells the real meter, climbing
	// on at that pace, from the misread by it.
	Pace float64
	// Seen is the last time the watch was running with the hold, read or
	// not, as the runner saved it (zero: At). RestoreCounterHeld times the
	// stop from it.
	Seen time.Time
	// First is the value first held in this hold, which OneReading and
	// Over describe: a misread that follows the meter up moves Value on
	// from it (zero: Value).
	First float64
	// Per is the interval the watch polled at when the hold was saved
	// (zero: the counter's own). A Save that shortens the interval doesn't
	// make the wait for the next poll at the old one a stop (timeStop).
	Per time.Duration
}

// firstOf is h.First, or Value for a hold saved without it.
func (h HeldRise) firstOf() float64 {
	if h.First == 0 {
		return h.Value
	}
	return h.First
}

// heldResume bounds three things. leavesHold and resumes tell the meter
// from the misread (meterReaches) only this long after the rise was last
// held as too fast; later, a reading in the hold's band is held. A hold
// put back after watchglass was stopped longer than this (heldStopped)
// carries on no run at all (resumes): the time it was off counts as time
// the meter could have climbed in. A watch polled less often than every
// heldResume/3 gets three intervals.
const heldResume = 10 * time.Minute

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
	// runPace is the meter's pace when the run started (trustedPace), or
	// the hold's when it carries one on, and runFrom the run's first
	// reading, read at runFromAt: a hold keeps the slower of runPace and
	// the pace the run itself kept (heldPace).
	runPace   float64
	runFrom   float64
	runFromAt time.Time
	// runResumed marks a run that carries on a hold (resumes), and
	// runFirst is the value its hold began with (HeldRise.First; zero
	// until the run is first held). held is the rise last held as too fast
	// (hasHeld), until a value is published or accepted.
	runResumed bool
	runFirst   float64
	// runLong marks a run held as too fast that carries the hold across
	// more than heldResume with nothing read (heldLong): the pace it keeps
	// after that is the misread's own over a few readings, and can't tell
	// the meter from it over the whole spell (leavesHold).
	runLong bool
	held    HeldRise
	hasHeld bool
	// heldStopped marks a hold put back after a stop longer than
	// heldResume (RestoreCounterHeld), until a run is held again; and
	// heldUntimed one whose stop isn't timed yet (timeStop).
	heldStopped bool
	heldUntimed bool
	// prevBad marks prev as a reading of a run that started too fast to be
	// the meter. trustV, read at trustAt, is the latest reading trusted
	// that wasn't one: the meter as last seen before a misread (zero
	// trustAt: none since the start, a restart with no hold put back, a
	// long stop or an accept). tooFast times a run from it, not from a
	// misread it trusted.
	prevBad bool
	trustV  float64
	trustAt time.Time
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
	c.timeStop(now)
	step, fromOK := v-c.prev, c.prevOK
	if !c.has || c.maxRise <= 0 || v-c.last <= c.maxRise {
		c.run = 0
		ok := !c.has || v >= c.last
		if ok && fromOK && c.has {
			c.addPace(step)
		}
		c.prev, c.prevOK, c.prevAt, c.prevBad = v, ok, now, false
		if ok {
			c.trustV, c.trustAt = v, now
		}
		return
	}
	long := c.heldLong(now)
	agreed := c.run > 0 && c.agrees(v) && !c.leavesHold(v, now)
	if agreed {
		c.run++
		c.addPace(step)
		c.runLong = c.runLong || long && c.runBad
	} else {
		c.run = 1
		bad, one, over, carries := c.tooFast(v, now)
		c.runBad, c.runOne, c.runOver = bad, one, over
		c.runPace, c.runFrom, c.runFromAt = c.trustedPace(), v, now
		c.runResumed = c.resumes(v, now)
		c.runFirst, c.runLong = 0, false
		if c.runResumed {
			c.runBad, c.runOne, c.runOver = true, c.held.OneReading, c.held.Over
			c.runPace, c.runFirst, c.runLong = c.held.Pace, c.held.firstOf(), long
		} else if carries {
			// Another misread while a rise is held as too fast: the hold
			// carries on and keeps its since, but the run is described by
			// its own rise (tooFast), not by the first misread's jump.
			c.runResumed = true
		}
	}
	c.jump, c.jumpStep, c.jumpPaced = v, step, fromOK || agreed
	c.prev, c.prevOK, c.prevAt, c.prevBad = v, agreed, now, c.runBad
	if agreed && !c.runBad {
		c.trustV, c.trustAt = v, now
	}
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

// resumes reports whether v, starting a run at now, carries on the rise
// last held as too fast (held): it is no more than maxRise below the
// held value, and above it by no more than agrees allows plus what the
// misread can climb in the intervals since (its pace, and maxRise more),
// so a misread that follows the meter up is still the same one; and,
// within heldResume of when it was last held, it isn't about where the
// meter has got to (meterReaches). A reading well below the held value,
// or far above where the misread could be, or (within heldResume) where
// the meter is, is the real meter again, and is timed from the last
// value published (tooFast); so is anything at all after a stop longer
// than heldResume (heldStopped).
func (c *counterGate) resumes(v float64, now time.Time) bool {
	c.timeStop(now)
	if !c.hasHeld || c.heldStopped || c.maxRise <= 0 || c.base <= 0 {
		return false
	}
	gap := now.Sub(c.held.At)
	d := v - c.held.Value
	if d < -c.maxRise {
		return false
	}
	// However long nothing was read (a dark display, a camera outage, a
	// short restart in between), a misread that follows the meter up may
	// have climbed with it, so the band grows with the time.
	ivls := math.Max(float64(gap)/float64(c.base), 0)
	if d > monoBand*c.maxRise+(c.held.Pace+c.maxRise)*ivls {
		return false
	}
	// Past heldResume a reading in the band can be that misread or the
	// real meter that climbed to it unseen. The pace the hold kept can't
	// tell them apart over so long: a meter that slowed down for the night
	// lands short of where that pace puts it, just where a misread that
	// kept its lead over it is. So it is held until someone accepts it.
	if c.heldLong(now) {
		return true
	}
	return !c.meterReaches(v, now)
}

// timeStop times the stop a hold was put back after (RestoreCounterHeld),
// at the first poll after it (CounterPolled) or else the first reading:
// from the last time the watch was running with the hold (HeldRise.Seen,
// or At) to now. A stop longer than heldResume (or three intervals, at the
// interval now or the one the hold was saved at, HeldRise.Per) marks it
// heldStopped.
func (c *counterGate) timeStop(now time.Time) {
	if !c.hasHeld || !c.heldUntimed {
		return
	}
	seen := c.held.At
	if c.held.Seen.After(seen) {
		seen = c.held.Seen
	}
	c.heldStopped = now.Sub(seen) > max(heldResume, 3*c.base, 3*c.held.Per)
	c.heldUntimed = false
	if c.heldStopped {
		// After a long stop the next reading is timed as any rise after a
		// restart, from the last value published: the run put back with
		// the hold ends, and so does the meter as last seen.
		c.trustAt = time.Time{}
		if c.runResumed {
			c.run, c.runBad, c.runResumed = 0, false, false
		}
	}
}

// meterReaches reports whether v, read now, is about where the real
// meter is, climbing on from the last value published at the pace the
// hold kept (HeldRise.Pace), rather than where the misread is: it is
// within half the misread's lead over the meter when it was held (at
// least maxRise, at most monoBand times maxRise) of the meter, above or
// below. A meter that climbed to about the held value during a short
// outage or restart is then followed, while a misread that keeps its
// lead, or stays put while the meter is still well below it, is held
// again.
func (c *counterGate) meterReaches(v float64, now time.Time) bool {
	if c.lastAt.IsZero() {
		return false
	}
	ivl := func(t time.Time) float64 { return float64(t.Sub(c.lastAt)) / float64(c.base) }
	p := c.held.Pace
	// The value published lags the readings by half a median window, as
	// in tooFast; the held value, a median too, as much.
	lag := float64(c.need / 2)
	meter := c.last + p*(ivl(now)+lag)
	lead := c.held.Value - c.last - p*ivl(c.held.At)
	return math.Abs(v-meter) <= min(math.Max(lead/2, c.maxRise), monoBand*c.maxRise)
}

// leavesHold reports whether v, read now and agreeing with a run held as
// too fast, is the real meter rather than the misread (meterReaches): a
// meter that climbed into the misread's band while it was held, or
// during unreadable polls after it, starts a run of its own, timed as any
// rise. Only within heldResume of when the rise was last held, while the
// pace kept since can still tell the two apart.
func (c *counterGate) leavesHold(v float64, now time.Time) bool {
	if !c.runBad || !c.hasHeld || c.base <= 0 || c.lastAt.IsZero() {
		return false
	}
	if c.runLong || c.heldLong(now) {
		return false
	}
	return c.meterReaches(v, now)
}

// heldLong reports whether the rise held as too fast was last held more
// than heldResume (or three intervals) before now: nothing was read in
// between that the pace the hold kept can still be told by (leavesHold,
// resumes).
func (c *counterGate) heldLong(now time.Time) bool {
	return c.hasHeld && c.base > 0 && now.Sub(c.held.At) > max(heldResume, 3*c.base)
}

// heldPace is the pace a hold keeps (HeldRise.Pace): the meter's before
// the run (runPace), or the run's own when that is slower. A misread that
// follows the meter up keeps its pace; one that stays put while the meter
// stops or slows keeps the slower one, so a meter that stopped isn't taken
// to have climbed on to the misread (meterReaches).
func (c *counterGate) heldPace() float64 {
	p := c.runPace
	if c.base > 0 && c.prevAt.After(c.runFromAt) {
		ivls := float64(c.prevAt.Sub(c.runFromAt)) / float64(c.base)
		p = min(p, math.Max(c.jump-c.runFrom, 0)/ivls)
	}
	return p
}

// trustedPace is the meter's pace when a run starts (runPace): the mean
// of its latest trusted steps, where paceOf takes the largest.
func (c *counterGate) trustedPace() float64 {
	n := min(c.np, len(c.paces))
	if n == 0 {
		return 0
	}
	sum := 0.0
	for _, s := range c.paces[:n] {
		sum += s
	}
	return sum / float64(n)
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
	bad, _, _, _ := c.tooFast(v, now)
	bad = bad || c.resumes(v, now)
	if c.run > 0 && c.agrees(v) && !c.leavesHold(v, now) {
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
	e.counter.hasHeld, e.counter.runResumed = false, false
	e.counter.trustAt = time.Time{}
}

// RestoreCounterAt is RestoreCounter with the time the value was saved,
// so a rise read after the restart is timed from then.
func (e *Evaluator) RestoreCounterAt(last float64, at time.Time) {
	e.RestoreCounter(last)
	if e.counter != nil {
		e.counter.lastAt = at
	}
}

// RestoreCounterHeld puts back a rise the counter held as too fast before
// a restart (CounterHeld), after RestoreCounterAt: a run that starts with
// about that value is held again (resumes) until someone accepts it,
// unless the watch was stopped longer than heldResume (timeStop). It does
// nothing without a last value, or for a value not above it.
func (e *Evaluator) RestoreCounterHeld(h HeldRise) {
	c := e.counter
	if c == nil || !c.has || !(h.Value > c.last) {
		return
	}
	c.held, c.hasHeld = h, true
	c.heldStopped, c.heldUntimed = false, true
	// The run held as too fast carries on as if there had been no stop, so
	// the first reading after it is judged by agrees and leavesHold as it
	// would have been without one (timeStop ends it after a long stop).
	// Without it, that reading went through resumes, which over a long dark
	// spell took a misread for the meter. prev is the held value, not
	// trusted: a step from nothing is no pace.
	c.jump, c.run, c.runBad, c.runResumed, c.runLong = h.Value, 1, true, true, false
	c.runOne, c.runOver, c.runPace, c.runFirst = h.OneReading, h.Over, h.Pace, h.firstOf()
	c.runFrom, c.runFromAt, c.jumpStep, c.jumpPaced = h.Value, h.At, 0, false
	c.prev, c.prevAt, c.prevOK, c.prevBad = h.Value, h.At, false, true
	// The meter as last seen (trustV) is the last value published, when it
	// was saved: a second misread below the held one is timed from it, as
	// it would have been without the stop, not from the last value
	// published with the whole hold as time the meter could have climbed
	// in (timeStop forgets it after a long stop).
	if !c.lastAt.IsZero() {
		c.trustV, c.trustAt = c.last, c.lastAt
	}
}

// CounterPolled tells the counter the watch is polling now, whether the
// poll reads anything or not: the first poll after RestoreCounterHeld
// times the stop the hold was put back after, so unreadable polls after
// a short stop don't count as part of it (timeStop).
func (e *Evaluator) CounterPolled() {
	if e.counter != nil {
		e.counter.timeStop(e.Now())
	}
}

// CounterHeld is the rise the counter holds as too fast to be the meter,
// false when it holds none: nothing was, or a value was published or
// accepted since.
func (e *Evaluator) CounterHeld() (HeldRise, bool) {
	if e.counter == nil || !e.counter.hasHeld {
		return HeldRise{}, false
	}
	return e.counter.held, true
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
	c.hasHeld, c.runResumed = false, false
	c.trustAt = time.Time{}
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
	c.hasHeld, c.runResumed = false, false
	c.trustAt = time.Time{}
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
		c.hasHeld, c.runResumed = false, false
		return nil
	}
	h := &Hold{Value: v, Last: c.last, Count: c.run, Need: c.need, MaxRise: c.maxRise}
	if c.runBad {
		// The first value held in this run, once the median is the run's:
		// a run that carries a hold on can start while the median still
		// shows the misread held before it.
		if c.runFirst == 0 && (!c.runResumed || math.Abs(v-c.runFrom) <= monoBand*c.maxRise) {
			c.runFirst = v
		}
		h.TooFast, h.OneReading, h.Over, h.Resumed, h.First = true, c.runOne, c.runOver, c.runResumed, c.runFirst
		// Kept, so a run that starts again with about this value (after
		// one odd frame, or a restart) is held too (resumes). lastAt
		// stays the last publish: the misread may follow a meter that
		// really climbs, and the real reading, when it shows again, is
		// timed over all that time.
		c.held, c.hasHeld = HeldRise{Value: v, At: now, OneReading: c.runOne, Over: c.runOver, Pace: c.heldPace(), First: c.runFirst}, true
		c.heldStopped, c.heldUntimed = false, false
	}
	return h
}

// tooFast reports whether v, starting a run, rose faster than the meter
// can, and what the rise was timed over (over; one: a single reading).
//
// It is timed from the latest reading when that one was trusted (one), by
// more than stepBand times maxRise, plus maxRise (or the pace, when
// faster) for each further base interval. That includes a reading of a
// run held as too fast, for a run above it: a second misread above a held
// one is held as the first one was.
//
// When the latest reading wasn't trusted (it was below the last value, or
// didn't agree with the run before it), or v is below a reading of a run
// held as too fast, it is timed the same way from the latest trusted
// reading that wasn't part of such a run (trustV): the meter as last
// seen. A second, smaller misread under a held one is then held unless
// the meter could have climbed to it since, at maxRise (or its pace) per
// interval; however long the first misread was held, it gave the second
// one no head start. With no such reading since the start, a restart
// with no hold put back, or an accept, it is timed from the last value
// published, half a median window before it was published (the median
// lags the readings it is taken from), by more than stepBand times
// maxRise per base interval. When that is later than the meter as last
// seen (a value published after a dark spell, on the reading that ended
// it), it is timed from both, and is too fast if either says so.
//
// While a rise is held as too fast, a run that starts above where that
// misread could have got to (resumes) is also too fast if it is more than
// stepBand times maxRise per interval above the held value, timed from
// when it was last held, or last seen running before a restart
// (overHeld). So an odd frame, a restart, a Save or "Move the box with
// it" before a second misread above the held one changes nothing, where
// timing it from the last value published let it through.
//
// A run too fast while a rise is held (and not after a long stop) carries
// that hold on (carries): it keeps the hold's since. What it says it rose
// over (one, over) is how it was timed: from the meter as last seen or
// the last value published, its rise over that time; from a misread (a
// reading of a held run, or the held value), the time since the last
// value was published, never "in one reading" for a rise from the last
// value it never made in one.
func (c *counterGate) tooFast(v float64, now time.Time) (bad, one bool, over time.Duration, carries bool) {
	if c.base <= 0 || c.maxRise <= 0 {
		return false, false, 0, false
	}
	c.timeStop(now)
	bad, one, over, fromMisread := c.tooFastFrom(v, now)
	if !bad && c.overHeld(v, now) {
		bad, fromMisread = true, true
	}
	if bad && fromMisread && !c.lastAt.IsZero() {
		one, over = false, now.Sub(c.lastAt)
	}
	return bad, one, over, bad && c.hasHeld && !c.heldStopped
}

// tooFastFrom is tooFast timed from a reading: the latest one, the meter
// as last seen (trustV), or the last value published. fromMisread says it
// was timed from a reading of a run held as too fast.
func (c *counterGate) tooFastFrom(v float64, now time.Time) (bad, one bool, over time.Duration, fromMisread bool) {
	trusted := c.prevOK && !c.prevAt.IsZero() && !(c.prevBad && v < c.prev)
	if trusted {
		over = now.Sub(c.prevAt)
		return c.overTrusted(v, c.prev, over, false), true, over, c.prevBad
	}
	if c.lastAt.IsZero() && c.trustAt.IsZero() {
		return false, false, 0, false
	}
	if !c.trustAt.IsZero() {
		// From the meter as last seen: a single reading only if it was
		// the one before.
		over = now.Sub(c.trustAt)
		if c.overTrusted(v, c.trustV, over, true) {
			return true, !now.After(c.trustAt.Add(c.base)), over, false
		}
		if c.lastAt.IsZero() {
			return false, false, over, false
		}
		// A value published after the meter was last seen bounds the rise
		// too: the first reading after a dark spell is the meter, climbed
		// more than maxRise, so it starts a run while the median publishes
		// the value from before the spell. A misread on the next poll is
		// timed from that value as well, not only over the whole spell.
		if !c.lastAt.Add(-time.Duration(c.need/2) * c.base).After(c.trustAt) {
			return false, false, over, false
		}
	}
	bad, over = c.sinceLast(v, now)
	return bad, false, over, false
}

// sinceLast is tooFast timed from the last value published, half a median
// window before it was published (the median lags the readings it is
// taken from), by more than stepBand times maxRise per base interval:
// after a restart, where the pace is gone, the whole slack scales with
// the time.
func (c *counterGate) sinceLast(v float64, now time.Time) (bad bool, over time.Duration) {
	over = now.Sub(c.lastAt.Add(-time.Duration(c.need/2) * c.base))
	f := 1.0
	if over > c.base {
		f = float64(over) / float64(c.base)
	}
	return v-c.last > stepBand*c.maxRise*f, over
}

// overTrusted is tooFast timed from ref, a reading trusted over ago: the
// slack once, stepBand times max_rise whatever the pace, plus, for every
// further interval, as much as the meter can climb in one: max_rise, or
// the pace it has been keeping when that is faster (a limit set a little
// low). A few unreadable polls before a misread then add little, where
// scaling the whole slack let it through. seen: ref is the meter as last
// seen, not the latest reading.
func (c *counterGate) overTrusted(v, ref float64, over time.Duration, seen bool) bool {
	f := 1.0
	if over > c.base {
		f = float64(over) / float64(c.base)
	}
	per := math.Max(c.maxRise, c.paceOf())
	if seen && c.hasHeld {
		// While a rise is held the readings since the meter was last
		// seen are the misread's, and after a restart there are none:
		// the pace the meter kept before it is the hold's
		// (HeldRise.Pace).
		per = math.Max(per, c.held.Pace)
	}
	return v-ref > stepBand*c.maxRise+per*(f-1)
}

// overHeld reports whether v, starting a run at now while a rise is held
// as too fast, is above the band of a run that carries the hold on
// (resumes) and more than stepBand times maxRise per interval above the
// held value, timed from when it was last held or, after a restart, last
// seen running (HeldRise.Seen). Not after a stop longer than heldResume
// (heldStopped): the time it was off counts as time the meter could have
// climbed in, as it does for any rise.
func (c *counterGate) overHeld(v float64, now time.Time) bool {
	c.timeStop(now)
	if !c.hasHeld || c.heldStopped || c.base <= 0 || c.maxRise <= 0 {
		return false
	}
	d := v - c.held.Value
	ivls := math.Max(float64(now.Sub(c.held.At))/float64(c.base), 0)
	if d <= monoBand*c.maxRise+(c.held.Pace+c.maxRise)*ivls {
		return false
	}
	at := c.held.At
	if c.held.Seen.After(at) {
		at = c.held.Seen
	}
	f := 1.0
	if o := now.Sub(at); o > c.base {
		f = float64(o) / float64(c.base)
	}
	return d > stepBand*c.maxRise*f
}
