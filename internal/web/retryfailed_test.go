package web

import (
	"context"
	"errors"
	"fmt"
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
	if resp.StatusCode != 500 || !strings.Contains(body, "<h1>Saved, but the watch waits for rapidocr</h1>") {
		t.Fatalf("save: status %d, want the restart to wait while rapidocr is checked; body:\n%s", resp.StatusCode, body)
	}
	// The page says one thing: the watch starts when rapidocr answers. It
	// doesn't also say it stays stopped until the next save.
	for _, want := range []string{"but printer isn&#39;t running yet.", "starts the watch if it answers"} {
		if !strings.Contains(body, want) {
			t.Errorf("save page lacks %q; body:\n%s", want, body)
		}
	}
	if strings.Contains(body, "save again") || strings.Contains(body, "didn&#39;t restart") {
		t.Errorf("save page says the watch waits for a save as well as for rapidocr; body:\n%s", body)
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

// A watch whose restart failed stays stopped until the next save, except
// one waiting for rapidocr's second check, which starts when rapidocr
// answers: the save and moved-box pages say which.
func TestNotRestarted(t *testing.T) {
	for _, c := range []struct {
		err          error
		title, stays string
	}{
		{fmt.Errorf("watch %q %w", "text", supervisor.ErrRapidOCRChecking), "waits for rapidocr", "text isn't running yet."},
		{fmt.Errorf("watch %q: gate: %w", "text", supervisor.ErrRapidOCRChecking), "waits for rapidocr", "text isn't running yet."},
		{fmt.Errorf("watch %q %w", "text", supervisor.ErrRapidOCRSlow), "didn't restart", "text is stopped until you fix this and save again."},
		{fmt.Errorf("watch %q: %w", "text", ocr.ErrNoRapidOCR), "didn't restart", "text is stopped until you fix this and save again."},
	} {
		title, stays := notRestarted("text", c.err)
		if title != c.title || stays != c.stays {
			t.Errorf("notRestarted(%v) = %q, %q; want %q, %q", c.err, title, stays, c.title, c.stays)
		}
	}
}
