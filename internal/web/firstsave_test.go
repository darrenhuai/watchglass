package web

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/state"
)

// valueForm is the detail form saved as a seven-segment value watch, the
// way the page posts it: the hidden Cooldown field still carries the
// Create default.
func valueForm() url.Values {
	return url.Values{
		"ttype": {"value"}, "engine": {"sevenseg"}, "confirm": {"3"}, "interval": {"5s"}, "cooldown": {"5m0s"},
		"x": {"0.1"}, "y": {"0.2"}, "w": {"0.5"}, "h": {"0.3"},
		"unit": {"kWh"}, "device_class": {"energy"}, "counter_shown": {"1"}, "counter": {"on"},
	}
}

// createNew creates a watch named name from the index page, as a
// newcomer does, and stops it so the test decides what it has read.
func createNew(t *testing.T, s *Server, name string) {
	t.Helper()
	resp, body := postForm(t, s.Handler(), "/watch/new", url.Values{"name": {name}, "source": {"http://cam2.invalid/snap.jpg"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop(name)
}

// A new watch runs as the Create default, a whole-frame pixel_change,
// until it is set up. Its first save as a value watch starts fresh: the
// "% changed" readings of the default are dropped, so history.csv starts
// with the watch's own readings.
func TestFirstSaveThatChangesTheTypeDropsTheDefaultsReadings(t *testing.T) {
	s, store := newMeterServer(t)
	createNew(t, s, "house")
	base := time.Now().Add(-time.Minute)
	for i := 0; i < 4; i++ {
		if err := store.Record("house", base.Add(time.Duration(i)*time.Second), "96.6% changed", true); err != nil {
			t.Fatal(err)
		}
	}
	s.reg.Add("house", state.Sample{TS: base, Reading: "96.6% changed", Fired: true})
	resp, body := postForm(t, s.Handler(), "/watch/house/save", valueForm())
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop("house")
	rows, err := store.LastN("house", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if strings.HasSuffix(r.Reading, "% changed") {
			t.Fatalf("the default's readings are still under the value watch: %+v", rows)
		}
	}
	if recent := s.reg.Recent("house"); len(recent) != 0 && strings.HasSuffix(recent[len(recent)-1].Reading, "% changed") {
		t.Errorf("the Live panel still has the default's readings: %+v", recent)
	}
}

// A value watch never fires, so its save writes no cooldown, not even the
// 5m a new watch was created with.
func TestValueWatchSavesNoCooldown(t *testing.T) {
	s, _ := newMeterServer(t)
	createNew(t, s, "house")
	if resp, body := postForm(t, s.Handler(), "/watch/house/save", valueForm()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	w, _ := s.findWatch("house")
	if w.Trigger.Type != "value" || w.Trigger.Cooldown != 0 {
		t.Errorf("saved trigger %+v, want a value watch with no cooldown", w.Trigger)
	}
	raw, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "cooldown") {
		t.Errorf("config.yaml has a cooldown for the value watch:\n%s", raw)
	}
}

// What isn't the first save of a new watch keeps its readings: a watch
// already set up that changes its type, and a new watch whose first save
// keeps the type it was created with (the box drawn, the threshold set).
func TestOtherSavesKeepTheReadings(t *testing.T) {
	s, store := newMeterServer(t)
	at := time.Now().Add(-time.Minute)
	keep := func(name, reading string) {
		t.Helper()
		if err := store.Record(name, at, reading, false); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(name, reading string) {
		t.Helper()
		s.sup.Stop(name)
		rows, err := store.LastN(name, 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Reading == reading {
				return
			}
		}
		t.Errorf("%s: the reading %q was dropped: %+v", name, reading, rows)
	}

	keep("meter", "1234.5")
	form := valueForm()
	form.Set("ttype", "numeric")
	form.Set("op", "gt")
	form.Set("tthreshold", "5")
	if resp, body := postForm(t, s.Handler(), "/watch/meter/save", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	kept("meter", "1234.5")

	createNew(t, s, "door")
	keep("door", "3.0% changed")
	form = url.Values{"ttype": {"pixel_change"}, "tthreshold": {"10"}, "cooldown": {"5m0s"}, "confirm": {"3"}, "interval": {"5s"},
		"x": {"0.1"}, "y": {"0.2"}, "w": {"0.5"}, "h": {"0.3"}}
	if resp, body := postForm(t, s.Handler(), "/watch/door/save", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	kept("door", "3.0% changed")
	if w, _ := s.findWatch("door"); w.Trigger.Cooldown != config.Duration(5*time.Minute) {
		t.Errorf("a pixel_change watch lost its cooldown: %+v", w.Trigger)
	}
}

// Before its first save, a new watch's Live panel says it isn't set up
// yet instead of FIRED: the default compares the whole picture, so it
// "fires" on anything. After the save it reads as usual.
func TestLiveSaysNotSetUpYetBeforeTheFirstSave(t *testing.T) {
	s, _ := newMeterServer(t)
	createNew(t, s, "house")
	s.reg.Add("house", state.Sample{TS: time.Now(), Reading: "96.6% changed", Fired: true})
	_, live := get(t, s.Handler(), "/watch/house/live")
	if !strings.Contains(live, "Not set up yet") {
		t.Errorf("the Live panel of a new watch doesn't say it isn't set up yet:\n%s", live)
	}
	for _, wrong := range []string{"tag-fired", `data-fired="true"`, "led-amber", "readout-value mono fired"} {
		if strings.Contains(live, wrong) {
			t.Errorf("the Live panel of a new watch shows a fire (%s):\n%s", wrong, live)
		}
	}
	form := url.Values{"ttype": {"pixel_change"}, "tthreshold": {"10"}, "cooldown": {"5m0s"}, "confirm": {"3"}, "interval": {"5s"},
		"x": {"0.1"}, "y": {"0.2"}, "w": {"0.5"}, "h": {"0.3"}}
	if resp, body := postForm(t, s.Handler(), "/watch/house/save", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop("house")
	s.reg.Add("house", state.Sample{TS: time.Now(), Reading: "12.0% changed", Fired: true})
	_, live = get(t, s.Handler(), "/watch/house/live")
	if strings.Contains(live, "Not set up yet") || !strings.Contains(live, "tag-fired") {
		t.Errorf("after its first save the watch still reads as not set up:\n%s", live)
	}
}

// wholeFrameForm is the detail form of a watch as Create made it, saved
// with nothing changed.
func wholeFrameForm() url.Values {
	return url.Values{"ttype": {"pixel_change"}, "tthreshold": {"25"}, "cooldown": {"5m0s"}, "confirm": {"3"}, "interval": {"5s"},
		"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}}
}

// The first save ends "not set up yet", even a save that keeps Create's
// whole-frame pixel_change: the user chose it, so its fires are shown
// and the panel says nothing about saving it.
func TestASavedWholeFrameWatchIsSetUp(t *testing.T) {
	s, _ := newMeterServer(t)
	createNew(t, s, "yard")
	if resp, body := postForm(t, s.Handler(), "/watch/yard/save", wholeFrameForm()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop("yard")
	if w, _ := s.findWatch("yard"); !notSetUp(w) {
		t.Fatalf("the save changed the watch: %+v", w)
	}
	s.reg.Add("yard", state.Sample{TS: time.Now(), Reading: "40.0% changed", Fired: true})
	_, live := get(t, s.Handler(), "/watch/yard/live")
	if strings.Contains(live, "Not set up yet") {
		t.Errorf("a saved watch still says it isn't set up:\n%s", live)
	}
	if !strings.Contains(live, "tag-fired") {
		t.Errorf("a saved whole-frame watch hides its fire:\n%s", live)
	}
}

// A whole-frame pixel_change watch written by hand in config.yaml, the
// way a v0.1.12 user publishing to Home Assistant may have it, is set
// up: its fires are shown, and saving it as another type keeps its
// readings.
func TestAHandWrittenWholeFrameWatchIsSetUp(t *testing.T) {
	s, store := newMeterServer(t)
	hand := config.Watch{Name: "garage", Source: "http://cam3.invalid/snap.jpg", Interval: config.Duration(5 * time.Second),
		Region: wholeFrame, Trigger: config.Trigger{Type: "pixel_change", Threshold: 25, Cooldown: config.Duration(5 * time.Minute)}}
	if err := s.mutateConfig(func(c *config.Config) error {
		c.Watches = append(c.Watches, hand)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w, _ := s.findWatch("garage")
	if !notSetUp(w) {
		t.Fatalf("the hand-written watch isn't Create's config: %+v", w)
	}
	at := time.Now().Add(-time.Minute)
	if err := store.Record("garage", at, "31.0% changed", true); err != nil {
		t.Fatal(err)
	}
	s.reg.Add("garage", state.Sample{TS: at, Reading: "31.0% changed", Fired: true})
	_, live := get(t, s.Handler(), "/watch/garage/live")
	if strings.Contains(live, "Not set up yet") || !strings.Contains(live, "tag-fired") {
		t.Errorf("a hand-written whole-frame watch reads as not set up:\n%s", live)
	}
	if resp, body := postForm(t, s.Handler(), "/watch/garage/save", valueForm()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop("garage")
	rows, err := store.LastN("garage", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || rows[len(rows)-1].Reading != "31.0% changed" {
		t.Errorf("saving a hand-written watch as another type dropped its readings: %+v", rows)
	}
}

// Before its first save, a new watch's Live panel says only that it isn't
// set up yet: not that it has no notification URLs, nor anything about
// its box, which it doesn't have. After the save the notes come back.
func TestNotSetUpPanelLeavesOutTheOtherNotes(t *testing.T) {
	s, _ := newMeterServer(t)
	createNew(t, s, "house")
	s.reg.Add("house", state.Sample{TS: time.Now(), Reading: "96.6% changed", Fired: true})
	_, live := get(t, s.Handler(), "/watch/house/live")
	if !strings.Contains(live, "Not set up yet") {
		t.Fatalf("the Live panel of a new watch doesn't say it isn't set up yet:\n%s", live)
	}
	for _, note := range []string{"delivery-none", "drift-note"} {
		if strings.Contains(live, note) {
			t.Errorf("the not-set-up panel also shows %s:\n%s", note, live)
		}
	}
	if resp, body := postForm(t, s.Handler(), "/watch/house/save", wholeFrameForm()); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	s.sup.Stop("house")
	_, live = get(t, s.Handler(), "/watch/house/live")
	if !strings.Contains(live, "delivery-none") {
		t.Errorf("after the save the panel doesn't say there are no notification URLs:\n%s", live)
	}
}
