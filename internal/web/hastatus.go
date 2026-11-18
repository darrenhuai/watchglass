package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/darrenhuai/watchglass/internal/hass"
)

// haView is the topbar's Home Assistant line: whether watchglass is
// connected to the MQTT broker, and if not, why. It is shown only when
// config.yaml has an mqtt: block.
type haView struct {
	Show bool
	// State is "connected", "connecting" or "down".
	State string
	// Warn: connected, but a watch name is shared with another watchglass
	// on the same broker (hass.NameClash), so Home Assistant shows the two
	// as one device, or a watch isn't sent at all because its name gives
	// the same ID as an earlier watch's (hass.SlugClashes). The LED is
	// amber rather than green, and the warning
	// in Text full strength, so it isn't read as all well.
	Warn bool
	// Text follows "Home Assistant: ".
	Text string
	// Title is the tooltip: the broker, and the raw error when down.
	Title string
	// Base is the request's link prefix, for the line's data-src.
	Base string
}

// haStatus reads MQTTStatus fresh on every call: the topbar is rendered
// on every page and polled by topbar.js. base is the page's link prefix.
func (s *Server) haStatus(base string) haView {
	if s.MQTTStatus == nil {
		return haView{Base: base}
	}
	broker := ""
	s.mu.Lock()
	if s.cfg.MQTT != nil {
		broker = s.cfg.MQTT.Broker
		if u, err := url.Parse(broker); err == nil {
			broker = u.Redacted()
		}
	}
	skipped := s.haSkippedLocked()
	s.mu.Unlock()
	state, err := s.MQTTStatus()
	v := haView{Show: true, Title: "MQTT broker " + broker, Base: base}
	switch {
	case state == "connected":
		v.State, v.Text = "connected", "connected"
		if err != nil { // a warning, such as another watchglass with a watch of the same name
			v.Text += ". " + err.Error()
			var clash *hass.NameClash
			v.Warn = errors.As(err, &clash)
		}
		// A watch whose name gives the same ID as an earlier one's isn't
		// sent at all; the connection being fine says nothing about that.
		if text := skippedText(skipped); text != "" {
			if !strings.HasSuffix(v.Text, ".") {
				v.Text += "."
			}
			v.Text += " " + text
			v.Warn = true
		}
	case state == "connecting" && err == nil:
		v.State, v.Text = "connecting", "connecting…"
	case state == hass.StateHAOffline:
		// The broker is fine and nothing in config.yaml is wrong: Home
		// Assistant said it went away (a restart, an update). Retrying the
		// broker and restarting watchglass both miss the point.
		v.State, v.Text = "down", "not connected"
		if err != nil {
			v.Text += ": " + err.Error()
		}
		v.Title += " is connected, but Home Assistant said it went offline. watchglass sends its devices again when Home Assistant is back."
	default:
		v.State, v.Text = "down", "not connected"
		if err != nil {
			v.Text += ": " + err.Error()
			var d interface{ Detail() string }
			if errors.As(err, &d) && d.Detail() != "" && d.Detail() != err.Error() {
				v.Title += ": " + d.Detail()
			}
		}
		v.Title += ". Retrying every few seconds; changes to the mqtt: block in " + s.configFile() + " need a restart."
	}
	return v
}

// haStatusFragment serves the topbar line alone, for topbar.js to poll:
// the broker going away or coming back shows without a reload.
func (s *Server) haStatusFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "haStatus", s.haStatus(s.base(r)))
}

// haSkippedLocked is the watches Home Assistant doesn't get because a
// watch before them in config.yaml has a name that gives the same ID
// (hass.SlugClashes: "Boiler (main)" and "boiler main" are both
// boiler-main). None without an mqtt: block. s.mu must be held.
func (s *Server) haSkippedLocked() []hass.SlugClash {
	if s.cfg.MQTT == nil {
		return nil
	}
	names := make([]string, len(s.cfg.Watches))
	for i, w := range s.cfg.Watches {
		names[i] = w.Name
	}
	return hass.SlugClashes(names)
}

// haSkipFor is the clash that keeps the named watch out of Home
// Assistant, or nil.
func (s *Server) haSkipFor(name string) *hass.SlugClash {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.haSkippedLocked() {
		if c.Name == name {
			return &c
		}
	}
	return nil
}

// slugTaken is the watch whose name gives the same Home Assistant ID as
// name, when config.yaml has an mqtt: block: Create refuses that name,
// since Home Assistant would never get the new watch.
func (s *Server) slugTaken(name string) (owner, slug string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.MQTT == nil {
		return "", "", false
	}
	slug = hass.Slug(name)
	for _, w := range s.cfg.Watches {
		if hass.Slug(w.Name) == slug {
			return w.Name, slug, true
		}
	}
	return "", "", false
}

// skippedText is the Home Assistant line's sentence about the watches it
// doesn't get, or "".
func skippedText(skipped []hass.SlugClash) string {
	switch len(skipped) {
	case 0:
		return ""
	case 1:
		c := skipped[0]
		return fmt.Sprintf("It doesn't get the watch %q, whose name gives the same ID as %q. Rename it.", c.Name, c.Owner)
	}
	names := make([]string, len(skipped))
	for i, c := range skipped {
		names[i] = fmt.Sprintf("%q", c.Name)
	}
	return "It doesn't get the watches " + joinAnd(names) + ", whose names give the same ID as an earlier watch's. Rename them."
}

// joinAnd joins words as "a", "a and b" or "a, b and c".
func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
