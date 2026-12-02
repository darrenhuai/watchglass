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
// first one was a big step. The steps of a run held as too fast are the
// misread's: they can slow the pace down, never speed it up.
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
// Too big: a value more than riseCap times MaxRise above the last one
// published is never published without an accept (tooBig), however long
// it has been, however many readings agree and whatever the run says.
// Everything else here goes by time, and the misreads that got through
// had time on their side: a dark night, a long stop, a hold of hours.
// This limit doesn't, so it is also the most that can ever reach Home
// Assistant wrongly in one step. check and holds both decide by it. A run
// that starts above it is held as one too fast is (runBad, with runBig
// when there was time for the rise), with the same Accept, and the hold
// is kept through a restart (HeldRise.Big). A meter that really climbed
// that far unseen (watchglass off for weeks) waits for one accept, and
// the limit then counts from the accepted value. The first value a
// counter ever publishes has nothing to be above.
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
// climbed that far since. A run further above the held value than the
// meter could have climbed since (heldBand) is too fast (overHeld), so a
// second, bigger misread is held whatever came between. A run a little
// above a misread's own reading, which may not be held yet (the median
// lags the readings), is timed from the meter as last seen too. The hold
// keeps the pace the meter kept (HeldRise.Pace, the slower of its pace
// before the misread and the misread's own), and a reading about where
// the meter has got to at that pace since the last value published
// (meterReaches) is the meter, not the misread: it neither carries the
// hold on nor agrees with a run held as too fast (leavesHold). So a
// meter that climbs on to about
// the held value during unreadable polls or a short restart is followed,
// while a misread that keeps its lead over the meter, or stays put while
// the meter stops, is held. That only holds for heldResume after the
// rise was last held: over a longer dark spell the meter's pace changes
// (it slows down for the night), and a misread that kept its lead lands
// where the old pace puts the meter. So however long nothing was read,
// with watchglass running or stopped, a run from maxRise below the held
// value up to what the misread could have climbed since carries the hold
// on, the real meter's too, until someone accepts it. Such a hold says
// only what is true of both (Before). A restart, a Save
// or "Move the box with it" puts the held run back too
// (RestoreCounterHeld), with the last value published as the meter as
// last seen, so the readings after it are judged as they would have been
// without it; so does one odd frame in between, whatever reading comes
// after it. Only a run below that band is judged differently after
// watchglass was stopped longer than heldResume: it is timed as any rise
// after a restart, from the last value published (timeStop).
// The hold ends when a value is published or accepted.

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
	// From is set when a too-fast rise was timed from a value well away
	// from Last (more than monoBand times MaxRise): one held back itself
	// (a reading of a run held as too fast, or the value held), or the
	// meter as last read while its own rise wasn't agreed on yet. The jump
	// was from there; from Last, the meter may well have had the time.
	From float64
	// Cut: Value didn't rise too fast itself. A jump that did showed
	// before enough readings agreed on Value, while the median was still
	// Value, so Value waits for an accept as the jump does (TooFast), and
	// so does a run that starts with about Value after it.
	Cut bool
	// Unknown is set when the rise was too fast only from when the last
	// value was published, and that value was read long before (the median
	// published it again on the first readings after a dark spell, and a
	// restart keeps that time): timed from when it was read, the rise isn't
	// too fast, so how fast it rose isn't known, and Over isn't told.
	// LastRead is then how long before Last was last published it was read
	// (zero: not long).
	Unknown  bool
	LastRead time.Duration
	// TooBig: Value is more than riseCap times MaxRise above Last, so only
	// an accept publishes it, however long it has been (BigRise). Without
	// TooFast there was time for the rise.
	TooBig bool
	// Resumed: the run carries on a rise held as too fast before an odd
	// frame, a restart or another misread (HeldRise), so the hold keeps its
	// since. When it is the same misread again, First, OneReading and Over
	// are that hold's; a different misread says how it rose itself.
	Resumed bool
	// First is the value this too-fast hold began with, the one OneReading
	// and Over describe; Value moves on from it when a misread follows the
	// meter up.
	First float64
	// Before is set when Value carries the misread on after it wasn't read
	// for more than heldResume (a dark spell, watchglass stopped): the
	// misread's value until then (zero: no such gap). Value may be the same
	// misread or the meter, which climbed to it unseen, so how the misread
	// first rose (OneReading, Over, From, Cut and First) isn't said of it.
	Before float64
}

