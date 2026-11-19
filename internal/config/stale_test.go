package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// M2.2: stale_after is an optional duration on a watch. Left out it is
// off, as every config before it; set, it must be at least twice the
// interval, and a pixel_change watch, which reads nothing, can't have it.
func TestStaleAfterParsing(t *testing.T) {
	load := func(t *testing.T, typ, extra string) (*Config, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		trig := "      type: value\n"
		if typ == "pixel_change" {
			trig = "      type: pixel_change\n      threshold: 20\n"
		}
		src := "watches:\n  - name: pump\n    source: http://cam/snap.jpg\n    interval: 30s\n" + extra +
			"    region: {x: 0.1, y: 0.1, w: 0.5, h: 0.2}\n    engine: sevenseg\n    trigger:\n" + trig
		if typ == "pixel_change" {
			src = strings.Replace(src, "    engine: sevenseg\n", "", 1)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	cfg, err := load(t, "value", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Watches[0].StaleAfter != 0 {
		t.Errorf("left out: stale_after = %v, want off", cfg.Watches[0].StaleAfter)
	}
	cfg, err = load(t, "value", "    stale_after: 10m\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(cfg.Watches[0].StaleAfter); got != 10*time.Minute {
		t.Errorf("stale_after = %v, want 10m", got)
	}
	for _, c := range []struct{ typ, extra, want string }{
		{"pixel_change", "    stale_after: 10m\n", "stale_after only applies to watches that read text or digits, not pixel_change"},
		{"value", "    stale_after: 10s\n", "stale_after (10s) must be at least twice interval (30s)"},
		// At one interval, a single '?' between clean readings would make
		// the value unavailable and bring it back, all day long.
		{"value", "    stale_after: 30s\n", "stale_after (30s) must be at least twice interval (30s)"},
		{"value", "    stale_after: 59s\n", "stale_after (59s) must be at least twice interval (30s)"},
		{"value", "    stale_after: -1m\n", "stale_after must be a duration like 10m"},
		{"value", "    stale_after: soon\n", "soon"},
		// Polls slow down to max_interval while the reading doesn't
		// change, and stale_after is checked at each poll: one '?' at a
		// slowed poll must not make the value unavailable either.
		{"value", "    max_interval: 10m\n    stale_after: 5m\n", "stale_after (5m) must be at least max_interval plus interval (10m30s)"},
		{"value", "    max_interval: 10m\n    stale_after: 10m\n", "stale_after (10m) must be at least max_interval plus interval (10m30s)"},
		{"value", "    max_interval: 10m\n    stale_after: 10m29s\n", "must be at least max_interval plus interval"},
	} {
		if _, err := load(t, c.typ, c.extra); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s with %q: err %v, want %q", c.typ, strings.TrimSpace(c.extra), err, c.want)
		}
	}
	if _, err := load(t, "value", "    max_interval: 10m\n    stale_after: 10m30s\n"); err != nil {
		t.Errorf("stale_after max_interval plus interval: %v", err)
	}
	if _, err := load(t, "value", "    stale_after: 1m\n"); err != nil {
		t.Errorf("stale_after twice interval: %v", err)
	}
	// A counter with max_rise never slows down to max_interval, so twice
	// interval is enough there; without max_rise it backs off like any
	// other watch.
	if _, err := load(t, "value", "    counter: true\n    max_rise: 5\n    max_interval: 10m\n    stale_after: 1m\n"); err != nil {
		t.Errorf("a counter with max_rise and max_interval: %v", err)
	}
	if _, err := load(t, "value", "    counter: true\n    max_interval: 10m\n    stale_after: 1m\n"); err == nil || !strings.Contains(err.Error(), "must be at least max_interval plus interval") {
		t.Errorf("a counter without max_rise backs off, so the floor holds: err %v", err)
	}
	// Every other type takes it.
	for _, tr := range []Trigger{{Type: "ocr_match", Pattern: "E"}, {Type: "ocr_changed"}, {Type: "numeric", Op: "gt", Threshold: 1}} {
		w := Watch{Name: "w", Source: "http://cam/snap", Region: Region{W: 1, H: 1}, Interval: Duration(time.Minute), StaleAfter: Duration(time.Hour), Trigger: tr}
		c := &Config{Watches: []Watch{w}}
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", tr.Type, err)
		}
	}
}

// M2.2: a save keeps the comments around stale_after, and a save that
// sets it on a watch that had none writes it once, after health_after.
func TestStaleAfterSaveKeepsComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	src := `# pump panel in the boiler room
watches:
  - name: pump
    source: http://cam/snap.jpg # the hallway camera
    interval: 30s
    # the panel sleeps after 10 minutes, so give it a while
    stale_after: 15m # then Home Assistant shows unavailable
    region: {x: 0.1, y: 0.1, w: 0.5, h: 0.2}
    engine: sevenseg
    trigger:
      type: value
  - name: boiler
    source: http://cam/snap.jpg
    interval: 30s
    health_after: 4 # four failed grabs
    region: {x: 0.1, y: 0.1, w: 0.5, h: 0.2}
    engine: sevenseg
    trigger:
      type: value
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Watches[0].StaleAfter = Duration(20 * time.Minute)
	cfg.Watches[1].StaleAfter = Duration(5 * time.Minute)
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	after := string(raw)
	for _, want := range []string{
		"# pump panel in the boiler room",
		"source: http://cam/snap.jpg # the hallway camera",
		"    # the panel sleeps after 10 minutes, so give it a while\n    stale_after: 20m # then Home Assistant shows unavailable\n",
		"    health_after: 4 # four failed grabs\n    stale_after: 5m\n",
	} {
		if !strings.Contains(after, want) {
			t.Errorf("after the save, missing %q:\n%s", want, after)
		}
	}
	if strings.Count(after, "stale_after") != 2 {
		t.Errorf("stale_after written %d times:\n%s", strings.Count(after, "stale_after"), after)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(got.Watches[0].StaleAfter) != 20*time.Minute || time.Duration(got.Watches[1].StaleAfter) != 5*time.Minute {
		t.Errorf("reloaded: %v %v", got.Watches[0].StaleAfter, got.Watches[1].StaleAfter)
	}
}
