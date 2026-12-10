package web

import (
	"html"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/hass"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// A config.yaml as v0.1.12 wrote it, with two watches whose names give
// Home Assistant one ID (boiler-main) and one named in Cyrillic.
const clashingConfig = `mqtt:
  broker: tcp://127.0.0.1:1883
watches:
  - name: Boiler (main)
    source: http://unused.invalid/a.jpg
    interval: 5s
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: pixel_change, threshold: 10}
  - name: boiler main
    source: http://unused.invalid/b.jpg
    interval: 5s
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: pixel_change, threshold: 10}
  - name: Счётчик
    source: http://unused.invalid/c.jpg
    interval: 5s
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: numeric, op: gt, threshold: 100}
`

// serverFromYAML loads raw as config.yaml, as watchglass does at start,
// and serves it.
func serverFromYAML(t *testing.T, raw string) (*Server, string) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("a v0.1.12 config.yaml no longer loads: %v", err)
	}
	engines := ocr.Engines{Tesseract: fakeDetailed{}}
	reg := state.New(5)
	sup := supervisor.New(nil, reg, engines, func(string, ...any) {})
	sup.NewSource = func(w config.Watch) (source.Source, error) { return &fakeSource{img: testImage()}, nil }
	t.Cleanup(sup.StopAll)
	s, err := New(cfgPath, cfg, sup, reg, engines, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	s.NewSource = sup.NewSource
	s.MQTTStatus = func() (string, error) { return hass.StateConnected, nil }
	return s, cfgPath
}

// The config still loads and every watch runs; the one Home Assistant
// doesn't get says so on its page, with what to do, and the Home
// Assistant line says so on every page, amber, though the broker is fine.
func TestSkippedWatchShownOnItsPageAndTheHALine(t *testing.T) {
	s, _ := serverFromYAML(t, clashingConfig)
	for _, w := range s.Watches() {
		if err := s.sup.Start(s.RunCtx, w); err != nil {
			t.Fatalf("start %s: %v", w.Name, err)
		}
	}
	if got := s.sup.Running(); len(got) != 3 {
		t.Errorf("running %v, want all three watches", got)
	}
	h := s.Handler()

	resp, body := get(t, h, "/watch/boiler%20main")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, want := range []string{
		`<div id="ha-skip" class="drift-warn" role="note"><p class="drift-text">Home Assistant doesn't get this watch. Its name gives the same ID, <span class="mono">boiler-main</span>, as the watch <a href="/watch/Boiler%20%28main%29">Boiler (main)</a>, which comes first in config.yaml and keeps it. ` + haIDRule + ` To send this one, give it a name whose ID differs, for example with a Latin word or another number: change it in config.yaml and restart watchglass, or create it again under that name.</p></div>`,
		`<span class="legend-note">not sent: <a href="#ha-skip">another watch has this watch's ID</a></span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("skipped watch's page lacks %s", want)
		}
	}
	for _, name := range []string{"Boiler%20%28main%29", "%D0%A1%D1%87%D1%91%D1%82%D1%87%D0%B8%D0%BA"} {
		_, body := get(t, h, "/watch/"+name)
		if strings.Contains(body, `id="ha-skip"`) || strings.Contains(body, "not sent:") {
			t.Errorf("%s: a watch Home Assistant gets shows the warning", name)
		}
	}

	const line = `Home Assistant:</span> connected. It doesn&#39;t get the watch &#34;boiler main&#34;, whose name gives the same ID as &#34;Boiler (main)&#34;. Rename it.</span>`
	for _, path := range []string{"/", "/ha-status", "/watch/Boiler%20%28main%29"} {
		_, body := get(t, h, path)
		if !strings.Contains(body, line) || !strings.Contains(body, `class="ha-status is-connected is-warn"`) || strings.Contains(body, `<span class="led led-green" aria-hidden="true"></span><span class="ha-status-text">`) {
			t.Errorf("%s: Home Assistant line doesn't warn; body:\n%s", path, body)
		}
	}

	// With another watchglass's shared name as well, both are said.
	s.MQTTStatus = func() (string, error) {
		return hass.StateConnected, &hass.NameClash{Text: `Another watchglass (base_topic "wgb") also has a watch named "Счётчик". Home Assistant shows them as one device. Rename the watch on one of them.`}
	}
	_, body = get(t, h, "/ha-status")
	if !strings.Contains(body, `Rename the watch on one of them. It doesn&#39;t get the watch &#34;boiler main&#34;`) {
		t.Errorf("both warnings: %s", body)
	}

	// Without an mqtt: block nothing is sent anywhere, so nothing is said.
	s.mu.Lock()
	s.cfg.MQTT = nil
	s.mu.Unlock()
	_, body = get(t, h, "/watch/boiler%20main")
	if strings.Contains(body, `id="ha-skip"`) {
		t.Error("warning shown without an mqtt: block")
	}
}

// Saving the watch that is left out still works: only Create refuses a
// name, so a config.yaml that has such a pair keeps working as it did.
func TestSkippedWatchStillSaves(t *testing.T) {
	s, cfgPath := serverFromYAML(t, clashingConfig)
	resp, body := postForm(t, s.Handler(), "/watch/boiler%20main/save", url.Values{
		"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"},
		"ttype": {"pixel_change"}, "tthreshold": {"20"}, "confirm": {"1"}, "cooldown": {"0s"}, "interval": {"5s"},
	})
	if resp.StatusCode != 303 {
		t.Fatalf("save: status %d, body: %s", resp.StatusCode, body)
	}
	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Watches) != 3 || got.Watches[1].Name != "boiler main" || got.Watches[1].Trigger.Threshold != 20 {
		t.Errorf("after save: %+v", got.Watches)
	}
}

