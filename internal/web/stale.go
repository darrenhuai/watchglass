package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/runner"
)

// stale_after on the pages (config/stale.go, runner/report.go): the form's
// Stale after row (staleFromForm), and what Live and the watch list say
// while a watch has had no clean reading for that long (staleFor).

func init() {
	fieldAnchors["stale_after"] = "f-staleafter"
	durationPhrase["stale_after"] = "Use for example 15m, or leave it empty to keep the last value."
	configFieldErrors = append(configFieldErrors,
		struct{ needle, field, msg string }{"must be at least twice interval", "stale_after", "Stale after must be at least twice Interval, so one unreadable frame doesn't make the value unavailable. Leave it empty to keep the last value."},
		struct{ needle, field, msg string }{"must be at least max_interval", "stale_after", "Stale after must be at least Max interval plus Interval: polling slows down to Max interval while the reading doesn't change, and one unreadable frame shouldn't make the value unavailable. Leave it empty to keep the last value."},
		struct{ needle, field, msg string }{"stale_after must be a duration", "stale_after", "Stale after can't be negative. Leave it empty to keep the last value."},
		struct{ needle, field, msg string }{"stale_after only applies", "stale_after", "pixel_change reads no value, so it can't go stale. Leave Stale after empty."},
	)
}

// staleFromForm reads the Stale after row. Empty or 0 is off; a
// pixel_change watch has none, whatever was sent (app.js hides and
// disables the row, so the field isn't sent at all). A client that never
// showed the row (curl, a page from before it) keeps base's. A value that
// doesn't parse keeps base's alongside its error.
func staleFromForm(r *http.Request, base config.Watch, ttype string, fail func(field, msg string)) config.Duration {
	if ttype == "pixel_change" {
		return 0
	}
	if !r.Form.Has("stale_after") {
		return base.StaleAfter
	}
	v := strings.TrimSpace(r.FormValue("stale_after"))
	if v == "" || v == "0" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		fail("stale_after", fmt.Sprintf("Stale after %q isn't a duration. %s", v, durationPhrase["stale_after"]))
		return base.StaleAfter
	}
	return config.Duration(d)
}

// staleView is what Live and the watch list say about a stale watch.
type staleView struct {
	// Label is the list's tag, "no reading for 12 min"; Text the sentence
	// Live shows.
	Label string
	Text  string
}

// staleFor is the watch's staleView while its reading is stale, nil
// otherwise.
func (s *Server) staleFor(wc config.Watch) *staleView {
	if wc.StaleAfter == 0 {
		return nil
	}
	get := s.reportOf
	if get == nil {
		if s.sup == nil {
			return nil
		}
		get = s.sup.Report
	}
	rp, ok := get(wc.Name)
	if !ok || !rp.Stale {
		return nil
	}
	s.mu.Lock()
	ha := s.cfg.MQTT != nil
	s.mu.Unlock()
	return newStaleView(rp, time.Now(), ha)
}

// newStaleView says how long there has been no reading, and, when
// watchglass publishes to Home Assistant (ha: config has an mqtt: block),
// what Home Assistant shows meanwhile.
func newStaleView(rp runner.Report, now time.Time, ha bool) *staleView {
	d := now.Sub(rp.LastClean)
	if d < 0 {
		d = 0
	}
	span := runner.ForText(d)
	v := &staleView{
		Label: "no reading for " + span,
		Text:  "No reading for " + span + ".",
	}
	if g := rp.StaleGateReason(); g != "" {
		// Home Assistant is told the spell as the gate's ("gate closed 3
		// min"): the list and Live say it the same way.
		v.Label = g
		v.Text = "No reading for " + span + ": the gate has been closed most of that time."
	}
	if ha {
		v.Text += " Home Assistant shows the value as unavailable until the display reads again; watchglass keeps the last one."
	}
	return v
}
