package web

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/source"
)

// sleepySource is a camera that takes d to answer every grab.
type sleepySource struct {
	d   time.Duration
	img image.Image
}

func (s sleepySource) Grab(ctx context.Context) (image.Image, error) {
	select {
	case <-time.After(s.d):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.img, nil
}

// A watch whose polls take longer than its interval says so on the Live
// panel, from the runner through the supervisor; stopped, it doesn't.
func TestLiveSaysPollsAreSlow(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()
	slow := `<p class="slow-status">Polls take `
	if _, body := get(t, h, "/watch/printer/live"); strings.Contains(body, "slow-status") {
		t.Fatalf("a watch that isn't polling is slow; body:\n%s", body)
	}

	// Each grab takes 120 ms, the interval is 40 ms: every poll is slow
	// whatever the machine's load.
	s.mu.Lock()
	s.cfg.Watches[0].Interval = config.Duration(40 * time.Millisecond)
	s.mu.Unlock()
	s.sup.NewSource = func(w config.Watch) (source.Source, error) {
		return sleepySource{d: 120 * time.Millisecond, img: testImage()}, nil
	}
	wc, _ := s.findWatch("printer")
	if err := s.sup.Start(context.Background(), wc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.sup.Stop("printer") })
	var body string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, body = get(t, h, "/watch/printer/live"); strings.Contains(body, slow) {
			break
		}
	}
	if !strings.Contains(body, slow) || !strings.Contains(body, "s, longer than the 0.04 s interval; readings are later than the interval says.</p>") {
		t.Fatalf("no slow-poll line after 5 slow polls; body:\n%s", body)
	}
	if !strings.Contains(s.reg.Slow("printer"), "polls take ") {
		t.Fatalf("registry: %q", s.reg.Slow("printer"))
	}

	// Stopped: the warning goes with the run.
	s.sup.Stop("printer")
	if _, body = get(t, h, "/watch/printer/live"); strings.Contains(body, "slow-status") || s.reg.Slow("printer") != "" {
		t.Fatalf("a stopped watch still says its polls are slow; body:\n%s", body)
	}
	// And a warning left in the registry isn't shown for a stopped watch.
	s.reg.SetSlow("printer", "polls take 3.4 s, longer than the 2 s interval; readings are later than the interval says")
	if _, body = get(t, h, "/watch/printer/live"); strings.Contains(body, "slow-status") {
		t.Fatalf("a stopped watch shows a slow-poll warning; body:\n%s", body)
	}
}
