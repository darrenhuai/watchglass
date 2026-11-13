package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/state"
)

// M2.2: the detail form has a Stale after row like the other durations,
// hidden for pixel_change; a save takes it, refuses one that isn't a
// duration or is shorter than Interval on the field, drops it for
// pixel_change and keeps it when a client never showed the row.
func TestStaleAfterFormRow(t *testing.T) {
	s, _ := newMeterServer(t)
	_, body := get(t, s.Handler(), "/watch/meter")
	for _, want := range []string{
		`<div class="field-row" id="row-staleafter">`,
		`<label for="f-staleafter">Stale after</label>`,
		`name="stale_after" value="" placeholder="off"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page missing %q", want)
		}
	}
	form := func(stale string) url.Values {
		f := url.Values{"ttype": {"value"}, "engine": {"sevenseg"}, "confirm": {"3"}, "interval": {"30s"},
			"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}, "unit": {"kWh"}, "device_class": {"energy"}, "counter_shown": {"1"}}
		if stale != "-" {
			f.Set("stale_after", stale)
		}
		return f
	}
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", form("15m")); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("meter"); time.Duration(w.StaleAfter) != 15*time.Minute {
		t.Fatalf("saved stale_after %v, want 15m", w.StaleAfter)
	}
	if _, body := get(t, s.Handler(), "/watch/meter"); !strings.Contains(body, `name="stale_after" value="15m"`) {
		t.Error("the form doesn't show the saved 15m")
	}
	// A client that never showed the row keeps it.
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", form("-")); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save without the row: %d %s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("meter"); time.Duration(w.StaleAfter) != 15*time.Minute {
		t.Errorf("a save without the row changed stale_after to %v", w.StaleAfter)
	}
	for _, c := range []struct{ in, want string }{
		{"soon", `Stale after &#34;soon&#34; isn&#39;t a duration. Use for example 15m, or leave it empty to keep the last value.`},
		{"10s", `Stale after can&#39;t be shorter than Interval. Leave it empty to keep the last value.`},
	} {
		resp, body := postForm(t, s.Handler(), "/watch/meter/save", form(c.in))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, c.want) || !strings.Contains(body, `id="err-stale-after"`) {
			t.Errorf("stale_after %q: %d, want 400 with %q on the field:\n%s", c.in, resp.StatusCode, c.want, body)
		}
	}
	if w, _ := s.findWatch("meter"); time.Duration(w.StaleAfter) != 15*time.Minute {
		t.Errorf("a refused save changed stale_after to %v", w.StaleAfter)
	}
	// Shorter than Max interval: polls slow down to that while the display
	// is dark, so it is refused on the field too.
	f := form("5m")
	f.Set("max_interval", "10m")
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", f); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, `Stale after can&#39;t be shorter than Max interval: polling slows down to that while the display stays dark.`) ||
		!strings.Contains(body, `id="err-stale-after"`) {
		t.Errorf("stale_after under max_interval: %d:\n%s", resp.StatusCode, body)
	}
	// Switching to pixel_change disables the hidden row (app.js), so the
	// browser sends no stale_after at all: the save still drops the 15m
	// instead of keeping it and refusing it for pixel_change.
	f = form("-")
	f.Set("ttype", "pixel_change")
	f.Set("tthreshold", "20")
	for _, k := range []string{"unit", "device_class", "engine"} {
		f.Del(k)
	}
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", f); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("pixel_change save without the field: %d %s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("meter"); w.StaleAfter != 0 || w.Trigger.Type != "pixel_change" {
		t.Errorf("pixel_change without the field saved %+v", w)
	}
	if _, body := get(t, s.Handler(), "/watch/meter"); !strings.Contains(body, `id="row-staleafter" hidden>`) || !strings.Contains(body, `spellcheck="false" disabled aria-describedby="stale-help"`) {
		t.Error("the row isn't hidden and disabled for pixel_change")
	}
	f = form("15m")
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", f); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("back to value: %d %s", resp.StatusCode, body)
	}
	// Empty turns it off.
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", form("")); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("meter"); w.StaleAfter != 0 {
		t.Errorf("empty saved %v, want off", w.StaleAfter)
	}
	// pixel_change: hidden, and dropped on save.
	f = form("15m")
	f.Set("ttype", "pixel_change")
	f.Set("tthreshold", "20")
	for _, k := range []string{"unit", "device_class", "engine"} {
		f.Del(k)
	}
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", f); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("pixel_change save: %d %s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("meter"); w.StaleAfter != 0 || w.Trigger.Type != "pixel_change" {
		t.Errorf("pixel_change saved %+v", w)
	}
	if _, body := get(t, s.Handler(), "/watch/meter"); !strings.Contains(body, `id="row-staleafter" hidden>`) {
		t.Error("the row isn't hidden for pixel_change")
	}
}

