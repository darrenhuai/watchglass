package supervisor

import (
	"context"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
)

// M2: each watch's Report reaches OnReport with the watch's name (the Home
// Assistant publisher's hook), and Report serves the last one to the web
// UI. A gate that never opens is no clean reading, so a watch with
// stale_after is Waiting at first.
func TestReportReachesOnReport(t *testing.T) {
	s := New(nil, state.New(5), ocr.Engines{}, func(string, ...any) {})
	s.NewSource = func(w config.Watch) (source.Source, error) { return &fakeSource{img: fixtureImage(t)}, nil }
	ch := make(chan runner.Report, 64)
	s.OnReport = func(watch string, rp runner.Report) {
		if watch == "meter" {
			select {
			case ch <- rp:
			default:
			}
		}
	}
	w := testWatch("meter")
	w.Interval = config.Duration(time.Second)
	w.StaleAfter = config.Duration(time.Hour)
	w.Engine = "sevenseg"
	w.Trigger = config.Trigger{Type: "value", Confirm: 1}
	w.Gate = &config.Gate{Region: config.Region{X: 0, Y: 0, W: 1, H: 1}, Pattern: `^1\.8\.0$`}
	if _, ok := s.Report("meter"); ok {
		t.Error("a Report for a watch that isn't running")
	}
	if err := s.Start(context.Background(), w); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.StopAll()
	select {
	case rp := <-ch:
		if !rp.Waiting || rp.Stale || rp.Down || rp.Problem {
			t.Errorf("first Report = %+v, want waiting", rp)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("OnReport never heard the watch")
	}
	if rp, ok := s.Report("meter"); !ok || !rp.Waiting {
		t.Errorf("Report = %+v, %v", rp, ok)
	}
}
