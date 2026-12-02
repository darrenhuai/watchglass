package runner

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// After every poll the runner sums up what Home Assistant should know about
// the watch besides its reading and value (Report): whether it is down,
// whether its reading has gone stale (stale_after, config/stale.go), and
// whether something is wrong with the value it shows: held back by the
// counter, behind a gate that stays closed, read through a camera that
// moved. The Home Assistant publisher turns that into the Value's
// availability and the Problem sensor; the web UI says "No reading for
// 12 min".

// Report is a watch's state for Home Assistant after its last poll.
type Report struct {
	// Down: the camera is down (the Health sensor is off).
	Down bool
	// Stale: stale_after is set and no clean reading has arrived for that
	// long. LastClean is the last clean reading (from before a restart
	// too: restoreClean), or the start of the run.
	Stale     bool
	LastClean time.Time
	// Waiting: stale_after is set, and since the watch started it hasn't
	// settled a reading from what it read since (fresh), nor has
	// stale_after passed, so whether the reading is stale isn't known.
	// Home Assistant keeps what it was told before the restart, so a
	// display that was dark then isn't shown as fresh for stale_after
	// after every restart.
	Waiting bool
	// Settling: the reading was stale and the display reads cleanly again,
	// but the value (or settled reading) in force still comes from before
	// the dark spell: with confirm 3 the median takes a few readings to
	// follow. Home Assistant keeps the Value unavailable until a fresh one
	// is in force, so the old number is never shown as current, and the
	// Problem stays on ("reading again after no reading for 12 min") until
	// then. A counter never settles: its last total is still right.
	Settling bool
	// Problem: the Problem sensor is on. Reason says why in a few words
	// ("gate closed 17 min"), every reason when there is more than one.
	// Since is when the earliest of them began, or, while Problem is off,
	// when the last one ended (or the run started). A stale spell or a
	// lost picture that began when the gate shut is the gate's cause, and
	// a move keeps the offset it was first reported with.
	Problem bool
	Reason  string
	Since   time.Time
}

// Reason prefixes the web UI looks for (StaleGateReason).
const (
	gateReason  = "gate closed "
	staleReason = "no reading for "
)

// StaleGateReason is the gate's cause as Reason tells it ("gate closed 3
// min") while the stale spell is told as the gate's, so the web UI can
// say the same as Home Assistant instead of "no reading for 3 min"; ""
// otherwise. A stale spell that isn't the gate's always has its own
// cause.
func (rp Report) StaleGateReason() string {
	if !rp.Stale || !rp.Problem {
		return ""
	}
	gate := ""
	for _, part := range strings.Split(rp.Reason, "; ") {
		switch {
		case strings.HasPrefix(part, staleReason):
			return ""
		case strings.HasPrefix(part, gateReason):
			gate = part
		}
	}
	return gate
}

// reporter is the runner's Report bookkeeping. last is read by the web UI
// under mu; the rest is the poll goroutine's own.
type reporter struct {
	mu   sync.Mutex
	last Report
	sent bool
	// started is the first poll's time; lastClean the last clean reading
	// (zero until one, unless restoreClean found one from before a
	// restart), offSince when the Problem sensor last went off. told: a
	// Report Home Assistant acts on for the Problem has been handed over
	// in this run (not Waiting with nothing to say).
	started   time.Time
	lastClean time.Time
	offSince  time.Time
	told      bool
	// unsettled: since the start (atStart) or the last stale spell, no
	// reading has settled from clean readings taken since (fresh). seen
	// holds the texts of those clean readings, the last few: a settled
	// reading is fresh when its text is one of them.
	unsettled bool
	atStart   bool
	seen      []string
	// spellFrom is when the last stale spell began (its last clean
	// reading), and backAt the first clean reading after it, zero until
	// one: while the watch is settling, the Problem says how long the
	// spell lasted, as of then, so its reason doesn't change every poll.
	spellFrom time.Time
	backAt    time.Time
	// moveSince is the move the Problem's offset is about (its Since), and
	// moveDX, moveDY that offset as first reported (moveOffset).
	moveSince      time.Time
	moveDX, moveDY int
	// gateCause is the gate's cause as last told for a stale spell that
	// is the gate's, gateClean that spell's last clean reading, and
	// gateSeen the last poll it was told at with the gate shut: the spell
	// stays the gate's to its end (buildReport).
	gateCause cause
	gateClean time.Time
	gateSeen  time.Time
}