// Waits reports whether h is a rise only an accept releases, not agreeing
// readings: one too fast to be the meter, or too big.
func (h Hold) Waits() bool { return h.TooFast || h.TooBig }

// HeldRise is a rise a counter holds until someone accepts it, as too
// fast to be the meter or for its size alone (Big): the value held back,
// when it was last held (At), and what its rise was timed over
// (OneReading, Over, From and Cut, as in Hold). Before is Hold's too. The
// runner keeps it across a restart (CounterHeld, RestoreCounterHeld).
type HeldRise struct {
	Value      float64
	At         time.Time
	OneReading bool
	Over       time.Duration
	From       float64
	Cut        bool
	// Big: there was time for the rise, and it is held for its size alone
	// (tooBig).
	Big bool
	// Pace is how much the meter rose per interval, as it was keeping
	// before the misread showed: resumes tells the real meter, climbing
	// on at that pace, from the misread by it.
	Pace float64
	// Seen is the last time the watch was running with the hold, read or
	// not, as the runner saved it (zero: At). timeStop times the stop from
	// it.
	Seen time.Time
	// First is the value first held in this hold, which OneReading and
	// Over describe: a misread that follows the meter up moves Value on
	// from it (zero: Value).
	First  float64
	Before float64
	// Unknown is Hold's.
	Unknown bool
	// Read is when Value was last read (zero: At). The median can hold a
	// value from before a gap after it, so At may be much later: only what
	// is said of a later value goes by Read (tooFast).
	Read time.Time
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

// beforeOf is Hold.Before for a value that carries h on after a gap: the
// one from its first gap, or else h.Value.
func (h HeldRise) beforeOf() float64 {
	if h.Before == 0 {
		return h.Value
	}
	return h.Before
}

// heldResume bounds two things. leavesHold and resumes tell the meter
// from the misread (meterReaches) only this long after the rise was last
// held as too fast; later, a reading in the hold's band is held. And
// after watchglass was stopped longer than this, a reading below the band
// is timed from the last value published, as after any restart
// (timeStop). A watch polled less often than every heldResume/3 gets
// three intervals.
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
	// until the run is first held). runBig marks a run (runBad) held for
	// its size alone (tooBig), not as too fast, and runRef, runCut,
	// runBefore and runUnknown are Hold.From, Hold.Cut, Hold.Before and
	// Hold.Unknown for the run. held is
	// the rise last held as too fast or too big (hasHeld), until a value is
	// published or accepted.
	runResumed bool
	runFirst   float64
	runBig     bool
	runRef     float64
	runCut     bool
	runBefore  float64
	runUnknown bool
	// recent are the latest need readings, the median's among them. gapAt is
	// the first reading after the hold's last gap (noteGap), and gapWas the
	// Before it had until then: a median read before gapAt is told as it was
	// (check).
	recent []seenAt
	gapAt  time.Time
	gapWas float64
	// runLong marks a run held as too fast that carries the hold across
	// more than heldResume with nothing read (heldLong): the pace it keeps
	// after that is the misread's own over a few readings, and can't tell
	// the meter from it over the whole spell (leavesHold).
	runLong bool
	held    HeldRise
	hasHeld bool
	// heldUntimed marks a hold put back (RestoreCounterHeld) after a stop
	// that isn't timed yet (timeStop).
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
	// trustPub marks trustV as the last value published, put back with a
	// hold (RestoreCounterHeld), and trustAt as when it was published, not
	// read. lastRead is when the last value published was read (zero:
	// lastAt): the median can publish a value read long before, as on the
	// first readings after a dark spell. Only what a hold says goes by it
	// (Hold.Unknown, Hold.LastRead).
	trustPub bool
	lastRead time.Time
}

