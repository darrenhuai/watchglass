package runner

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// A watch with a value (numeric, value) publishes a number; a counter's
// number only goes up (trigger/counter.go). This file keeps what the web
// UI shows about that number (ValueStatus), a counter's last value in the
// history database across restarts, and the accept actions for a lower
// value on a replaced meter and for a rise the counter held back.

// ValueStatus is the number a watch last published and, for a counter,
// what it is holding back, for the watch page and the dashboard.
type ValueStatus struct {
	// Value is the last number published, at At (HasValue).
	Value    float64
	HasValue bool
	At       time.Time
	// Counter: the watch's number is a counter. Last is the value a lower
	// or jumped reading is judged against (HasLast): the last one
	// published, restored or accepted.
	Counter bool
	Last    float64
	HasLast bool
	// Restored: Last is the value kept from before the restart, and
	// nothing has been published or accepted since.
	Restored bool
	// Held is the reading held back now, nil when none is, and HeldSince
	// when this run of holds began.
	Held      *trigger.Hold
	HeldSince time.Time
	// Accepting is a value accepted on the watch page (lower, or a held
	// rise) that the next reading takes (HasAccepting).
	Accepting    float64
	HasAccepting bool
}

// meter is a Runner's value bookkeeping. status and pending are shared
// with the web UI's goroutines (Value, AcceptLower) under mu; savedLast is
// the poll goroutine's own.
type meter struct {
	mu      sync.Mutex
	status  ValueStatus
	pending *float64
	// pendingRise: pending is a rise (AcceptRise), not a lower value. A
	// rise the counter reaches by itself is done with at once (noteValue),
	// so it can never be taken as a lower value later.
	pendingRise bool
	// restored: pending was saved before a restart, and was checked
	// against the hold it was accepted for then.
	restored bool
	// unclear is an accept the runner is done with that the store still
	// holds, because clearing it failed. Last isn't saved past it until it
	// is cleared: after a restart, an accept below the saved last value is
	// taken as a lower one.
	unclear *float64
	// savedLast is the counter's last value as the store has it, and
	// savedAt the time saved with it (the poll goroutine's own).
	savedLast    float64
	hasSavedLast bool
	savedAt      time.Time
	// savedHeld is the rise held for an accept (too fast or too big) as
	// the store has it (hasSavedHeld), and waitSince when that hold began,
	// kept with it so a restart, a Save or "Move the box with it" doesn't
	// start the hold's since again (the poll goroutine's own).
	savedHeld    trigger.HeldRise
	hasSavedHeld bool
	waitSince    time.Time
	// savedSince and savedSeen are the since and the Seen the store has
	// with savedHeld (noteRunning).
	savedSince, savedSeen time.Time
	// heldRestored: status.Held is the saved hold, shown from the start
	// (restoreCounter), until a reading holds or publishes a value.
	heldRestored bool
	// savedLower: the store holds a value held as lower (a replaced
	// meter), savedLowerValue, so a restart shows that hold from the start.
	savedLower      bool
	savedLowerValue float64
}

// counterRefresh is how stale the saved time of a counter's last value
// may get while the meter stands still and the same value is published
// again. A rise read after a restart is timed from it (RestoreCounterAt),
// so a meter idle for hours must not get hours of allowance for a misread
// right after a restart. A rise held for an accept is saved as often
// (savedHeld), so a restart finds the hold where it was. The readings
// table takes a row per poll anyway, so one more small write a minute
// costs nothing.
const counterRefresh = time.Minute

// ErrNotLower is AcceptLower's answer to a value that isn't below the
// counter's last value.
var ErrNotLower = errors.New("that value isn't lower than the last one")

// ErrNotHeld is AcceptLower's answer when the counter isn't holding a
// lower value back now: the page was shown before the display came back
// up, and taking the value would let a later misread lower one through.
var ErrNotHeld = errors.New("the counter isn't holding a lower value back")

// ErrNotCounter is AcceptLower's and AcceptRise's answer on a watch that
// isn't a counter.
var ErrNotCounter = errors.New("this watch isn't a counter")