// fresh notes one poll for the unsettled state: clean says it read the
// display cleanly. It ends once the reading in force (ev.Settled, which a
// numeric watch's Value comes from) is one read since the spell, or, on a
// counter, at the first clean reading.
func (r *Runner) fresh(ev trigger.Event, clean bool) {
	if !r.rep.unsettled || !clean {
		return
	}
	if r.watch.IsCounter() {
		r.rep.unsettled, r.rep.seen = false, nil
		return
	}
	// The median window holds the last 2*confirm-1 numbers, so its
	// reading is one of the last that many clean ones.
	keep := 2*r.watch.Trigger.Confirm - 1
	if keep < 1 {
		keep = 1
	}
	r.rep.seen = append(r.rep.seen, ev.Reading)
	if len(r.rep.seen) > keep {
		r.rep.seen = append(r.rep.seen[:0], r.rep.seen[len(r.rep.seen)-keep:]...)
	}
	if !ev.HasSettled {
		return
	}
	for _, s := range r.rep.seen {
		if s == ev.Settled {
			r.rep.unsettled, r.rep.seen = false, nil
			return
		}
	}
}

// LastReport is the Report of the watch's last poll, false before its
// first. Safe to call from any goroutine.
func (r *Runner) LastReport() (Report, bool) {
	r.rep.mu.Lock()
	defer r.rep.mu.Unlock()
	return r.rep.last, r.rep.sent
}

// noteReport works out the Report after one poll (Tick calls it, with what
// tick returned) and hands it to OnReport when it changed. A poll that
// ended because the watch is stopping says nothing about the display.
func (r *Runner) noteReport(ctx context.Context, ev trigger.Event, err error) {
	if ctx.Err() != nil {
		return
	}
	now := r.clock.Now()
	if r.rep.started.IsZero() {
		r.rep.started, r.rep.offSince = now, now
		r.rep.unsettled, r.rep.atStart = true, true
	}
	clean := err == nil && !r.gate.skipped && r.watch.Trigger.Type != "pixel_change" && r.eval.Clean(ev.Reading, ev.Unsure)
	if clean {
		r.rep.lastClean = now
		if r.rep.unsettled && !r.rep.atStart && r.rep.backAt.IsZero() {
			r.rep.backAt = now
		}
	}
	r.fresh(ev, clean)
	rp := r.buildReport(now)
	if !rp.Waiting || rp.Problem {
		r.rep.told = true
	}
	if rp.Stale {
		r.rep.unsettled, r.rep.atStart, r.rep.seen = true, false, nil
		r.rep.spellFrom, r.rep.backAt = rp.LastClean, time.Time{}
	}
	r.rep.mu.Lock()
	// LastClean moves on every clean poll; only the web UI's "No reading
	// for" needs it, so it alone doesn't make a Report news for Home
	// Assistant (one more queued publish on every poll of every watch).
	prev, cur := r.rep.last, rp
	prev.LastClean, cur.LastClean = time.Time{}, time.Time{}
	changed := !r.rep.sent || cur != prev
	r.rep.last, r.rep.sent = rp, true
	r.rep.mu.Unlock()
	if changed && r.OnReport != nil {
		r.OnReport(rp)
	}
}

// cause is one reason the Problem sensor is on, and when it began.
type cause struct {
	text  string
	since time.Time
}