// monoBand is how far above a jump, in MaxRise, a reading still agrees
// with it. stepBand is how fast, in MaxRise per interval, a run may start
// and still be the meter: 3 holds a real jump read with no time gap in a
// live replay of round 8's verifier, and 10 lets persistent glare through.
const (
	monoBand = 3
	stepBand = 4
)

// riseCap is how far above the last value published, in MaxRise, a value
// may be and still be published without an accept, however long it has
// been: 500 kWh, about a month of a home's use, with MaxRise 5. No timing
// moves it (tooBig).
const riseCap = 100

// MaxUnaccepted is the most a counter with a rise limit of maxRise goes
// up in one step without an accept: riseCap times maxRise.
func MaxUnaccepted(maxRise float64) float64 { return micro(riseCap * maxRise) }

// BigRise reports whether rise is more than MaxUnaccepted.
func BigRise(rise, maxRise float64) bool {
	return maxRise > 0 && micro(rise) > MaxUnaccepted(maxRise)
}

// micro rounds f to a millionth, so a difference of decimals counts as
// the display shows it (500, not 500.00000000000045).
func micro(f float64) float64 { return math.Round(f*1e6) / 1e6 }

// tooBig reports whether v is too far above the last value published to
// be published without an accept (BigRise).
func (c *counterGate) tooBig(v float64) bool {
	return c.has && BigRise(v-c.last, c.maxRise)
}

// observe counts v, one number as read (before the median), toward a
// jump: run grows while readings over the limit agree with each other
// (agrees) and starts again at anything else.
func (c *counterGate) observe(v float64, now time.Time) {
	c.timeStop(now)
	c.noteGap(v, now)
	step, fromOK := v-c.prev, c.prevOK
	if !c.has || c.maxRise <= 0 || v-c.last <= c.maxRise {
		c.run = 0
		ok := !c.has || v >= c.last
		if ok && fromOK && c.has {
			c.addPace(step)
		}
		c.prev, c.prevOK, c.prevAt, c.prevBad = v, ok, now, false
		if ok {
			c.trustV, c.trustAt, c.trustPub = v, now, false
		}
		return
	}
	long := c.heldLong(now)
	agreed := c.joins(v, now)
	if agreed {
		c.run++
		if c.runBad {
			// A step of a run held as too fast (or too big) is the
			// misread's: it never makes the meter's pace faster. A slower
			// one counts. A pace kept through a long hold may be one step
			// across a gap, and the hold widens what it allows.
			step = min(step, c.paceOf())
		}
		c.addPace(step)
		c.runLong = c.runLong || long && c.runBad
	} else {
		c.run = 1
		t := c.tooFast(v, now)
		c.runBad, c.runOne, c.runOver, c.runRef, c.runUnknown = t.bad, t.one, t.over, t.from, t.unknown
		c.runPace, c.runFrom, c.runFromAt = c.trustedPace(), v, now
		c.runResumed = c.resumes(v, now)
		c.runFirst, c.runLong, c.runBig, c.runCut, c.runBefore = 0, false, false, false, 0
		if c.runResumed {
			c.runBad, c.runOne, c.runOver, c.runRef = true, c.held.OneReading, c.held.Over, c.held.From
			c.runPace, c.runFirst, c.runLong, c.runBig, c.runCut = c.held.Pace, c.held.firstOf(), long, c.held.Big, c.held.Cut
			c.runBefore, c.runUnknown = c.held.Before, c.held.Unknown
		} else if t.bad || c.tooBig(v) {
			// Another misread while a rise is held: the hold carries on and
			// keeps its since, but the run is described by its own rise
			// (tooFast), not by the first misread's jump.
			c.runBad, c.runBig, c.runResumed, c.runBefore = true, !t.bad, c.hasHeld, t.before
		}
	}
	c.jump, c.jumpStep, c.jumpPaced = v, step, fromOK || agreed
	c.prev, c.prevOK, c.prevAt, c.prevBad = v, agreed, now, c.runBad
	if agreed && !c.runBad {
		c.trustV, c.trustAt, c.trustPub = v, now, false
	}
}

