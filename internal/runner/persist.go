package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/health"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// A watch's trigger state (when it last fired, what it had settled on) is
// kept in the history database, so a restart doesn't re-send an alert that
// already went out. All of it happens on two goroutines that never overlap:
// New reads it on the caller's, before Run exists, and Tick writes it on
// the poll goroutine. The supervisor waits for a watch's poll goroutine to
// exit before it starts the next runner for the same name.

// restoreFloor is the shortest time a settled state stays good for after
// the watch last read its region: long enough for a Save, an update or a
// reboot.
const restoreFloor = 15 * time.Minute

// restoreWindow is how long after its last reading a watch's settled state
// is still taken to be about what is on the display now. A restart inside
// it carries on; after it the watch starts fresh, so a condition that is
// met when watchglass comes back from a day off is reported, as news. A
// slow poll extends it, where one gap can outlast the floor. The cooldown
// doesn't: the display may have gone through a whole new event while
// watchglass was off, and the restored fire time already holds a repeat
// back until the cooldown ends, as it would have without the restart.
// The slowest poll is max_interval, except on a watch that never slows
// down (a counter with max_rise, PollsSteadily).
func restoreWindow(w config.Watch) time.Duration {
	d := restoreFloor
	gap := time.Duration(w.Interval)
	if m := time.Duration(w.MaxInterval); m > gap && !w.PollsSteadily() {
		gap = m
	}
	if 2*gap > d {
		d = 2 * gap
	}
	return d
}