// ErrNotHigher is AcceptRise's answer to a value that isn't above the
// counter's last value.
var ErrNotHigher = errors.New("that value isn't higher than the last one")

// ErrRiseNotHeld is AcceptRise's answer when the counter isn't holding
// that rise back now: the hold ended (the value was published, or the
// display came back down) or moved on to another value since the page
// was shown, and taking it would let a misread through.
var ErrRiseNotHeld = errors.New("the counter isn't holding that value back")

// restoreCounter turns the counter gate on for a counter watch and puts
// back its last value and any accepted value still waiting. A watch that
// is no longer a counter forgets what it kept as one.
func (r *Runner) restoreCounter() {
	w := r.watch
	if !w.IsCounter() {
		if r.store != nil {
			if _, ok, err := r.store.LoadCounter(w.Name); err == nil && ok {
				if err := r.store.DropCounter(w.Name); err != nil {
					r.logf("watch %s: forget its counter state: %v", w.Name, err)
				}
			}
		}
		return
	}
	r.eval.SetCounter(w.MaxRise, w.RiseConfirm())
	r.eval.SetCounterBase(r.baseIvl)
	r.meter.status.Counter = true
	if r.store == nil {
		return
	}
	c, ok, err := r.store.LoadCounter(w.Name)
	if err != nil {
		r.logf("watch %s: couldn't read its counter's last value, so the first value read is taken as it: %v", w.Name, err)
		return
	}
	if !ok {
		return
	}
	r.eval.RestoreCounterAt(c.Last, c.Updated)
	// When the last value was read, for what a hold says: the median may
	// have published it again after a dark spell, just before the stop.
	r.eval.RestoreCounterRead(c.Read)
	r.meter.savedLast, r.meter.hasSavedLast, r.meter.savedAt = c.Last, true, c.Updated
	if c.HasHeld && c.Held.Lower {
		// A value held as lower before the restart (a replaced meter):
		// shown from the start, as a rise held as too fast is, so the
		// watch page offers Accept and Home Assistant's Problem stays on
		// with its since while the median fills again.
		r.meter.savedLower, r.meter.savedLowerValue = true, c.Held.Value
		if c.Held.Value < c.Last {
			r.meter.status.Held = &trigger.Hold{Value: c.Held.Value, Last: c.Last, Lower: true}
			r.meter.status.HeldSince, r.meter.heldRestored = c.Held.Since, true
		}
	} else if c.HasHeld {
		// A rise held as too fast or too big before the restart, however
		// long that was: a run that starts with about that value is held
		// again, and keeps its since. The pace is per interval: a Save that
		// changed the interval scales it.
		h := trigger.HeldRise{Value: c.Held.Value, At: c.Held.At, OneReading: c.Held.OneReading, Over: c.Held.Over, From: c.Held.From, Cut: c.Held.Cut, Big: c.Held.Big,
			Pace: c.Held.Pace, Seen: c.Held.Seen, First: c.Held.First, Before: c.Held.Before, Unknown: c.Held.Unknown, Read: c.Held.Read, Per: c.Held.Per}
		if c.Held.Per > 0 && c.Held.Per != r.baseIvl {
			h.Pace *= float64(r.baseIvl) / float64(c.Held.Per)
		}
		r.eval.RestoreCounterHeld(h)
		if _, ok := r.eval.CounterHeld(); ok {
			r.meter.savedHeld, r.meter.hasSavedHeld, r.meter.waitSince = h, true, c.Held.Since
			r.meter.savedSince, r.meter.savedSeen = c.Held.Since, h.Seen
			// Shown from the start, so the watch page offers Accept and
			// Home Assistant's Problem stays on while the median fills
			// again; the first reading held or published takes over.
			r.meter.status.Held = &trigger.Hold{Value: h.Value, Last: c.Last, MaxRise: w.MaxRise, Need: w.RiseConfirm(),
				TooFast: !h.Big, OneReading: h.OneReading, Over: h.Over, From: h.From, Cut: h.Cut, TooBig: trigger.BigRise(h.Value-c.Last, w.MaxRise),
				Resumed: true, First: c.Held.First, Before: c.Held.Before, Unknown: h.Unknown}
			if h.Unknown && !c.Read.IsZero() && c.Read.Before(c.Updated.Add(-r.baseIvl)) {
				r.meter.status.Held.LastRead = c.Updated.Sub(c.Read)
			}
			r.meter.status.HeldSince, r.meter.heldRestored = c.Held.Since, true
		}
	}
	r.meter.status.Last, r.meter.status.HasLast = c.Last, true
	r.meter.status.Restored = true
	if c.HasAccept {
		// The store doesn't say which kind of accept it is: one above the
		// last value is a rise. A rise the counter got to by itself was
		// cleared from the store with the save that moved last past it
		// (noteValue, clearAccept), so one below is a lower value.
		v := c.Accept
		r.meter.pending, r.meter.restored, r.meter.pendingRise = &v, true, v > c.Last
		r.meter.status.Accepting, r.meter.status.HasAccepting = v, true
	}
}