// seenAt is a number as read, and when.
type seenAt struct {
	v  float64
	at time.Time
}

// readAt is when v, the median, was last read.
func (c *counterGate) readAt(v float64, now time.Time) time.Time {
	for i := len(c.recent) - 1; i >= 0; i-- {
		if c.recent[i].v == v {
			return c.recent[i].at
		}
	}
	return now
}

// noteGap keeps v in recent, and sets Hold.Before at v when it is the
// first reading after a misread wasn't read for more than heldResume: on
// the hold, whatever v is (an odd frame leaves the hold as it is but makes
// it look recent), and on the run. A run that isn't held yet (a ghost read
// twice, when the median was still the meter's) has its own latest reading
// to go by.
func (c *counterGate) noteGap(v float64, now time.Time) {
	c.recent = append(c.recent, seenAt{v, now})
	if len(c.recent) > c.need {
		c.recent = append(c.recent[:0], c.recent[len(c.recent)-c.need:]...)
	}
	if c.base <= 0 {
		return
	}
	// current: the latest reading was the run's, at prevAt. A hold put back
	// is only held again once the median has filled.
	current := c.run > 0 && c.runBad && now.Sub(c.prevAt) <= c.longGap()
	isHeld := c.runBad && c.runFirst != 0
	if c.heldLong(now) && !(isHeld && current) {
		c.gapAt, c.gapWas = now, c.held.Before
		if c.runBad && c.runBefore != 0 {
			c.gapWas = c.runBefore // not held yet, but past a gap already
		}
		c.held.Before = c.held.beforeOf()
		if isHeld {
			c.runBefore = c.held.Before
		}
	}
	if c.run > 0 && c.runBad && !isHeld && !current && c.runBefore == 0 {
		c.runBefore = c.jump
	}
}

