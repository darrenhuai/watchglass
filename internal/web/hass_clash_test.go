package web

import (
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/hass"
)

// gap G4: another watchglass with a watch of the same name shares its Home
// Assistant device with this one. The broker connection is fine, so the
// line still says connected, and the warning follows it.
func TestTopbarShowsWatchNameClash(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()
	s.cfg.MQTT = &config.MQTT{Broker: "tcp://127.0.0.1:18884"}
	warning := `Another watchglass (base_topic "wgb") also has a watch named "house-meter". Home Assistant shows them as one device. Rename the watch on one of them.`
	s.MQTTStatus = func() (string, error) { return hass.StateConnected, &hass.NameClash{Text: warning} }
	for _, path := range []string{"/", "/ha-status"} {
		_, body := get(t, h, path)
		for _, want := range []string{
			`class="ha-status is-connected"`,
			`led-green`,
			`Home Assistant:</span> connected. Another watchglass (base_topic &#34;wgb&#34;) also has a watch named &#34;house-meter&#34;. Home Assistant shows them as one device. Rename the watch on one of them.</span>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %s; body:\n%s", path, want, body)
			}
		}
	}
}
