package web

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
)

// Test reads a gate on the value's engine with the value's Letters
// setting, as the running watch does (supervisor.gateEngine). On the
// boiler sample, a lettered gate ^E4$ opens for both. Test used to read
// the gate without letters, said "closed" on ?4, and steered the user to
// a pattern on '?' that made the running watch skip every frame.
func TestTestReadsALetteredGateLikeTheRunner(t *testing.T) {
	img := recipeSample(t, "boiler-seven-segment-fault.jpg")
	boiler := config.Region{X: 0.3875, Y: 0.3111, W: 0.225, H: 0.3111}
	f := func(v float64) string { return fmt.Sprint(v) }
	// The gate engine left as the value's, and spelled out as the same
	// engine: both are the value's engine, letters included.
	for _, gateEngine := range []string{"", "sevenseg"} {
		t.Run("gate_engine="+gateEngine, func(t *testing.T) {
			s, _ := newTestServerWith(t, ocr.Engines{SevenSeg: ocr.NewSevenSeg()})
			s.NewSource = func(config.Watch) (source.Source, error) { return &fakeSource{img: img}, nil }
			form := url.Values{"x": {f(boiler.X)}, "y": {f(boiler.Y)}, "w": {f(boiler.W)}, "h": {f(boiler.H)},
				"engine": {"sevenseg"}, "letters": {"on"}, "ttype": {"ocr_match"}, "pattern": {`^E[0-9]+$`}, "confirm": {"1"}, "cooldown": {"0s"},
				"gate_shown": {"1"}, "gate_on": {"on"}, "gate_pattern": {`^E4$`}, "gate_engine": {gateEngine},
				"gx": {f(boiler.X)}, "gy": {f(boiler.Y)}, "gw": {f(boiler.W)}, "gh": {f(boiler.H)}}
			resp, body := postForm(t, s.Handler(), "/watch/printer/test", form)
			if resp.StatusCode != 200 {
				t.Fatalf("status %d: %s", resp.StatusCode, body)
			}
			testOpen := strings.Contains(body, `<strong class="gate-state">Gate open.</strong>`)
			if !strings.Contains(body, `The gate box read <span class="mono gate-read">E4</span>`) {
				i := strings.Index(body, "The gate box read")
				if i < 0 {
					i = 0
				}
				t.Errorf("Test didn't read the gate as E4: %s", body[i:min(len(body), i+160)])
			}

			w := config.Watch{Name: "w", Source: "unused", Engine: "sevenseg", Letters: true, Region: boiler,
				Trigger: config.Trigger{Type: "ocr_match", Pattern: `^E[0-9]+$`, Confirm: 1},
				Gate:    &config.Gate{Region: boiler, Pattern: `^E4$`, Engine: gateEngine}}
			eng, err := ocr.Engines{}.ForWatch(w.Engine, w.Letters)
			if err != nil {
				t.Fatal(err)
			}
			r, err := runner.New(w, &fakeSource{img: img}, eng, nil, nil, t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			gs := r.Gate()
			if !gs.Open {
				t.Errorf("the running watch has the gate closed (saw %q); the fixture is wrong", gs.Saw)
			}
			if testOpen != gs.Open {
				t.Errorf("Test says the gate is open=%v, the running watch has it open=%v on the same frame and settings", testOpen, gs.Open)
			}
		})
	}
	// Letters off in the form: the gate reads ?4 for both, and Test says
	// so, which is still what the running watch would do.
	s, _ := newTestServerWith(t, ocr.Engines{SevenSeg: ocr.NewSevenSeg()})
	s.NewSource = func(config.Watch) (source.Source, error) { return &fakeSource{img: img}, nil }
	form := url.Values{"x": {f(boiler.X)}, "y": {f(boiler.Y)}, "w": {f(boiler.W)}, "h": {f(boiler.H)},
		"engine": {"sevenseg"}, "ttype": {"ocr_match"}, "pattern": {`^E[0-9]+$`}, "confirm": {"1"}, "cooldown": {"0s"},
		"gate_shown": {"1"}, "gate_on": {"on"}, "gate_pattern": {`^E4$`}, "gate_engine": {""},
		"gx": {f(boiler.X)}, "gy": {f(boiler.Y)}, "gw": {f(boiler.W)}, "gh": {f(boiler.H)}}
	_, body := postForm(t, s.Handler(), "/watch/printer/test", form)
	if !strings.Contains(body, `<strong class="gate-state">Gate closed.</strong>`) {
		t.Errorf("with letters off the gate box reads ?4 and the gate is closed:\n%s", body)
	}
}