// AcceptLower accepts v, a value lower than the counter's last one, as
// its new last value (the meter was replaced or reset): the next reading
// at v or above is published. It is saved first, so a restart before
// that reading still takes it. Once the counter has a last value, it
// takes v only while it is holding a lower value back (ErrNotHeld): a
// page shown before the display came back up must not move the counter
// down. Safe to call from any goroutine.
func (r *Runner) AcceptLower(v float64) error {
	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	st := r.meter.status
	if !st.Counter {
		return ErrNotCounter
	}
	if st.HasLast && !(v < st.Last) {
		return ErrNotLower
	}
	if st.HasLast && (st.Held == nil || !st.Held.Lower) {
		return ErrNotHeld
	}
	return r.saveAccept(v, false)
}

// AcceptRise accepts v, a value the counter holds back as a rise (more
// than max_rise: too fast to be the meter, too big for anything but an
// accept, or not yet agreed on), as its new last value: the meter really
// shows it, after a camera froze, a jump read with no time gap, or weeks
// with watchglass off. The next reading at v or above is
// published. It is saved first, as AcceptLower's is. It takes v only
// while the counter is holding a rise back, and v is within max_rise of
// the value held (ErrRiseNotHeld): a page shown before the hold ended, or
// before it moved to another value, must not let a misread through. Safe
// to call from any goroutine.
func (r *Runner) AcceptRise(v float64) error {
	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	st := r.meter.status
	if !st.Counter {
		return ErrNotCounter
	}
	if st.HasLast && !(v > st.Last) {
		return ErrNotHigher
	}
	h := st.Held
	if !st.HasLast || h == nil || h.Lower || math.Abs(v-h.Value) > h.MaxRise {
		return ErrRiseNotHeld
	}
	return r.saveAccept(v, true)
}

// saveAccept stores v, accepted on the page (rise: by AcceptRise), for the
// next poll to take (takeAccept). It replaces any accept the store still
// held. r.meter.mu is held.
func (r *Runner) saveAccept(v float64, rise bool) error {
	if r.store != nil {
		if err := r.store.SaveCounterAccept(r.watch.Name, v); err != nil {
			return err
		}
	}
	r.meter.pending, r.meter.restored, r.meter.pendingRise = &v, false, rise
	r.meter.unclear = nil
	r.meter.status.Accepting, r.meter.status.HasAccepting = v, true
	return nil
}

// Value is the watch's ValueStatus now. Safe to call from any goroutine.
func (r *Runner) Value() ValueStatus {
	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	st := r.meter.status
	if st.Held != nil {
		h := *st.Held
		st.Held = &h
	}
	return st
}

