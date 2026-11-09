package web

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// The page hides Max rise for a watch that isn't a counter, but the
// hidden field still posts. Unticking Counter, or moving the device class
// off energy, water, gas or volume, on a watch with a max_rise used to get
// the save refused over a field the user couldn't see. Now the save drops
// max_rise, as unit and counter are dropped for types that don't use
// them; a watch that stays a counter keeps it.
func TestNonCounterSaveDropsMaxRise(t *testing.T) {
	valueForm := func(deviceClass string, counter bool) url.Values {
		form := url.Values{
			"ttype": {"value"}, "engine": {"sevenseg"}, "confirm": {"3"}, "interval": {"5s"},
			"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"},
			"unit": {"kWh"}, "device_class": {deviceClass}, "counter_shown": {"1"}, "max_rise": {"5"},
		}
		if counter {
			form.Set("counter", "on")
		}
		return form
	}
	for _, c := range []struct {
		name      string
		setup     url.Values // the save that gives the watch its max_rise
		edit      url.Values // the save the page makes after the switch
		wantClass string
	}{
		{"device class energy to none, Counter unticked", valueForm("energy", false), valueForm("", false), ""},
		{"device class energy to power", valueForm("energy", false), valueForm("power", false), "power"},
		{"Counter unticked on a plain counter", valueForm("", true), valueForm("", false), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newMeterServer(t)
			if c.setup.Get("unit") == "kWh" && c.setup.Get("device_class") == "" {
				c.setup.Set("unit", "pulses") // kWh is energy's unit
				c.edit.Set("unit", "pulses")
			}
			if c.edit.Get("device_class") == "power" {
				c.edit.Set("unit", "W")
			}
			resp, body := postForm(t, s.Handler(), "/watch/meter/save", c.setup)
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("setup save: %d %s", resp.StatusCode, body)
			}
			if w, _ := s.findWatch("meter"); !w.IsCounter() || w.MaxRise != 5 {
				t.Fatalf("setup left %+v, want a counter with max_rise 5", w)
			}
			resp, body = postForm(t, s.Handler(), "/watch/meter/save", c.edit)
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("the save after the switch was refused: %d %s", resp.StatusCode, body)
			}
			w, _ := s.findWatch("meter")
			if w.IsCounter() || w.Counter || w.MaxRise != 0 || w.DeviceClass != c.wantClass {
				t.Errorf("saved %+v, want no counter, no max_rise, device class %q", w, c.wantClass)
			}
		})
	}
	// A counter keeps its max_rise through a save that changes nothing.
	s, _ := newMeterServer(t)
	for i := 0; i < 2; i++ {
		if resp, body := postForm(t, s.Handler(), "/watch/meter/save", valueForm("energy", false)); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("save %d: %d %s", i, resp.StatusCode, body)
		}
	}
	if w, _ := s.findWatch("meter"); !w.IsCounter() || w.MaxRise != 5 {
		t.Errorf("a counter lost its max_rise: %+v", w)
	}
	// Hand-written YAML keeps the strict check.
	c := &config.Config{Watches: []config.Watch{{Name: "a", Source: "http://x", Region: config.Region{W: 1, H: 1},
		Trigger: config.Trigger{Type: "value"}, MaxRise: 5}}}
	if err := c.Validate(); err == nil {
		t.Error("max_rise without a counter in the file must still be refused")
	}
}
