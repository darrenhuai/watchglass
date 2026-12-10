package hass

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// Every name that had a slug keeps it: the device and entity IDs in Home
// Assistant come from it, so a changed slug would move them.
func TestSlugKeepsTheSlugsNamesHad(t *testing.T) {
	cases := []struct{ name, want string }{
		{"printer-lcd", "printer-lcd"},
		{"Printer LCD #2", "printer-lcd-2"},
		{"lab/instrument", "lab-instrument"},
		{"  Weird   name ", "weird-name"},
		{"already_ok_123", "already_ok_123"},
		{"Boiler (main)", "boiler-main"},
		{"boiler main", "boiler-main"},
		{"Wasserzähler", "wasserz-hler"},
		{"Счётчик 1", "1"},
		{"électricité", "lectricit"},
		{"Ünïcödé Meter", "n-c-d-meter"},
		{"demo-printer", "demo-printer"},
		{"house meter", "house-meter"},
		{"_", "_"},
		{"-a-", "a"},
		{"A", "a"},
		{"2", "2"},
	}
	for _, c := range cases {
		if got := Slug(c.name); got != c.want {
			t.Errorf("Slug(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// A name with no a-z, 0-9, _ or - used to have no slug, and its watch
// never reached Home Assistant. It gets one now, the same on every start.
func TestSlugForNamesWithoutASCII(t *testing.T) {
	want := map[string]string{
		"Счётчик": "watch-ff73bc31",
		"счётчик": "watch-c461e540",
		"电表":      "watch-190c258a",
		"!!!":     "watch-2d53a722",
	}
	seen := map[string]string{}
	re := regexp.MustCompile(`^watch-[0-9a-f]{8}$`)
	for name, w := range want {
		got := Slug(name)
		if got != w || !re.MatchString(got) {
			t.Errorf("Slug(%q) = %q, want %q", name, got, w)
		}
		if other, ok := seen[got]; ok {
			t.Errorf("%q and %q share the slug %q", name, other, got)
		}
		seen[got] = name
	}
	for _, name := range []string{"", "   "} {
		if got := Slug(name); got != "" {
			t.Errorf("Slug(%q) = %q, want none", name, got)
		}
	}
}

// A watch named in Cyrillic or Chinese gets its device and entities, with
// its own name on the device, and its readings on its own state topic.
func TestSyncPublishesNonASCIIWatches(t *testing.T) {
	fc := &fakeClient{}
	var logs []string
	p := NewPublisher(fc, mqttCfg(), func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
	p.Sync([]config.Watch{testWatch("Счётчик"), testWatch("电表")})
	for name, slug := range map[string]string{"Счётчик": "watch-ff73bc31", "电表": "watch-190c258a"} {
		for _, e := range []struct{ component, object string }{
			{"sensor", "reading"}, {"binary_sensor", "health"}, {"binary_sensor", "motion"},
			{"camera", "snapshot"}, {"binary_sensor", "problem"},
		} {
			fc.find(t, "homeassistant/"+e.component+"/watchglass-"+slug+"/"+e.object+"/config")
		}
		var payload struct {
			StateTopic string `json:"state_topic"`
			UniqueID   string `json:"unique_id"`
			Device     struct {
				Name        string   `json:"name"`
				Identifiers []string `json:"identifiers"`
			} `json:"device"`
		}
		raw := fc.find(t, "homeassistant/sensor/watchglass-"+slug+"/reading/config").payload
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.StateTopic != "watchglass/"+slug+"/reading" || payload.UniqueID != "watchglass_"+slug+"_reading" ||
			payload.Device.Name != "watchglass "+name || len(payload.Device.Identifiers) != 1 || payload.Device.Identifiers[0] != "watchglass_"+slug {
			t.Errorf("%s: reading config = %s", name, raw)
		}
	}
	for _, l := range logs {
		if strings.Contains(l, "skipping") {
			t.Errorf("logged %q", l)
		}
	}
}

// Names that give one slug: the first keeps it, the later ones are listed
// with the watch that has it. Sync leaves out the same ones.
func TestSlugClashes(t *testing.T) {
	names := []string{"Boiler (main)", "Счётчик", "boiler main", "电表", "BOILER-MAIN", "printer"}
	got := SlugClashes(names)
	want := []SlugClash{
		{Name: "boiler main", Owner: "Boiler (main)", Slug: "boiler-main"},
		{Name: "BOILER-MAIN", Owner: "Boiler (main)", Slug: "boiler-main"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("SlugClashes = %+v, want %+v", got, want)
	}
	if got := SlugClashes([]string{"a", "b"}); len(got) != 0 {
		t.Errorf("SlugClashes(a, b) = %+v", got)
	}

	fc := &fakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	var ws []config.Watch
	for _, n := range names {
		ws = append(ws, testWatch(n))
	}
	p.Sync(ws)
	var nodes []string
	seen := map[string]bool{}
	for _, pb := range fc.pubs {
		if slug, ok := p.configNode(pb.topic); ok && pb.payload != "" && !seen[slug] {
			seen[slug] = true
			nodes = append(nodes, slug)
		}
	}
	if fmt.Sprint(nodes) != "[boiler-main watch-ff73bc31 watch-190c258a printer]" {
		t.Errorf("devices sent: %v", nodes)
	}
	raw := fc.find(t, "homeassistant/sensor/watchglass-boiler-main/reading/config").payload
	if !strings.Contains(raw, `"name":"watchglass Boiler (main)"`) {
		t.Errorf("boiler-main is not the first watch's: %s", raw)
	}
}