// Fingerprint identifies the question a watch asks: what it looks at
// (source, region, gate, engine, letters, preprocess) and what it looks
// for (trigger type, pattern, op, threshold). Saved trigger state is only
// restored under the same fingerprint, so editing any of those starts the
// watch fresh, and editing anything else (notify URLs, interval, confirm,
// cooldown, headers, stale_after, the Home Assistant unit, counter and
// max_rise, the camera's password, a field the trigger type doesn't read,
// another spelling of the same preprocess) does not.
//
// It hashes the whole watch with the fields that don't matter cleared,
// rather than listing the ones that do, so a field added to config.Watch
// later counts as part of the question until someone decides otherwise:
// forgetting to exclude one costs a repeat alert when it is edited,
// forgetting to include one would cost a missed alert. The hash is of the
// YAML form, where an omitempty field left at its zero value doesn't
// appear, so adding such a field changes no existing watch's fingerprint.
func Fingerprint(w config.Watch) string {
	w.Name = ""
	w.Interval, w.MaxInterval, w.HealthAfter, w.StaleAfter = 0, 0, 0, 0
	w.Notify, w.Headers, w.TLSInsecure = nil, nil, false
	w.Unit, w.DeviceClass, w.Counter, w.MaxRise = "", "", false, 0
	w.CheckMoves, w.MoveAlert = nil, false
	w.Trigger.Confirm, w.Trigger.Cooldown = 0, 0
	if w.Engine == "" {
		w.Engine = "tesseract" // the default, spelled either way
	}
	// A new camera password is the same camera, in the user:password@ part
	// or in the query, as many snapshot URLs take it (?user=&password=, or
	// a ?token=): source.StripLogin's list, the one the login wait goes by.
	if u, err := url.Parse(w.Source); err == nil && source.StripLogin(u) {
		w.Source = u.String()
	}
	// Preprocess as imgproc.Apply reads it, not as it is spelled: upscale 0
	// and 1 are both off (the web form writes 1 back as 0), and a binarize
	// level grays the image whether Grayscale is ticked or not.
	if w.Preprocess.Upscale < 2 {
		w.Preprocess.Upscale = 0
	}
	if w.Preprocess.Threshold > 0 {
		w.Preprocess.Grayscale = false
	}
	// A gate read with the watch's own engine is the same gate whether
	// its engine is spelled out or not.
	if w.Gate != nil {
		g := *w.Gate
		if g.Engine == w.Engine { // w.Engine is spelled out above
			g.Engine = ""
		}
		w.Gate = &g
	}
	// Fields the trigger type never reads, which the web UI may still carry
	// over from another type.
	switch w.Trigger.Type {
	case "pixel_change":
		w.Engine, w.Letters, w.Preprocess = "", false, config.Preprocess{}
		w.Trigger.Pattern, w.Trigger.Op = "", ""
	case "ocr_match", "value":
		w.Trigger.Op, w.Trigger.Threshold = "", 0
	case "ocr_changed":
		w.Trigger.Pattern, w.Trigger.Op, w.Trigger.Threshold = "", "", 0
	}
	b, err := yaml.Marshal(w)
	if err != nil {
		// Nothing in a Watch fails to marshal; if that ever changes, a
		// fingerprint that matches nothing only means starting fresh.
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CarryState hands watch from's saved trigger state (when it last fired,
// what it had settled on, whether that alert went out) to to, the same
// watch with its box moved with the picture ("Move the box with it"). The
// region is part of the fingerprint, so without this the restart would
// start fresh and a condition that already fired would fire again inside
// its cooldown; the box followed the camera, the question is the same. A
// region changed by hand still starts fresh. Call it with the watch
// stopped, before it starts again. A row about another question, or none,
// is left alone.
func CarryState(store *history.Store, from, to config.Watch) error {
	if store == nil {
		return nil
	}
	row, ok, err := store.LoadTriggerState(from.Name)
	if err != nil || !ok {
		return err
	}
	if fp := Fingerprint(from); fp == "" || row.Fingerprint != fp {
		return nil
	}
	row.Fingerprint = Fingerprint(to)
	return store.SaveTriggerState(to.Name, row)
}

// clockSlack is how far in the future a saved fire time may be before it
// is taken as written under a wrong clock.
const clockSlack = time.Minute

// restoreState loads the watch's saved trigger state into the evaluator if
// it still applies. The fire time is restored whenever the fingerprint
// matches, so a running cooldown ends when it was going to. The settled
// state is restored only inside restoreWindow of the watch's last reading.
// Neither is restored if the last fire's alert never went out (a wrong
// notify URL, or watchglass stopping before it was sent): a condition that
// still holds then fires again, to the notify URLs the watch has now.
// Whatever the outcome, the saved row is left agreeing with the evaluator:
// state that was not restored is forgotten for good, not picked up by the
// restart after this one.
func (r *Runner) restoreState(now time.Time) {
	if r.store == nil {
		return
	}
	name := r.watch.Name
	r.fingerprint = Fingerprint(r.watch)
	row, ok, err := r.store.LoadTriggerState(name)
	if err != nil {
		r.logf("watch %s: couldn't read its saved trigger state, so it starts fresh: %v", name, err)
		return
	}
	if !ok {
		return
	}
	rowState := trigger.State{LastFired: row.LastFired, Stable: row.Stable, HasStable: row.HasStable}
	if row.Fingerprint != r.fingerprint || r.fingerprint == "" {
		r.logf("watch %s: what it looks at or looks for has changed, so it starts fresh", name)
		r.persist(trigger.State{})
		return
	}
	if !row.LastFired.IsZero() && !row.Delivered {
		// The registry still hears of the fire: it happened.
		r.restoredFire = row.LastFired
		// A change watch starting fresh takes its first reading as the one
		// to compare with, so its alert is not raised again.
		if t := r.watch.Trigger.Type; t == "ocr_changed" || t == "pixel_change" {
			r.logf("watch %s: its last alert (%s) may not have gone out, and it isn't sent again: after a restart a change watch compares with its first new reading", name, row.LastFired.Format("2006-01-02 15:04:05"))
		} else {
			r.logf("watch %s: its last alert (%s) may not have gone out, so a condition that still holds is reported again", name, row.LastFired.Format("2006-01-02 15:04:05"))
		}
		// The URLs that took it are not sent it again, while it is the
		// same alert: the condition held when the state was last saved,
		// and holds until the watch sees otherwise (Tick).
		if len(row.Taken) > 0 && row.HasStable && row.Stable == condMet {
			r.resendTaken = map[string]bool{}
			for _, k := range row.Taken {
				r.resendTaken[k] = true
			}
		}
		r.saved = rowState
		r.persist(trigger.State{})
		return
	}
	st := trigger.State{LastFired: row.LastFired}
	if st.LastFired.After(now.Add(clockSlack)) {
		// Written while the clock was ahead: kept, it would hold every alert
		// back until that time plus the cooldown, on every restart.
		r.logf("watch %s: its saved fire time %s is in the future (was the clock wrong?), so it is dropped", name, st.LastFired.Format("2006-01-02 15:04:05"))
		st.LastFired = time.Time{}
	}
	if row.HasStable {
		polled, ok, err := r.store.LastPolled(name)
		switch {
		case err != nil:
			r.logf("watch %s: couldn't read when it last polled, so it starts fresh: %v", name, err)
		case !ok || now.Sub(polled) > restoreWindow(r.watch):
			ago := "an unknown time"
			if ok {
				ago = now.Sub(polled).Round(time.Second).String()
			}
			r.logf("watch %s: it last read the screen %s ago, too long to assume the display is unchanged, so a condition that holds now counts as new", name, ago)
		default:
			st.Stable, st.HasStable = row.Stable, true
		}
	}
	r.eval.Restore(st)
	st = r.eval.State()
	r.saved = rowState
	if !st.LastFired.IsZero() {
		r.restoredFire, r.restoredSent = st.LastFired, true
	}
	if st.HasStable {
		if st.LastFired.IsZero() {
			r.logf("watch %s: carrying on from before the restart", name)
		} else {
			r.logf("watch %s: carrying on from before the restart (last fired %s)", name, st.LastFired.Format("2006-01-02 15:04:05"))
		}
	}
	if !st.Equal(rowState) {
		r.persist(st)
	}
}

// saveState writes the evaluator's state if it changed since the last
// write: after a fire, or when a new settled state commits. Most polls
// change neither and write nothing.
func (r *Runner) saveState() {
	if r.store == nil {
		return
	}
	if st := r.eval.State(); !st.Equal(r.saved) {
		r.persist(st)
	}
}

// persist writes st as the watch's saved state. A failed write is logged
// and tried again on the next poll (r.saved still differs). A new fire is
// written as not delivered; markDelivered changes that once it is sent.
func (r *Runner) persist(st trigger.State) {
	err := r.store.SaveTriggerState(r.watch.Name, history.TriggerState{
		Fingerprint: r.fingerprint, LastFired: st.LastFired, Stable: st.Stable, HasStable: st.HasStable})
	if err != nil {
		r.logf("watch %s: save trigger state: %v", r.watch.Name, err)
		return
	}
	r.saved = st
}

// markDelivered records that the alert of the fire at fired went out (or
// that there was nowhere to send it), so the next start doesn't send it
// again. It runs on the sender goroutine; the store serialises it with the
// poll goroutine's writes, and it only touches the row while the row is
// still about that fire.
func (r *Runner) markDelivered(fired time.Time) {
	if r.store == nil || fired.IsZero() {
		return
	}
	if err := r.store.MarkDelivered(r.watch.Name, fired); err != nil {
		r.logf("watch %s: save trigger state: %v", r.watch.Name, err)
	}
}

// markTaken records which notify URLs (by urlKey) took the alert of the
// fire at fired while another still hadn't, so the restart re-send skips
// them. It runs on the sender goroutine, like markDelivered.
func (r *Runner) markTaken(fired time.Time, keys []string) {
	if r.store == nil || fired.IsZero() || len(keys) == 0 {
		return
	}
	if err := r.store.MarkTaken(r.watch.Name, fired, keys); err != nil {
		r.logf("watch %s: save trigger state: %v", r.watch.Name, err)
	}
}

// RestoredFire is when the watch last fired according to the state New
// found saved, or false if it found none. The supervisor uses it to tell
// the registry, which is in memory and would otherwise say the watch has
// never fired until it fires again.
func (r *Runner) RestoredFire() (time.Time, bool) {
	return r.restoredFire, !r.restoredFire.IsZero()
}

// RestoredSent says whether the alert of the RestoredFire fire went out
// (every notify URL took it, or there was none to send it to).
func (r *Runner) RestoredSent() bool { return r.restoredSent }

// A watch's stream health verdict is kept beside its trigger state, so a
// restart while the camera is down doesn't send the "down" alert again:
// the supervisor starts the tracker down (SeedDown, as for a Save &
// restart), it stays quiet while the camera stays down, and the first poll
// that produces a reading sends the one "recovered" alert. It is kept by
// watch name, like the in-memory verdict a Save & restart carries over: a
// camera fixed while watchglass was off is reported recovered at the first
// reading.

// restoreHealth loads the saved verdict when it is down (RestoredDown).
func (r *Runner) restoreHealth() {
	if r.store == nil {
		return
	}
	h, ok, err := r.store.LoadHealth(r.watch.Name)
	if err != nil {
		r.logf("watch %s: couldn't read its saved stream health, so it starts as healthy: %v", r.watch.Name, err)
		return
	}
	if !ok || !h.Down {
		return
	}
	// An older build saved the message without masking every form of
	// password (one in the URL's path, loginpas=...), so mask it again.
	h.Message = source.RedactText(h.Message)
	r.restoredDown = &h
}

// saveHealth writes a health transition. A failed write is logged; the
// next transition writes again.
func (r *Runner) saveHealth(hev health.Event, at time.Time) {
	if r.store == nil {
		return
	}
	err := r.store.SaveHealth(r.watch.Name, history.HealthState{Down: hev.State == "down", Since: at, Message: hev.Message})
	if err != nil {
		r.logf("watch %s: save stream health: %v", r.watch.Name, err)
	}
}

// RestoredDown is the down verdict New found saved (when it began and its
// message), or false. The supervisor seeds the tracker with it (SeedDown)
// and tells the registry, which is in memory and would otherwise show the
// watch as running until the camera answers.
func (r *Runner) RestoredDown() (history.HealthState, bool) {
	if r.restoredDown == nil {
		return history.HealthState{}, false
	}
	return *r.restoredDown, true
}