// M2.2: while the reading is stale, Live and the watch list say how long
// there has been no reading; otherwise they say nothing about it.
func TestLiveAndListSayNoReading(t *testing.T) {
	s, _ := newMeterServer(t)
	s.mu.Lock()
	s.cfg.Watches[0].StaleAfter = config.Duration(2 * time.Minute)
	s.mu.Unlock()
	rp := runner.Report{}
	s.reportOf = func(string) (runner.Report, bool) { return rp, true }
	wc, _ := s.findWatch("meter")
	if err := s.sup.Start(context.Background(), wc); err != nil {
		t.Fatal(err)
	}
	s.reg.Add("meter", state.Sample{TS: time.Now(), Reading: "", PNG: []byte("png")})
	if _, body := get(t, s.Handler(), "/watch/meter/live"); strings.Contains(body, "No reading for") {
		t.Errorf("fresh watch says no reading:\n%s", body)
	}
	rp = runner.Report{Stale: true, Problem: true, LastClean: time.Now().Add(-12*time.Minute - 5*time.Second)}
	// Without an mqtt: block nothing goes to Home Assistant, so Live
	// doesn't speak of it.
	_, body := get(t, s.Handler(), "/watch/meter/live")
	if !strings.Contains(body, `<span>No reading for 12 min.</span>`) {
		t.Errorf("live panel without mqtt:\n%s", body)
	}
	s.mu.Lock()
	s.cfg.MQTT = &config.MQTT{Broker: "tcp://broker:1883"}
	s.mu.Unlock()
	_, body = get(t, s.Handler(), "/watch/meter/live")
	if !strings.Contains(body, `<span>No reading for 12 min. Home Assistant shows the value as unavailable until the display reads again; watchglass keeps the last one.</span>`) {
		t.Errorf("live panel:\n%s", body)
	}
	_, index := get(t, s.Handler(), "/")
	if !strings.Contains(index, `>no reading for 12 min</span>`) {
		t.Errorf("watch list:\n%s", index)
	}
}

// The Stale after hint only speaks of Home Assistant as what happens now
// when watchglass publishes to it (config.yaml had an mqtt: block at
// start, like the Home Assistant fieldset says); without one it says what
// the watch itself shows.
func TestStaleAfterHintFollowsMQTT(t *testing.T) {
	s, _ := newMeterServer(t)
	hint := func() string {
		_, body := get(t, s.Handler(), "/watch/meter")
		i := strings.Index(body, `<p id="stale-help" class="field-hint">`)
		if i < 0 {
			t.Fatal("no Stale after hint")
		}
		j := strings.Index(body[i:], "</p>")
		return body[i : i+j]
	}
	if h := hint(); strings.Contains(h, "Home Assistant shows") || !strings.Contains(h, "the watch page and the list say how long there has been none") ||
		!strings.Contains(h, "has an mqtt: block. Blank = off.") {
		t.Errorf("hint without mqtt: %s", h)
	}
	s.MQTTStatus = func() (string, error) { return "connected", nil } // watchglass publishes
	if h := hint(); !strings.Contains(h, "Home Assistant shows the value as unavailable until the next one. Blank = keep the last value.") {
		t.Errorf("hint with mqtt: %s", h)
	}
}