// takeAccept hands the evaluator a value accepted since the last poll:
// lower than its last value (AcceptLower) or higher (AcceptRise), after
// noting the watch is still running with a held rise (noteRunning). It
// runs on the poll goroutine, at the start of every poll, before the frame
// is read.
func (r *Runner) takeAccept() {
	r.noteRunning()
	r.meter.mu.Lock()
	p, restored, rise := r.meter.pending, r.meter.restored, r.meter.pendingRise
	held := r.meter.status.Held
	r.meter.pending, r.meter.restored = nil, false
	r.meter.mu.Unlock()
	if p == nil {
		return
	}
	v := *p
	last, has := r.eval.CounterLast()
	if rise && has && !(v > last) {
		// The counter got there by itself. A rise is never taken as a
		// lower value: that would move the counter down.
		r.dropAccept(v, true)
		return
	}
	// The reading after the accept (it can have been read while the
	// page posted) may have ended the hold: the display came back to the
	// counter's value, or the rise was published.
	stale := held == nil || held.Lower == rise
	if has && stale && !restored {
		r.dropAccept(v, rise)
		return
	}
	var took bool
	if rise {
		took = r.eval.AcceptRise(v)
	} else {
		took = r.eval.AcceptLower(v)
	}
	if _, has := r.eval.CounterLast(); !has {
		// Nothing published yet, before or since the restart: the
		// accepted value is where the counter starts.
		r.eval.RestoreCounter(v)
		took = true
	}
	last, _ = r.eval.CounterLast()
	if took {
		r.logf("watch %s: %s accepted as the counter's new value; readings from it up are published", r.watch.Name, num(v))
	} else {
		r.logf("watch %s: %s was accepted, but the counter is at %s already, so it carries on from there", r.watch.Name, num(v), num(last))
	}
	r.clearStored(v, last)
	r.meter.mu.Lock()
	r.meter.status.HasAccepting = r.meter.pending != nil
	r.meter.status.Last, r.meter.status.HasLast = last, true
	r.meter.status.Restored = r.meter.status.Restored && !took
	r.meter.status.Held, r.meter.status.HeldSince = nil, time.Time{}
	r.meter.mu.Unlock()
	r.meter.waitSince = time.Time{}
}

// dropAccept forgets v, accepted on the page while a value was held,
// because the hold has ended since (rise: v was a rise, which the
// counter published or got past by itself): the counter keeps its last
// value, and the saved accept is cleared.
func (r *Runner) dropAccept(v float64, rise bool) {
	last, _ := r.eval.CounterLast()
	if rise {
		r.logf("watch %s: %s was accepted, but the counter isn't holding it back any more, so it carries on from its value %s", r.watch.Name, num(v), num(last))
	} else {
		r.logf("watch %s: %s was accepted, but the display is back at the counter's value %s, so the counter carries on from there", r.watch.Name, num(v), num(last))
	}
	r.clearStored(v, last)
	r.meter.mu.Lock()
	r.meter.status.HasAccepting = r.meter.pending != nil
	r.meter.mu.Unlock()
}

// clearStored clears v, an accept the runner is done with, from the
// store, saving last with it in the same write. If that fails, v is kept
// as unclear and tried again before last is saved (clearUnclear). It runs
// on the poll goroutine.
func (r *Runner) clearStored(v, last float64) {
	if r.store == nil {
		return
	}
	if err := r.store.TakeCounterAccept(r.watch.Name, v, last); err != nil {
		r.logf("watch %s: save counter: %v", r.watch.Name, err)
		r.meter.mu.Lock()
		if r.meter.pending == nil {
			r.meter.unclear = &v
		}
		r.meter.mu.Unlock()
		return
	}
	r.meter.savedLast, r.meter.hasSavedLast, r.meter.savedAt = last, true, r.eval.Now()
	r.meter.hasSavedHeld, r.meter.savedLower = false, false
}