// buildReport is the Report as of now.
func (r *Runner) buildReport(now time.Time) Report {
	rp := Report{Down: r.isDown}
	clean := r.rep.lastClean
	if clean.IsZero() {
		clean = r.rep.started
	}
	rp.LastClean = clean
	if sa := time.Duration(r.watch.StaleAfter); sa > 0 {
		switch {
		case now.Sub(clean) >= sa:
			rp.Stale = true
		case r.rep.unsettled && r.rep.atStart:
			rp.Waiting = true
		case r.rep.unsettled:
			rp.Settling = true
		}
	}
	var cs []cause
	r.meter.mu.Lock()
	held, heldSince := r.meter.status.Held, r.meter.status.HeldSince
	r.meter.mu.Unlock()
	if held != nil {
		cs = append(cs, cause{heldReason(*held, r.watch), heldSince})
	}
	// A gate that is shut, and a stale spell or a lost picture that began
	// when it shut, are one story: a dark lens or a display that stopped
	// on another page closes the gate, leaves nothing to read, and hides
	// the picture around the box, at the same poll. They are told as the
	// gate's one cause, with one span, instead of three that tick over at
	// different polls. A stale spell is the gate's when the gate shut in
	// its first half, so the gate is most of why nothing was read: a few
	// '?' while the light fades, or a shaky camera's odd misread, often
	// come between the last clean reading and the gate shutting. A spell
	// that was mostly '?' with the gate open, or was already told before
	// the gate shut, stays its own cause.
	g := r.Gate()
	shut := g.Gated && !g.Open && !g.ClosedSince.IsZero()
	staleWithGate := rp.Stale && shut && !g.ClosedSince.After(clean.Add(time.Duration(r.watch.StaleAfter)/2))
	var st drift.Status
	if r.Drift != nil {
		st = r.Drift.Status()
	}
	lostWithGate := st.State == drift.Lost && shut && r.sameSpell(st.Since, g.ClosedSince)
	switch {
	case shut && (g.Long || staleWithGate || lostWithGate):
		c := cause{gateReason + reasonSpan(now.Sub(g.ClosedSince)), g.ClosedSince}
		cs = append(cs, c)
		if staleWithGate {
			r.rep.gateCause, r.rep.gateClean, r.rep.gateSeen = c, clean, now
		}
	case rp.Stale && !r.rep.gateCause.since.IsZero() && r.rep.gateClean.Equal(clean) && now.Sub(r.rep.gateSeen) < time.Duration(r.watch.StaleAfter):
		// A stale spell told as the gate's stays the gate's until a
		// clean reading ends it: the polls after the gate opens often
		// read '?' (the display lighting up, a shaky camera that moved
		// and reads a digit short for a while), and telling them as "no
		// reading" would send Home Assistant another reason and since.
		// The reason it was told last is kept as it was, unless the gate
		// has been open for stale_after with nothing read: then the
		// display itself can't be read, and that is its own cause.
		staleWithGate = true
		cs = append(cs, r.rep.gateCause)
	}
	if !rp.Stale {
		r.rep.gateCause = cause{}
	}
	switch st.State {
	case drift.Moved:
		dx, dy := r.moveOffset(st)
		cs = append(cs, cause{"camera moved " + strings.Replace(drift.Offset(dx, dy), " and ", ", ", 1), st.Since})
	case drift.Lost:
		if !lostWithGate {
			cs = append(cs, cause{"box not in view", st.Since})
		}
	}
	switch {
	case rp.Stale && !staleWithGate:
		cs = append(cs, cause{staleReason + reasonSpan(now.Sub(clean)), clean})
	case rp.Settling:
		// The display reads again, but the Value stays unavailable until
		// a value read since is in force: the Problem stays on until
		// then, so Home Assistant never shows it off with no Value.
		from, back := r.rep.spellFrom, r.rep.backAt
		if from.IsZero() {
			from = clean
		}
		if back.IsZero() {
			back = now
		}
		cs = append(cs, cause{"reading again after no reading for " + reasonSpan(back.Sub(from)), from})
	}
	if len(cs) == 0 {
		// Off since now when it was on, and when Home Assistant first
		// hears it is off in this run: after a restart HA may still show
		// the Problem it was told before, and it goes off now, not when
		// watchglass started.
		if r.rep.last.Problem || !r.rep.told && !rp.Waiting {
			r.rep.offSince = now
		}
		rp.Since = r.rep.offSince
		return rp
	}
	rp.Problem = true
	texts := make([]string, len(cs))
	for i, c := range cs {
		texts[i] = c.text
		if !c.since.IsZero() && (rp.Since.IsZero() || c.since.Before(rp.Since)) {
			rp.Since = c.since
		}
	}
	if rp.Since.IsZero() {
		rp.Since = now
	}
	rp.Reason = strings.Join(texts, "; ")
	return rp
}

// sameSpell reports whether a and b, the starts of two causes, are the
// same moment as far as the polls can tell: within an interval and a half
// of each other (the longer of interval and max_interval, which a poll
// before the gate shut may have backed off to, unless the watch never
// backs off, PollsSteadily; the half covers the time a poll takes).
func (r *Runner) sameSpell(a, b time.Time) bool {
	gap := time.Duration(r.watch.Interval)
	if m := time.Duration(r.watch.MaxInterval); m > gap && !r.watch.PollsSteadily() {
		gap = m
	}
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d <= gap+gap/2
}