// Create refuses a name Home Assistant can't tell apart from a watch's
// that is already there, while an mqtt: block is set, and takes any
// other, including one in Cyrillic.
func TestCreateRefusesANameWithATakenHAID(t *testing.T) {
	s, cfgPath := serverFromYAML(t, clashingConfig)
	h := s.Handler()
	for _, name := range []string{"BOILER-MAIN", "boiler_main ", "Boiler: main"} {
		resp, body := postForm(t, h, "/watch/new", url.Values{"name": {name}, "source": {"http://cam/snap.jpg"}})
		want := `Home Assistant can&#39;t tell this name apart from the watch &#34;Boiler (main)&#34;: both give the ID boiler-main. ` + html.EscapeString(haIDRule) + ` Pick a name whose ID differs, for example with a Latin word or another number.`
		if strings.TrimSpace(name) == "boiler_main" {
			// "_" is kept in a slug: boiler_main is its own ID.
			if resp.StatusCode != 303 {
				t.Errorf("%q: status %d, want it created", name, resp.StatusCode)
			}
			continue
		}
		if resp.StatusCode != 400 || !strings.Contains(body, want) {
			t.Errorf("%q: status %d, want 400 with %q", name, resp.StatusCode, want)
		}
	}
	resp, body := postForm(t, h, "/watch/new", url.Values{"name": {"Wasserzähler"}, "source": {"http://cam/snap.jpg"}})
	if resp.StatusCode != 303 {
		t.Errorf("Wasserzähler: status %d, body %s", resp.StatusCode, body)
	}
	resp, body = postForm(t, h, "/watch/new", url.Values{"name": {"电表"}, "source": {"http://cam/snap.jpg"}})
	if resp.StatusCode != 303 {
		t.Errorf("电表: status %d, body %s", resp.StatusCode, body)
	}
	resp, body = postForm(t, h, "/watch/new", url.Values{"name": {"Счётчик!"}, "source": {"http://cam/snap.jpg"}})
	if resp.StatusCode != 303 {
		t.Errorf("Счётчик!: status %d, body %s; it has its own ID", resp.StatusCode, body)
	}
	got, _ := config.Load(cfgPath)
	if len(got.Watches) != 7 {
		t.Errorf("watches = %d, want 7", len(got.Watches))
	}

	// No mqtt: block: the names only have to differ.
	s2, _ := newTestServer(t)
	resp, body = postForm(t, s2.Handler(), "/watch/new", url.Values{"name": {"Printer"}, "source": {"http://cam/snap.jpg"}})
	if resp.StatusCode != 303 {
		t.Errorf("Printer beside printer without mqtt: status %d, body %s", resp.StatusCode, body)
	}
}

// Котёл 1 and Бойлер 1 both give the ID 1: the Cyrillic is dropped and only
// the number is kept. An ID like that looks arbitrary, so the refusal and
// the skipped watch's note say how the ID is made, and that a Latin word or
// another number makes it differ.
func TestNumberedNamesInAnotherScriptExplainTheID(t *testing.T) {
	const raw = `mqtt:
  broker: tcp://127.0.0.1:1883
watches:
  - name: Котёл 1
    source: http://unused.invalid/a.jpg
    interval: 5s
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: pixel_change, threshold: 10}
  - name: Бойлер 1
    source: http://unused.invalid/b.jpg
    interval: 5s
    region: {x: 0, y: 0, w: 1, h: 1}
    trigger: {type: pixel_change, threshold: 10}
`
	s, cfgPath := serverFromYAML(t, raw)
	h := s.Handler()
	_, body := get(t, h, "/watch/"+url.PathEscape("Бойлер 1"))
	for _, want := range []string{
		`Its name gives the same ID, <span class="mono">1</span>, as the watch`,
		haIDRule,
		"for example with a Latin word or another number",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Бойлер 1's page lacks %q", want)
		}
	}
	resp, body := postForm(t, h, "/watch/new", url.Values{"name": {"Газ 1"}, "source": {"http://cam/snap.jpg"}})
	want := `Home Assistant can&#39;t tell this name apart from the watch &#34;Котёл 1&#34;: both give the ID 1. ` + html.EscapeString(haIDRule)
	if resp.StatusCode != 400 || !strings.Contains(body, want) {
		t.Errorf("Газ 1: status %d, want 400 with %q", resp.StatusCode, want)
	}
	// What the message suggests works: another number, or a Latin word.
	for _, name := range []string{"Газ 2", "Газ gas 1"} {
		if resp, body := postForm(t, h, "/watch/new", url.Values{"name": {name}, "source": {"http://cam/snap.jpg"}}); resp.StatusCode != 303 {
			t.Errorf("%s: status %d, body %s", name, resp.StatusCode, body)
		}
	}
	if got, _ := config.Load(cfgPath); len(got.Watches) != 4 {
		t.Errorf("watches = %d, want 4", len(got.Watches))
	}
}

// haIDRule is how hass.Slug works: lower case, a-z 0-9 _ - kept, one dash
// for each run of anything else (and none at the ends).
func TestHAIDRuleMatchesSlug(t *testing.T) {
	for name, want := range map[string]string{
		"Boiler (main)": "boiler-main",
		"boiler main":   "boiler-main",
		"boilermain":    "boilermain",
		"boiler_main":   "boiler_main",
		"Котёл 1":       "1",
		"A--b  (c)":     "a--b-c",
	} {
		if got := hass.Slug(name); got != want {
			t.Errorf("Slug(%q) = %q, want %q", name, got, want)
		}
	}
}