// clearUnclear tries again to clear an accept the store still holds
// (clearStored), and reports whether last may be saved now: not while the
// store holds an accept the counter is past, which a restart would take as
// a lower value.
func (r *Runner) clearUnclear(last float64) bool {
	r.meter.mu.Lock()
	u := r.meter.unclear
	r.meter.mu.Unlock()
	if u == nil {
		return true
	}
	if err := r.store.TakeCounterAccept(r.watch.Name, *u, last); err != nil {
		r.logf("watch %s: save counter: %v", r.watch.Name, err)
		return false
	}
	r.meter.mu.Lock()
	if r.meter.unclear == u {
		r.meter.unclear = nil
	}
	r.meter.mu.Unlock()
	r.meter.savedLast, r.meter.hasSavedLast, r.meter.savedAt = last, true, r.eval.Now()
	r.meter.hasSavedHeld, r.meter.savedLower = false, false
	return true
}

// noteValue records what one reading did to the watch's number: the value
// it published, or the hold it was stopped by (logged once per run of
// holds of one kind), and a counter's last value, saved when it moved and
// at least every counterRefresh while the same value is published again,
// and a rise held for an accept (too fast or too big), saved when it
// begins or moves and at least every counterRefresh while it lasts: a
// restart, a Save or "Move the box with it" in the middle of the hold
// then finds it (RestoreCounterHeld) and doesn't count the hold as time
// the meter could have climbed in, and the hold keeps the since it began
// with. A value held as lower is saved when it begins or changes, so the
// page shows it, with its since, from the start after one. A rise
// accepted on the page while this reading was read, that the counter
// published or got past by itself, is done with at once. It runs on the
// poll goroutine.
func (r *Runner) noteValue(ev trigger.Event, at time.Time) {
	last, hasLast := r.eval.CounterLast()
	now := r.eval.Now()
	r.meter.mu.Lock()
	st := &r.meter.status
	// The hold shown from the start is the store's: the first one read
	// after it is logged, and keeps the since when it resumes it.
	newHold := ev.Held != nil && (st.Held == nil || r.meter.heldRestored || holdKind(*st.Held) != holdKind(*ev.Held))
	// A value held as lower when it was restored is the same hold, and so
	// is a rise that still waits for an accept, for its size now and not
	// its speed, or the other way round.
	sameHold := newHold && st.Held != nil && (r.meter.heldRestored && st.Held.Lower && ev.Held.Lower ||
		!r.meter.heldRestored && st.Held.Waits() && ev.Held.Waits())
	if ev.Held != nil || ev.HasValue {
		r.meter.heldRestored = false
	}
	if ev.HasValue {
		st.Value, st.HasValue, st.At = ev.Value, true, at
		st.Held, st.HeldSince = nil, time.Time{}
		st.Restored = false
		r.meter.waitSince = time.Time{}
	}
	if ev.Held != nil {
		if newHold && !sameHold {
			st.HeldSince = at
			if ev.Held.Waits() {
				// The same hold carried on after an odd frame or a
				// restart keeps the since it began with.
				if ev.Held.Resumed && !r.meter.waitSince.IsZero() {
					st.HeldSince = r.meter.waitSince
				} else {
					r.meter.waitSince = at
				}
			}
		}
		h := *ev.Held
		st.Held = &h
	}
	heldSince := st.HeldSince
	st.Last, st.HasLast = last, hasLast
	var reached *float64
	if p := r.meter.pending; p != nil && r.meter.pendingRise && hasLast && last >= *p {
		reached = p
		r.meter.pending, r.meter.restored = nil, false
	}
	r.meter.mu.Unlock()
	if newHold {
		r.logHold(*ev.Held)
	}
	if reached != nil {
		r.dropAccept(*reached, true)
	}
	if r.store == nil || !hasLast || !r.clearUnclear(last) {
		return
	}
	held, hasHeld := r.eval.CounterHeld()
	moved := !r.meter.hasSavedLast || last != r.meter.savedLast
	idle := ev.HasValue && now.Sub(r.meter.savedAt) >= counterRefresh
	// A saved hold that has ended (a value was published) is cleared
	// with the last value.
	ended := r.meter.hasSavedHeld && !hasHeld ||
		r.meter.savedLower && (ev.HasValue || ev.Held != nil && !ev.Held.Lower)
	if moved || idle || ended {
		if err := r.store.SaveCounterLastRead(r.watch.Name, last, now, r.eval.CounterLastRead()); err != nil {
			r.logf("watch %s: save counter: %v", r.watch.Name, err)
		} else {
			r.meter.savedLast, r.meter.hasSavedLast, r.meter.savedAt = last, true, now
			r.meter.hasSavedHeld, r.meter.savedLower = false, false
		}
	}
	if !hasHeld {
		// A value held as lower is saved too, so a restart, a Save or
		// "Move the box with it" shows it from the start (restoreCounter).
		if lo := ev.Held; lo != nil && lo.Lower && (!r.meter.savedLower || lo.Value != r.meter.savedLowerValue) {
			err := r.store.SaveCounterHeld(r.watch.Name, history.CounterHeld{Value: lo.Value, At: now, Since: heldSince, Lower: true})
			if err != nil {
				r.logf("watch %s: save counter: %v", r.watch.Name, err)
			} else {
				r.meter.savedLower, r.meter.savedLowerValue = true, lo.Value
			}
		}
		return
	}
	sh := r.meter.savedHeld
	if !r.meter.hasSavedHeld || math.Abs(held.Value-sh.Value) > r.watch.MaxRise ||
		held.OneReading != sh.OneReading || held.First != sh.First || held.From != sh.From || held.Cut != sh.Cut || held.Big != sh.Big || held.Before != sh.Before || held.Unknown != sh.Unknown || held.At.Sub(sh.At) >= counterRefresh {
		since := r.meter.waitSince
		if since.IsZero() {
			since = at
		}
		r.saveHeld(held, since, now)
	}
}

