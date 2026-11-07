package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// A gated energy counter, as the meter recipe sets one up, with comments
// the save has to keep.
const gatedMoveConfig = `# the meter cupboard
watches:
  - name: meter # import total
    source: http://cam.invalid/snap.jpg
    interval: 2s
    engine: sevenseg
    region: {x: 0.31, y: 0.35, w: 0.56, h: 0.22}
    gate:
      # the register code beside the total
      region: {x: 0.15, y: 0.35, w: 0.15, h: 0.12}
      pattern: '^1\.?8\.?0$'
    unit: kWh
    device_class: energy
    max_rise: 5
    trigger:
      type: value
      confirm: 2
`

func newGatedMoveServer(t *testing.T) (*Server, string) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(gatedMoveConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	engines := ocr.Engines{Tesseract: fakeDetailed{}, SevenSeg: ocr.NewSevenSeg()}
	reg := state.New(5)
	sup := supervisor.New(nil, reg, engines, t.Logf)
	sup.NewSource = func(w config.Watch) (source.Source, error) { return stillSource{}, nil }
	t.Cleanup(sup.StopAll)
	s, err := New(cfgPath, cfg, sup, reg, engines, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(context.Background(), cfg.Watches[0]); err != nil {
		t.Fatal(err)
	}
	return s, cfgPath
}

// "Move the box with it" on a gated watch moves the gate box by the same
// offset as the value box, in memory and in config.yaml. It used to move
// the value box alone, so the gate box clipped the code, the gate never
// opened again and the counter stopped.
func TestMoveTheBoxMovesTheGateWithIt(t *testing.T) {
	s, cfgPath := newGatedMoveServer(t)
	before, _ := s.findWatch("meter")
	s.sup.Drift.Set("meter", movedStatus) // 16 px right, 8 px up, on 640x480
	resp, body := postForm(t, s.Handler(), "/watch/meter/move-box", url.Values{"dx": {"16"}, "dy": {"-8"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d; body: %s", resp.StatusCode, body)
	}
	wantValue := config.Region{X: 0.335, Y: 0.3333, W: 0.56, H: 0.22}
	wantGate := config.Region{X: 0.175, Y: 0.3333, W: 0.15, H: 0.12}
	w, _ := s.findWatch("meter")
	if w.Region != wantValue {
		t.Errorf("value box = %+v, want %+v", w.Region, wantValue)
	}
	if w.Gate == nil || w.Gate.Region != wantGate {
		t.Errorf("gate box = %+v, want %+v (moved with the value box)", w.Gate, wantGate)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if g := reloaded.Watches[0].Gate; g == nil || g.Region != wantGate {
		t.Errorf("config.yaml gate = %+v, want %+v", g, wantGate)
	}
	if reloaded.Watches[0].Region != wantValue {
		t.Errorf("config.yaml value box = %+v, want %+v", reloaded.Watches[0].Region, wantValue)
	}
	raw, _ := os.ReadFile(cfgPath)
	for _, want := range []string{"# the meter cupboard", "# import total", "# the register code beside the total"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("config lacks %q:\n%s", want, raw)
		}
	}
	// The gate pointer is shared with the config the running watch had:
	// the move is a copy, so the pre-move snapshot is as it was.
	if before.Gate.Region != (config.Region{X: 0.15, Y: 0.35, W: 0.15, H: 0.12}) {
		t.Errorf("the pre-move watch's gate changed under it: %+v", before.Gate.Region)
	}
	if got := s.sup.Running(); len(got) != 1 {
		t.Errorf("running = %v, want the watch restarted", got)
	}
	_, page := getWithCookies(t, s.Handler(), "/watch/meter", resp.Cookies())
	if !strings.Contains(page, "Moved the box and its gate box 16 px right and 8 px up, saved both to config.yaml and restarted the watch.") {
		t.Errorf("the flash doesn't say both boxes moved:\n%s", page)
	}
}

// A save that fails moves nothing: the page says the watch keeps running
// as it was, and the gate the running watch shares must not have moved
// in memory either.
func TestMoveTheBoxFailedSaveMovesNothing(t *testing.T) {
	s, cfgPath := newGatedMoveServer(t)
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfgPath, 0o700); err != nil { // Save can't write a folder
		t.Fatal(err)
	}
	s.sup.Drift.Set("meter", movedStatus)
	resp, body := postForm(t, s.Handler(), "/watch/meter/move-box", url.Values{"dx": {"16"}, "dy": {"-8"}})
	if resp.StatusCode == http.StatusSeeOther || !strings.Contains(body, "the box wasn&#39;t moved and the watch keeps running as it was") {
		t.Fatalf("status = %d; body: %s", resp.StatusCode, body)
	}
	w, _ := s.findWatch("meter")
	if w.Region != (config.Region{X: 0.31, Y: 0.35, W: 0.56, H: 0.22}) {
		t.Errorf("value box moved in memory: %+v", w.Region)
	}
	if w.Gate.Region != (config.Region{X: 0.15, Y: 0.35, W: 0.15, H: 0.12}) {
		t.Errorf("gate box moved in memory although the save failed: %+v", w.Gate.Region)
	}
	// The log line and the page keep the offset only when something moved.
	if st, _ := s.sup.Drift.Status("meter"); st.State != drift.Moved {
		t.Errorf("board = %+v, want still moved", st)
	}
}
