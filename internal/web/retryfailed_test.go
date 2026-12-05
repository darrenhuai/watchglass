package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// A rapidocr watch saved while watchglass checks for rapidocr again (its
// restart fails: rapidocr hasn't answered yet) starts with what was saved
// when the check finds rapidocr, not with its settings from start-up. The
// list the retry used was only updated by a save whose restart worked.
func TestRetryFailedStartsWhatWasSaved(t *testing.T) {
	s, cfgPath := newTestServerWith(t, ocr.Engines{})
	old := config.Watch{Name: "printer", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(5 * time.Second),
		Region: config.Region{W: 1, H: 1}, Engine: "rapidocr", Trigger: config.Trigger{Type: "ocr_match", Pattern: "OLD", Confirm: 1}}
	s.sup.Stop("printer")
	s.mu.Lock()
	s.cfg.Watches = []config.Watch{old}
	err := config.Save(cfgPath, s.cfg)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var started []string
	s.sup.NewSource = func(w config.Watch) (source.Source, error) {
		mu.Lock()
		started = append(started, w.Trigger.Pattern)
		mu.Unlock()
		return &fakeSource{img: testImage()}, nil
	}
	s.sup.SetRapidOCR(nil, supervisor.ErrRapidOCRChecking)
	if err := s.sup.Start(context.Background(), old); !errors.Is(err, supervisor.ErrRapidOCRChecking) {
		t.Fatalf("start = %v, want it waiting for the check", err)
	}

	form := saveForm("")
	form.Set("ttype", "ocr_match")
	form.Set("engine", "rapidocr")
	form.Set("pattern", "NEW")
	resp, body := postForm(t, s.Handler(), "/watch/printer/save", form)
	if resp.StatusCode != 500 || !strings.Contains(body, "Saved, but the watch didn") {
		t.Fatalf("save: status %d, want the restart to fail while rapidocr is checked; body:\n%s", resp.StatusCode, body)
	}
	if w, _ := s.findWatch("printer"); w.Trigger.Pattern != "NEW" {
		t.Fatalf("saved pattern %q, want NEW", w.Trigger.Pattern)
	}

	s.sup.SetRapidOCR(fakeRapid{}, nil)
	if n := s.RetryFailed(context.Background(), supervisor.ErrRapidOCRChecking); n != 1 {
		t.Fatalf("RetryFailed started %d, want 1", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(started) == 0 || started[len(started)-1] != "NEW" {
		t.Errorf("the watch started with patterns %q, want the saved NEW last", started)
	}
}