// joins reports whether v, read now, carries on the run being counted. A
// run held for its size alone ends at a value that isn't too big: that
// one is judged by itself.
func (c *counterGate) joins(v float64, now time.Time) bool {
	return c.run > 0 && c.agrees(v) && !c.leavesHold(v, now) && (!c.runBig || c.tooBig(v))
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
// held value, and above it by no more than a misread that follows the
// meter up can have climbed since (heldBand), so it is still the same
// one; and,
// within heldResume of when it was last held, it isn't about where the
// meter has got to (meterReaches). A reading well below the held value,
// or far above where the misread could be, or (within heldResume) where
// the meter is, may be the real meter again, and is timed on its own
// (tooFast). Whether watchglass ran or was stopped in between makes no
// difference. A hold for its size alone (Big) only carries on at a value
// that is too big itself.
func (c *counterGate) resumes(v float64, now time.Time) bool {
	if !c.hasHeld || c.maxRise <= 0 || c.base <= 0 || c.held.Big && !c.tooBig(v) {
		return false
	}
	if d := v - c.held.Value; d < -c.maxRise || d > c.heldBand(c.held, now) {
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
// or At) to now. After a stop longer than heldResume (or three intervals,
// at the interval now or the one the hold was saved at, HeldRise.Per) the
// meter as last seen is forgotten, so a reading below the hold's band is
// timed as any rise after a restart: from the last value published, at
// stepBand times maxRise per interval. The hold itself, and the run put
// back with it, carry on as they do over a dark spell.
func (c *counterGate) timeStop(now time.Time) {
	if !c.hasHeld || !c.heldUntimed {
		return
	}
	c.heldUntimed = false
	seen := c.held.At
	if c.held.Seen.After(seen) {
		seen = c.held.Seen
	}
	if now.Sub(seen) > max(heldResume, 3*c.base, 3*c.held.Per) {
		c.trustAt, c.trustPub = time.Time{}, false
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
// pace kept since can still tell the two apart. Nothing leaves a run held
// for its size alone (runBig): meter or misread, it waits for an accept.
func (c *counterGate) leavesHold(v float64, now time.Time) bool {
	if !c.runBad || c.runBig || !c.hasHeld || c.base <= 0 || c.lastAt.IsZero() {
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
	return c.hasHeld && c.base > 0 && now.Sub(c.held.At) > c.longGap()
}

// longGap is heldResume, or three intervals when that is longer.
func (c *counterGate) longGap() time.Duration { return max(heldResume, 3*c.base) }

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
// in a run that started too fast to be the meter, or too big for anything
// but an accept (tooBig). A numeric watch with a counter skips such a reading for its condition, so an alert never fires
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
	if c.tooBig(v) {
		return true
	}
	if c.joins(v, now) {
		return c.run+1 < c.need || c.runBad
	}
	return c.need > 1 || c.tooFast(v, now).bad || c.resumes(v, now)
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
	e.counter.trustAt, e.counter.trustPub, e.counter.lastRead = time.Time{}, false, time.Time{}
}

// RestoreCounterAt is RestoreCounter with the time the value was saved,
// so a rise read after the restart is timed from then.
func (e *Evaluator) RestoreCounterAt(last float64, at time.Time) {
	e.RestoreCounter(last)
	if e.counter != nil {
		e.counter.lastAt = at
	}
}

// RestoreCounterRead puts back when the last value was read
// (CounterLastRead), after RestoreCounterAt. Only what a hold says goes by
// it. Zero, or a time not before the value was published, changes nothing.
func (e *Evaluator) RestoreCounterRead(t time.Time) {
	if c := e.counter; c != nil && c.has && !t.IsZero() && t.Before(c.lastAt) {
		c.lastRead = t
	}
}

// RestoreCounterHeld puts back a rise the counter held as too fast or too
// big before a restart (CounterHeld), after RestoreCounterAt: a run that
// starts with about that value is held again (resumes) until someone
// accepts it, however long the watch was stopped. It does nothing without
// a last value, for a value not above it, or for a rise held for its size
// alone (Big) that a Save with a larger max_rise makes small enough.
func (e *Evaluator) RestoreCounterHeld(h HeldRise) {
	c := e.counter
	if c == nil || !c.has || !(h.Value > c.last) || h.Big && !c.tooBig(h.Value) {
		return
	}
	c.held, c.hasHeld, c.heldUntimed = h, true, true
	// The held run carries on as if there had been no stop, so the first
	// reading after it is judged by agrees and leavesHold as it would have
	// been without one. Without it, that reading went through resumes,
	// which over a long dark spell took a misread for the meter. prev is
	// the held value, not trusted: a step from nothing is no pace.
	c.jump, c.run, c.runBad, c.runResumed, c.runLong = h.Value, 1, true, true, false
	c.runOne, c.runOver, c.runPace, c.runFirst = h.OneReading, h.Over, h.Pace, h.firstOf()
	c.runBig, c.runRef, c.runCut, c.runBefore, c.runUnknown = h.Big, h.From, h.Cut, h.Before, h.Unknown
	c.runFrom, c.runFromAt, c.jumpStep, c.jumpPaced = h.Value, h.At, 0, false
	c.prev, c.prevAt, c.prevOK, c.prevBad = h.Value, h.At, false, true
	// The meter as last seen (trustV) is the last value published, when it
	// was saved: a second misread below the held one is timed from it, as
	// it would have been without the stop, not from the last value
	// published with the whole hold as time the meter could have climbed
	// in (timeStop forgets it after a long stop).
	if !c.lastAt.IsZero() {
		c.trustV, c.trustAt, c.trustPub = c.last, c.lastAt, true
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

// CounterHeld is the rise the counter holds until someone accepts it, as
// too fast to be the meter or too big, false when it holds none: nothing
// was held, or a value was published or accepted since.
func (e *Evaluator) CounterHeld() (HeldRise, bool) {
	if e.counter == nil || !e.counter.hasHeld {
		return HeldRise{}, false
	}
	return e.counter.held, true
}

// CounterLastRead is when the last value the counter published was read,
// which the runner keeps with it (RestoreCounterRead): the median can
// publish a value read long before, as on the first readings after a dark
// spell. Zero before there is one.
func (e *Evaluator) CounterLastRead() time.Time {
	c := e.counter
	if c == nil || !c.has || c.lastRead.IsZero() {
		if c != nil && c.has {
			return c.lastAt
		}
		return time.Time{}
	}
	return c.lastRead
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
	c.last, c.run, c.lastAt, c.lastRead = v, 0, e.Now(), time.Time{}
	c.hasHeld, c.runResumed = false, false
	c.trustAt, c.trustPub = time.Time{}, false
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
	// The accept is taken at the next poll, an interval after the latest
	// reading. When that one agreed with its run, at v or above (the meter,
	// as the accept says), a rise after it is timed from it, as after any
	// value published: timed from now, a meter climbing 3 times the limit
	// on every reading was held again after each accept.
	// Otherwise (another misread showed last, or nothing was read since a
	// restart) it is timed from now: the interval would only give the next
	// misread more.
	at := e.Now()
	if c.prevOK && c.prev >= v {
		at = at.Add(-c.base)
		if c.prevAt.After(at) {
			at = c.prevAt
		}
	}
	c.last, c.lastAt, c.lastRead, c.run, c.runBad, c.runBig = v, at, time.Time{}, 0, false, false
	if c.prev >= v {
		// The meter is at v, so a meter that climbs more than the limit on
		// every reading can keep its pace from the latest one, which the
		// hold didn't trust. A rise after it is still timed from v too
		// (prevBad, tooFastFrom).
		c.prevOK, c.prevBad = true, true
	}
	c.hasHeld, c.runResumed = false, false
	c.trustAt, c.trustPub = time.Time{}, false
	return true
}

// check passes v, the filtered value, (nil) when it may be published, and
// moves the last value to it; otherwise it says why it is held.
func (c *counterGate) check(v float64, now time.Time) *Hold {
	if !c.has {
		c.last, c.has, c.run, c.lastAt, c.lastRead = v, true, 0, now, c.readAt(v, now)
		return nil
	}
	// run is observe's: the median lags the readings, so a value passed
	// here while the readings already show a jump leaves the count alone.
	if v < c.last {
		return &Hold{Value: v, Last: c.last, Lower: true}
	}
	big := c.tooBig(v)
	if c.maxRise <= 0 || v-c.last <= c.maxRise || (c.run >= c.need && !c.runBad && !big) {
		c.last, c.lastAt, c.lastRead = v, now, c.readAt(v, now)
		c.hasHeld, c.runResumed = false, false
		return nil
	}
	h := &Hold{Value: v, Last: c.last, Count: c.run, Need: c.need, MaxRise: c.maxRise, TooBig: big}
	if big && !c.runBad && c.run > 0 && c.tooBig(c.jump) {
		// A run that began small enough to be published climbed past it.
		c.runBad, c.runBig, c.runResumed = true, true, c.hasHeld
	}
	// lags: the median is still a value from before the latest run (over
	// already when run is 0), and how that run rose says nothing about it.
	// One that is held already is told as it was (c.held); another one was
	// cut off by the run (Cut).
	lags := c.run <= c.need/2 && math.Abs(v-c.runFrom) > monoBand*c.maxRise
	was := c.hasHeld && math.Abs(v-c.held.Value) <= monoBand*c.maxRise
	switch {
	case c.runBad && (big || !c.runBig):
		// The first value held in this run, once the median is the run's.
		if c.runFirst == 0 && !lags {
			c.runFirst = v
		}
		// Kept, so a run that starts again with about this value (after
		// one odd frame, or a restart) is held too (resumes). lastAt
		// stays the last publish: the misread may follow a meter that
		// really climbs, and the real reading, when it shows again, is
		// timed over all that time.
		r := HeldRise{Value: v, At: now, OneReading: c.runOne, Over: c.runOver, From: c.runRef, Cut: c.runCut, Big: c.runBig, Pace: c.heldPace(), First: c.runFirst, Before: c.runBefore, Unknown: c.runUnknown, Read: c.readAt(v, now)}
		switch {
		case lags && was:
			r.OneReading, r.Over, r.From, r.Cut, r.Big, r.First, r.Before = c.held.OneReading, c.held.Over, c.held.From, c.held.Cut, c.held.Big, c.held.First, c.held.Before
			r.Unknown = c.held.Unknown
		case lags:
			r.OneReading, r.Over, r.From, r.Cut, r.Before, r.Unknown = false, 0, 0, true, 0, false
			if !c.lastAt.IsZero() {
				r.Over = now.Sub(c.lastAt)
			}
		}
		c.held, c.hasHeld, c.heldUntimed = r, true, false
		h.describe(r, c.runResumed)
	case lags && was:
		// Readings that agree on the new value don't release this one.
		h.describe(c.held, true)
	case big:
		h.Resumed = c.hasHeld
	}
	if h.Before != 0 && c.readAt(v, now).Before(c.gapAt) {
		// The median is still a value from before the gap: it is told as it
		// was held then.
		h.Before = c.gapWas
	}
	if h.Unknown {
		h.LastRead = c.lastReadGap()
	}
	return h
}

// lastReadGap is how long before the last value was last published it
// was read (Hold.LastRead), when that is more than an interval.
func (c *counterGate) lastReadGap() time.Duration {
	if c.lastRead.IsZero() || !c.lastRead.Before(c.lastAt.Add(-c.base)) {
		return 0
	}
	return c.lastAt.Sub(c.lastRead)
}

// describe says in h why r, the rise held, waits for an accept, and what
// it was timed over.
func (h *Hold) describe(r HeldRise, resumed bool) {
	h.TooFast, h.OneReading, h.Over, h.From, h.Cut = !r.Big, r.OneReading, r.Over, r.From, r.Cut
	h.First, h.Before, h.Resumed, h.Unknown = r.First, r.Before, resumed, r.Unknown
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
// misread could have got to (resumes) is also too fast (overHeld). So an
// odd frame, a restart, a stop of any length, a Save or "Move the box
// with it" before a second misread above the held one changes nothing,
// where timing it from the last value published, or giving it the time
// watchglass was stopped, let it through.
//
// What it says the run rose over (one, over) is how it was timed. When it
// was timed from a value well away from the last one published (more
// than monoBand times maxRise: a misread, or the meter before its own
// rise was agreed on), it says which (from) and gives the time since the
// last value was published: never "in one reading" for a rise from the
// last value that it never made in one. When it was too fast only from
// when the last value was published, and that value was read long before
// (retime), it says the time since it was read, or that how fast it rose
// isn't known.
func (c *counterGate) tooFast(v float64, now time.Time) timed {
	if c.base <= 0 || c.maxRise <= 0 {
		return timed{}
	}
	c.timeStop(now)
	t := c.tooFastFrom(v, now)
	if t.bad && !t.pub.IsZero() {
		c.retime(&t, v, now)
	}
	if !t.bad && c.overHeld(v, now) {
		t.bad, t.from = true, c.held.Value
		if h := c.held; !h.Read.IsZero() && h.At.Sub(h.Read) > c.longGap()+time.Duration(c.need)*c.base {
			// The value held was read before a gap, longer ago than a
			// median lags: it was still the median after the gap, and made
			// the hold look recent, also after a restart then. Over the gap
			// v may be within the band, the meter or the same misread, so
			// it didn't jump.
			h.At = h.Read
			if v-h.Value <= c.heldBand(h, now) {
				t.before = h.beforeOf()
			}
		}
	}
	if !t.bad || math.Abs(t.from-c.last) <= monoBand*c.maxRise {
		t.from = 0
	}
	if t.from != 0 && !c.lastAt.IsZero() {
		t.one, t.over = false, now.Sub(c.lastAt)
	}
	return t
}

// retime is for t, a rise too fast from when the last value was published
// (t.pub). When that value was read more than an interval before (the
// median published it on the first readings after a dark spell, or a
// restart put back the time of such a publish), the rise is timed from
// when it was read too, at stepBand times maxRise per interval: still too
// fast, it says so over that time; otherwise how fast it rose isn't known
// (unknown). Only what the hold says changes, not whether it is held.
func (c *counterGate) retime(t *timed, v float64, now time.Time) {
	if c.lastRead.IsZero() || !c.lastRead.Before(t.pub.Add(-c.base)) {
		return
	}
	over := now.Sub(c.lastRead)
	if v-c.last > stepBand*c.maxRise*math.Max(float64(over)/float64(c.base), 1) {
		t.one, t.over = false, over
		return
	}
	t.unknown = true
}

// timed is what tooFast says of a rise: whether it is too fast to be the
// meter (bad), what it was timed over (one: a single reading), and the
// value it was timed from (tooFast keeps it as Hold.From), Hold.Before
// when it was above the band only for a hold that a value from before its
// gap made look recent (before), and Hold.Unknown (unknown).
type timed struct {
	bad     bool
	one     bool
	over    time.Duration
	from    float64
	before  float64
	unknown bool
	// pub is set when the rise was timed from when the last value was
	// published, not from a reading: the time it was taken to be read
	// (retime checks it against counterGate.lastRead).
	pub time.Time
}

// tooFastFrom is tooFast timed from a reading: the latest one, the meter
// as last seen (trustV), or the last value published.
func (c *counterGate) tooFastFrom(v float64, now time.Time) timed {
	if c.prevOK && !c.prevAt.IsZero() && !(c.prevBad && v < c.prev) {
		t := timed{one: true, over: now.Sub(c.prevAt), from: c.prev}
		t.bad = c.overTrusted(v, c.prev, t.over, false)
		if t.bad || !c.prevBad {
			return t
		}
		// The latest reading is a misread's own (readings of a run held as
		// too fast that agree with each other). A run a little above it is
		// timed from the meter as last seen too, and is too fast if either
		// says so: that misread may not be what is held yet, if anything
		// is (the median lags the readings), so overHeld doesn't see it.
	}
	if c.lastAt.IsZero() && c.trustAt.IsZero() {
		return timed{}
	}
	if !c.trustAt.IsZero() {
		// From the meter as last seen: a single reading only if it was
		// the one before.
		over := now.Sub(c.trustAt)
		if c.overTrusted(v, c.trustV, over, true) {
			t := timed{bad: true, one: !now.After(c.trustAt.Add(c.base)), over: over, from: c.trustV}
			if c.trustPub {
				t.pub = c.trustAt
			}
			return t
		}
		// A value published after the meter was last seen bounds the rise
		// too: the first reading after a dark spell is the meter, climbed
		// more than maxRise, so it starts a run while the median publishes
		// the value from before the spell. A misread on the next poll is
		// timed from that value as well, not only over the whole spell.
		if c.lastAt.IsZero() || !c.lastAt.Add(-time.Duration(c.need/2)*c.base).After(c.trustAt) {
			return timed{over: over}
		}
	}
	bad, over := c.sinceLast(v, now)
	return timed{bad: bad, over: over, from: c.last, pub: c.lastAt.Add(-time.Duration(c.need/2) * c.base)}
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

// overHeld reports whether v, starting a run at now while a rise is held,
// is above the band of a run that carries the hold on (resumes): further
// above the held value than the meter, or a misread that follows it, can
// have climbed since. That is too fast whether watchglass ran or was
// stopped in between, as it is when nothing came between.
func (c *counterGate) overHeld(v float64, now time.Time) bool {
	return c.hasHeld && c.base > 0 && c.maxRise > 0 && v-c.held.Value > c.heldBand(c.held, now)
}

// heldBand is how far above h's value a run that starts at now still
// carries the hold h on: what agrees allows, plus what a misread that
// follows the meter up can climb in the intervals since the value was
// last held (its pace, and maxRise more). However long nothing was read
// (a dark display, a camera outage, watchglass stopped), it may have
// climbed with the meter, so the band grows with the time.
func (c *counterGate) heldBand(h HeldRise, now time.Time) float64 {
	ivls := math.Max(float64(now.Sub(h.At))/float64(c.base), 0)
	return monoBand*c.maxRise + (h.Pace+c.maxRise)*ivls
}
