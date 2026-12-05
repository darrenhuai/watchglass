package web

import (
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// driftView is what the page says about a watch's position
// (internal/drift): the picture around its box moved, or can't be found,
// or the area is too plain to tell.
type driftView struct {
	State  drift.State
	Offset string // Moved: "14 px right and 3 px down"
	DX, DY int
	Since  time.Time
	// Small, Repeats: drift.Status's. Unread: the box was moved with the
	// picture and hasn't read since (drift.Board.MovedBoxUnread).
	Small, Repeats, Unread bool
	// Name and Base build the action URLs in live.html.
	Name, Base string
}

// Sentence is the warning as one line, for the dashboard's title and
// the Live panel; times in the server's zone.
func (d driftView) Sentence() string {
	switch d.State {
	case drift.Moved:
		return "The picture around this box moved about " + d.Offset + " since " + d.Since.Format("15:04") + ". Readings may be wrong until the box is moved."
	case drift.Lost:
		return "The picture around this box hasn't been in view since " + d.Since.Format("15:04") + ". Is the camera covered or pointed elsewhere? Readings may be wrong until it is back."
	}
	return ""
}

// Warn says whether the view is a warning (Moved or Lost).
func (d driftView) Warn() bool { return d.State == drift.Moved || d.State == drift.Lost }

// Note is the Live panel's note when the view isn't a warning: the box
// was moved with the picture and doesn't read, or the check can't go by
// the area around the box.
func (d driftView) Note() string {
	switch {
	case d.Unread:
		return "The moved box doesn't read. It may sit a pixel off the digits: click the snapshot, nudge the box with the arrow keys (hold Alt for steps of 0.1% of the frame, about a pixel), press Test this region, and save once it reads."
	case d.Repeats && d.State == drift.Unusable:
		return "The picture around this box repeats, so a move is uncertain: watchglass doesn't say the camera moved, and can't move the box with it. It tries again in a few minutes."
	case d.Repeats:
		return "The picture around this box repeats, so a move is uncertain: watchglass doesn't say the camera moved, and can't move the box with it."
	case d.Small:
		return "watchglass can't tell whether the camera moves: this box leaves too little of the picture around it."
	case d.State == drift.Unusable:
		return "watchglass can't tell from the area around this box whether the camera moves: it is too plain right now, or changes too much. It tries again in a few minutes."
	}
	return ""
}

// driftFor is the watch's position view, or nil when there is nothing
// to say: the check is off, still learning, or the picture is where it
// was.
func (s *Server) driftFor(r *http.Request, name string) *driftView {
	st, ok := s.sup.Drift.Status(name)
	if !ok {
		return nil
	}
	v := &driftView{State: st.State, Offset: drift.Offset(st.DX, st.DY), DX: st.DX, DY: st.DY, Since: st.Since,
		Small: st.Small, Repeats: st.Repeats, Unread: s.sup.Drift.MovedBoxUnread(name), Name: name, Base: s.base(r)}
	switch {
	case st.State == drift.Moved, st.State == drift.Lost, st.State == drift.Unusable, v.Unread:
		return v
	case st.Repeats && st.State == drift.Steady:
		// The picture's latest checks repeat: nothing it measures now
		// is trusted, which the page should say.
		return v
	}
	return nil
}

// driftMark is the dashboard row's marker: its label and, as its
// title, the sentence the Live panel shows.
// lost: the picture is out of view, not moved.
type driftMark struct {
	Label, Title string
	lost         bool
}

// driftWarning is the dashboard row's marker, or nil.
func (s *Server) driftWarning(r *http.Request, name string) *driftMark {
	d := s.driftFor(r, name)
	if d == nil || !d.Warn() {
		return nil
	}
	label := "camera moved"
	if d.State == drift.Lost {
		label = "not in view"
	}
	return &driftMark{Label: label, Title: d.Sentence(), lost: d.State == drift.Lost}
}

// lostReason is how Home Assistant's Problem names a box out of view
// (runner/report.go) when it tells it apart from the gate.
const lostReason = "box not in view"

// listMoved is the watch list's marker (driftWarning), left out when it
// would only say again what the gate tag beside it says: a dark lens shuts
// the gate and hides the picture around the box at the same poll, and Home
// Assistant's Problem tells that as the gate's one cause ("gate closed 12
// min"), so the list does too. A camera that moved, and a box out of view
// that Problem names apart from the gate, still show. The error row draws
// no gate tag, so renderIndex gives it driftWarning's marker instead.
func (s *Server) listMoved(r *http.Request, wc config.Watch, gate *gateView, stale *staleView) *driftMark {
	m := s.driftWarning(r, wc.Name)
	if m == nil || !m.lost {
		return m
	}
	gateTag := gate != nil && gate.Long || stale != nil && strings.HasPrefix(stale.Label, "gate closed ")
	if !gateTag {
		return m
	}
	get := s.reportOf
	if get == nil {
		if s.sup == nil {
			return m
		}
		get = s.sup.Report
	}
	if rp, ok := get(wc.Name); ok && rp.Problem && !strings.Contains(rp.Reason, lostReason) {
		return nil
	}
	return m
}

// sameMove is how far, in pixels, the offset a page showed may be from
// the one the check has now for "Move the box with it" to go ahead.
const sameMove = 2

// moveBox moves the watch's box by the offset its position check
// measured, saves the config (comments kept, as every save), restarts the
// watch and has it take a new reference from its first frame. The form
// carries the offset the page showed: if the check has measured another
// one since, nothing is moved and the page says so.
func (s *Server) moveBox(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.findWatch(name); !ok {
		s.noWatch(w, r)
		return
	}
	// The status is read under applyMu, so a Save that lands at the same
	// moment either comes first (a new box: the check is learning again,
	// and nothing is moved) or after the move.
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	st, ok := s.sup.Drift.Status(name)
	if !ok || st.State != drift.Moved {
		s.setFlash(w, r, "drift-gone", name, "")
		http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
		return
	}
	// The check keeps refining the offset while the picture stays moved,
	// so it can be a pixel or two off what the page showed: that is the
	// same move, measured better, and the box moves by the better one.
	// Further than that, the picture moved again.
	fdx, errX := strconv.Atoi(r.FormValue("dx"))
	fdy, errY := strconv.Atoi(r.FormValue("dy"))
	if errX != nil || errY != nil || math.Hypot(float64(fdx-st.DX), float64(fdy-st.DY)) > sameMove {
		s.setFlash(w, r, "drift-changed", name, "")
		http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
		return
	}
	var moved config.Region
	var movedGate *config.Region
	before, _ := s.findWatch(name)
	err := s.mutateConfig(func(c *config.Config) error {
		for i := range c.Watches {
			if c.Watches[i].Name == name {
				moved = drift.Shifted(c.Watches[i].Region, st)
				c.Watches[i].Region = moved
				// The gate box sits on the same display, so it moved by
				// the same offset. Shifted on a copy: mutateConfig copies
				// the Watches slice, not the gate it points to, which the
				// live config and the running watch share (checkGate
				// copies it for the same reason). A write through the
				// pointer would move the running watch's gate before the
				// save, and leave it moved if the save failed.
				if g := c.Watches[i].Gate; g != nil {
					ng := *g
					ng.Region = drift.Shifted(g.Region, st)
					c.Watches[i].Gate = &ng
					movedGate = &ng.Region
				}
				return nil
			}
		}
		return errWatchVanished
	})
	if err != nil {
		msg := "watchglass couldn't write " + s.configFile() + ", so the box wasn't moved and the watch keeps running as it was."
		switch {
		case errors.Is(err, errWatchVanished):
			msg = "This watch was deleted, so there was no box to move."
		case !errors.Is(err, errSaveFailed):
			msg = "The rest of " + s.configFile() + " didn't validate, so the box wasn't moved and the watch keeps running as it was."
		}
		s.renderError(w, r, statusFor(err), errorPageData{
			Title: "Couldn't move the box of " + name, Message: msg, Detail: err.Error(),
			BackURL: "/watch/" + url.PathEscape(name), BackLabel: "Back to " + name,
		})
		return
	}
	canonical, _ := s.findWatch(name)
	s.sup.Stop(name)
	s.reg.DropSamples(name)
	// The box followed the camera: the watch asks the same question, so
	// what its trigger knew (when it last fired, what it had settled on)
	// carries over to the moved box, and a condition that already fired
	// doesn't fire again inside its cooldown. A region changed by hand
	// still starts fresh.
	if err := runner.CarryState(s.sup.History(), before, canonical); err != nil {
		s.logf("watch %s: couldn't carry its trigger state over to the moved box, so it starts fresh: %v", name, err)
	}
	s.sup.Drift.Retake(name)
	s.sup.Drift.BoxMoved(name, canonical.Region)
	if err := s.sup.Start(s.RunCtx, canonical); err != nil {
		s.logf("ERROR: move box %s: saved, but restart failed: %s. The watch is now stopped.", name, supervisor.WithoutName(name, err))
		s.renderError(w, r, http.StatusInternalServerError, errorPageData{
			Title:   "Moved the box, but the watch didn't restart",
			Message: "The new box is in " + s.configFile() + ", but " + name + " is stopped until you fix this and save again.",
			Reason:  friendlyStartError(err), Detail: err.Error(),
			BackURL: "/watch/" + url.PathEscape(name), BackLabel: "Back to " + name,
		})
		return
	}
	s.notifyConfigChanged()
	if movedGate != nil {
		s.logf("watch %s: moved its box %s (now x=%g y=%g) and its gate box with it (now x=%g y=%g) and saved both",
			name, drift.Offset(st.DX, st.DY), moved.X, moved.Y, movedGate.X, movedGate.Y)
		s.setFlash(w, r, "drift-moved-gate", drift.Offset(st.DX, st.DY), "")
	} else {
		s.logf("watch %s: moved its box %s (now x=%g y=%g) and saved it", name, drift.Offset(st.DX, st.DY), moved.X, moved.Y)
		s.setFlash(w, r, "drift-moved", drift.Offset(st.DX, st.DY), "")
	}
	http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
}

// keepBox leaves the box where it is and has the watch take a new
// reference from its next frame: the new picture is the right one.
func (s *Server) keepBox(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.findWatch(name); !ok {
		s.noWatch(w, r)
		return
	}
	st, ok := s.sup.Drift.Status(name)
	if !ok || (st.State != drift.Moved && st.State != drift.Lost) {
		s.setFlash(w, r, "drift-gone", name, "")
		http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
		return
	}
	s.sup.Drift.Retake(name)
	s.logf("watch %s: its box stays where it is; it takes a new picture of the area around it", name)
	s.setFlash(w, r, "drift-kept", name, "")
	http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
}