// heldReason is a held value in a few words, with the watch's unit:
// "held: 4790 kWh is lower than 4815 kWh".
func heldReason(h trigger.Hold, w config.Watch) string {
	unit := ""
	if u := config.NormalizeUnit(w.Unit); u != "" {
		unit = " " + u
	}
	v := func(f float64) string { return num(f) + unit }
	switch {
	case h.Lower:
		return fmt.Sprintf("held: %s is lower than %s", v(h.Value), v(h.Last))
	case HeldForSize(h):
		return fmt.Sprintf("held: %s is %s above %s, and a rise this big always waits for Accept", v(h.Value), v(RiseOf(h)), v(h.Last))
	case h.Before != 0:
		return fmt.Sprintf("held: %s is %s above %s, and may be the same misread as before (%s then)", v(h.Value), v(RiseOf(h)), v(h.Last), v(h.Before))
	case h.Cut:
		return fmt.Sprintf("held: %s is %s above %s, and another value, too fast for the meter, came before it was confirmed", v(h.Value), v(RiseOf(h)), v(h.Last))
	case h.Unknown:
		return fmt.Sprintf("held: %s is %s above %s%s; how fast it rose isn't known", v(h.Value), v(RiseOf(h)), v(h.Last), ReadBefore(h))
	case RiseMoved(h) && h.From != 0:
		return fmt.Sprintf("held: %s is %s above %s, after a jump from %s to %s", v(h.Value), v(RiseOf(h)), v(h.Last), v(h.From), v(h.First))
	case RiseMoved(h):
		return fmt.Sprintf("held: %s is %s above %s, after a jump to %s, too fast for the meter", v(h.Value), v(RiseOf(h)), v(h.Last), v(h.First))
	case h.TooFast && h.From != 0:
		return fmt.Sprintf("held: %s is %s above %s, a jump from %s", v(h.Value), v(RiseOf(h)), v(h.Last), v(h.From))
	case h.TooFast:
		return fmt.Sprintf("held: %s is %s above %s, too fast for the meter", v(h.Value), v(RiseOf(h)), v(h.Last))
	}
	return fmt.Sprintf("held: %s is more than %s above %s", v(h.Value), v(h.MaxRise), v(h.Last))
}

// reasonSteps are the spans a Problem reason counts in under an hour,
// longest first.
var reasonSteps = []time.Duration{
	45 * time.Minute, 30 * time.Minute, 20 * time.Minute, 15 * time.Minute, 10 * time.Minute,
	5 * time.Minute, 4 * time.Minute, 3 * time.Minute, 2 * time.Minute, time.Minute,
	45 * time.Second, 30 * time.Second, 15 * time.Second,
}

// reasonSpan is how long a cause has lasted, for the Problem's reason
// ("gate closed 15 min"): rounded down to a step that grows the longer it
// lasts (every minute up to 5, then 10, 15, 20, 30 and 45 min, then whole
// hours, then days). Home Assistant records a row each time the reason
// changes, so it changes about a dozen times in the first hour instead of
// sixty; the since attribute has the exact start. The web UI counts every
// minute (ForText).
func reasonSpan(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return ForText(d)
	case d >= time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	for _, s := range reasonSteps {
		if d >= s {
			return ForText(s)
		}
	}
	return ForText(d)
}

// cleanScan is how many of its last recorded readings a watch looks
// through at a start for its last clean one (restoreClean): close to three
// hours at a 5 s interval.
const cleanScan = 2000

// restoreClean carries the time of the last clean reading over a restart,
// from the readings history keeps, when the watch last read its region
// within restoreWindow (a Save, an update, a reboot). A display that was
// dark before the restart then still has had no reading since the same
// time after it, as Home Assistant's retained Problem says, and the
// Report goes stale at the first poll that doesn't read it when that is
// already longer than stale_after ago. After a longer stop, or once what
// the watch looks at has changed, it starts fresh, so the time watchglass
// was off isn't counted as time without a reading. History keeps no
// unsure flag, so a digit the decoder wasn't sure of counts as read here.
// With no clean reading among the last cleanScan, the oldest of them
// stands in: there has been none since at least then. New calls it before
// restoreState, which rewrites the saved fingerprint.
func (r *Runner) restoreClean(now time.Time) {
	if r.store == nil || r.watch.StaleAfter <= 0 || r.watch.Trigger.Type == "pixel_change" {
		return
	}
	name := r.watch.Name
	if row, ok, err := r.store.LoadTriggerState(name); err != nil || ok && row.Fingerprint != Fingerprint(r.watch) {
		return
	}
	polled, ok, err := r.store.LastPolled(name)
	if err != nil || !ok || now.Sub(polled) > restoreWindow(r.watch) || polled.After(now.Add(clockSlack)) {
		return
	}
	rows, err := r.store.LastN(name, cleanScan)
	if err != nil || len(rows) == 0 {
		return
	}
	for _, row := range rows {
		if r.eval.Clean(row.Reading, false) {
			r.rep.lastClean = row.TS
			return
		}
	}
	r.rep.lastClean = rows[len(rows)-1].TS
}

// ForText is a span in whole units, rounded down so it only changes once
// a unit: "45 s", "12 min", "3 h", "2 days".
func ForText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
}