// saveHeld stores held, a rise held for an accept since since, as the
// counter's hold, with seen as the last time the watch was running
// with it (CounterHeld.Seen). It runs on the poll goroutine.
func (r *Runner) saveHeld(held trigger.HeldRise, since, seen time.Time) {
	err := r.store.SaveCounterHeld(r.watch.Name, history.CounterHeld{
		Value: held.Value, At: held.At, Since: since, OneReading: held.OneReading, Over: held.Over, From: held.From, Cut: held.Cut, Big: held.Big,
		Pace: held.Pace, Per: r.baseIvl, Seen: seen, First: held.First, Before: held.Before, Unknown: held.Unknown, Read: held.Read})
	if err != nil {
		r.logf("watch %s: save counter: %v", r.watch.Name, err)
		return
	}
	r.meter.savedHeld, r.meter.hasSavedHeld = held, true
	r.meter.savedSince, r.meter.savedSeen = since, seen
	r.meter.savedLower = false
}

// noteRunning tells the counter the watch is polling (CounterPolled), and
// saves, at least every counterRefresh, that the watch is still running
// with the rise the store holds, whether this poll reads anything or not
// (a dark display, a closed gate, a camera that doesn't answer). A
// restart, a Save or "Move the box with it" then times the stop from it
// (RestoreCounterHeld): a display that was dark for long before a short
// stop isn't taken for a long stop, after which a reading below the held
// value is timed from the last value published. It runs on the poll
// goroutine, at the start of every poll (takeAccept).
func (r *Runner) noteRunning() {
	r.eval.CounterPolled()
	if r.store == nil || !r.meter.hasSavedHeld {
		return
	}
	now := r.eval.Now()
	if now.Sub(r.meter.savedSeen) < counterRefresh {
		return
	}
	if _, ok := r.eval.CounterHeld(); !ok {
		return
	}
	r.saveHeld(r.meter.savedHeld, r.meter.savedSince, now)
}

// holdKind is what a hold is for, as the log tells it: one line for each
// run of holds of one kind.
func holdKind(h trigger.Hold) string {
	switch {
	case h.Lower:
		return "lower"
	case HeldForSize(h):
		return "big"
	case h.Before != 0:
		return "before"
	case h.Cut:
		return "cut"
	case h.Unknown:
		return "unknown"
	case h.TooFast:
		return "fast"
	}
	return "agree"
}

