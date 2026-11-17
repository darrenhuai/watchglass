package web

import (
	"errors"
	"net/http"
	"net/url"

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
	// as one device. The LED is amber rather than green, and the warning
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