func (r *Runner) logHold(h trigger.Hold) {
	const accept = "If the meter really shows it, accept it on the watch page"
	name := r.watch.Name
	switch {
	case h.Lower:
		r.logf("watch %s: held back %s: it is lower than the last value %s, and a counter never goes down. If the meter was replaced, accept the new value on the watch page", name, num(h.Value), num(h.Last))
	case HeldForSize(h):
		r.logf("watch %s: held back %s: it is %s above the last value %s. A rise of more than %s (100 x max_rise) always waits for Accept, however long it took. %s",
			name, num(h.Value), num(RiseOf(h)), num(h.Last), num(trigger.MaxUnaccepted(h.MaxRise)), accept)
	case h.Before != 0:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s, and it may be the same misread as before (%s then), so it isn't published however often it is read. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), num(h.Before), accept)
	case h.Cut:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s, and another value, too fast to be the meter, showed before %d readings in a row agreed on it, so it waits for Accept too. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), h.Need, accept)
	case h.Unknown:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s%s. How fast it rose isn't known, so it may be a misread and isn't published however often it is read. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), ReadBefore(h), accept)
	case h.TooFast && RiseMoved(h):
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s, and it first jumped to %s %s, so it isn't published however often it is read. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), num(h.First), jumped(h), accept)
	case h.TooFast && h.From != 0:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s, and it jumped there %s, so it isn't published however often it is read. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), jumped(h), accept)
	case h.TooFast:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s, and it rose %s %s, so it isn't published however often it is read. %s",
			name, num(h.Value), num(h.MaxRise), num(h.Last), num(RiseOf(h)), jumped(h), accept)
	default:
		r.logf("watch %s: held back %s: it is more than max_rise %s above the last value %s. It is published once %d readings in a row agree", name, num(h.Value), num(h.MaxRise), num(h.Last), h.Need)
	}
}

// jumped says how a too-fast rise came about, for the log: the value it
// jumped from when that isn't the last one (Hold.From), or else the time
// it took.
func jumped(h trigger.Hold) string {
	how := RiseOver(h)
	if h.From != 0 {
		how = "from " + num(h.From)
	}
	return how + ", faster than a meter climbs"
}

// HeldForSize reports whether h is told by its size (Hold.TooBig): always,
// except for a jump from the last value in one reading. Otherwise there
// was time for the rise, or there may have been: it is timed from when the
// last value was published, which the median does again at the first
// reading after a dark spell.
func HeldForSize(h trigger.Hold) bool {
	return h.TooBig && !(h.TooFast && h.OneReading && h.From == 0 && h.Before == 0)
}

// RiseOf is how far a held rise is above the last value, rounded so a
// difference of decimals reads as the display shows it (300, not
// 300.00000000001).
func RiseOf(h trigger.Hold) float64 { return math.Round((h.Value-h.Last)*1e6) / 1e6 }

// RiseMoved reports whether a rise held as too fast has moved on more than
// max_rise from the value it was first held at (a misread that follows the
// meter up): RiseOf and RiseOver then no longer describe one jump, so a
// sentence names the first value with RiseOver instead (Hold.First).
func RiseMoved(h trigger.Hold) bool {
	return h.TooFast && !h.Cut && h.First != 0 && math.Abs(h.Value-h.First) > h.MaxRise
}

// RiseOver says what a too-fast rise was timed over, for a sentence:
// "in one reading", or "in 12 min" since the last value was published.
func RiseOver(h trigger.Hold) string {
	if h.OneReading {
		return "in one reading"
	}
	return "in " + Span(h.Over)
}

// ReadBefore says, for a sentence after the last value, how long before
// it was last published it was read, when that was long (Hold.LastRead):
// ", which was read 24 h before it was last published", or "".
func ReadBefore(h trigger.Hold) string {
	if h.LastRead <= 0 {
		return ""
	}
	return ", which was read " + Span(h.LastRead) + " before it was last published"
}

// Span is d for a sentence: "40 s", "12 min", "5 h" or "3 days".
func Span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Round(time.Hour)/time.Hour))
	}
	return fmt.Sprintf("%d days", int(d.Round(24*time.Hour)/(24*time.Hour)))
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
