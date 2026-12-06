package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
	"github.com/darrenhuai/watchglass/internal/web"
)

// syncBuffer is a log sink the test can read while run writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var readyRe = regexp.MustCompile(`http://127\.0\.0\.1:\d+`)

// A watch whose engine isn't on this machine doesn't start, and its page
// says what to install; watchglass itself starts, with every other watch.
// It used to refuse to start at all.
func TestBootGoesOnWithoutAWatchsEngine(t *testing.T) {
	dir := t.TempDir()
	cfg := `watches:
  - name: good
    source: demo:sevenseg
    interval: 1s
    engine: sevenseg
    region: {x: 0.14, y: 0.14, w: 0.72, h: 0.72}
    trigger: {type: value, confirm: 1}
  - name: text
    source: demo:printer
    interval: 1s
    engine: tesseract
    region: {x: 0.1, y: 0.1, w: 0.8, h: 0.3}
    trigger: {type: ocr_match, pattern: COMPLETE, confirm: 1}
  - name: rapid
    source: demo:printer
    interval: 1s
    engine: rapidocr
    region: {x: 0.1, y: 0.1, w: 0.8, h: 0.3}
    trigger: {type: ocr_match, pattern: COMPLETE, confirm: 1}
`
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	log.SetOutput(logs)
	defer log.SetOutput(os.Stderr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	orig := runContext
	runContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	defer func() { runContext = orig }()

	done := make(chan error, 1)
	go func() {
		done <- run(options{configPath: p, dbPath: filepath.Join(dir, "w.db"), listen: "127.0.0.1:0", tempDir: dir,
			tesseract: filepath.Join(dir, "no-tesseract.exe"), python: filepath.Join(dir, "no-python.exe")})
	}()
	var base string
	for deadline := time.Now().Add(2 * time.Minute); base == ""; {
		select {
		case err := <-done:
			t.Fatalf("watchglass stopped at start: %v\n%s", err, logs)
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("never ready:\n%s", logs)
		}
		base = readyRe.FindString(logs.String())
	}
	get := func(path string) string {
		t.Helper()
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	// It names tesseract as the watch's own choice (engine: tesseract) and
	// offers only the engine that is there: rapidocr is missing too.
	if page := get("/watch/text"); !strings.Contains(page, "This watch reads with tesseract, and tesseract isn&#39;t installed.") ||
		!strings.Contains(page, "or switch Engine to sevenseg.") || strings.Contains(page, "sevenseg or rapidocr") {
		t.Errorf("the text watch's page doesn't say tesseract isn't installed, worded for the watch")
	}
	if page := get("/watch/rapid"); !strings.Contains(page, "no Python with the rapidocr package was found") {
		t.Errorf("the rapid watch's page doesn't say rapidocr isn't installed")
	}
	if page := get("/watch/good"); strings.Contains(page, "isn&#39;t installed") {
		t.Errorf("the good watch's page says an engine isn't installed")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("run = %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("run didn't stop")
	}
	// Each reason once in the log, naming the watch once.
	out := logs.String()
	for _, want := range []string{`ERROR: watch "text" failed to start: needs OCR but tesseract wasn't found`,
		`ERROR: watch "rapid" failed to start: needs the rapidocr engine`} {
		if n := strings.Count(out, want); n != 1 {
			t.Errorf("%d log lines say %q, want 1:\n%s", n, want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "failed to start") && (strings.Count(line, `"text"`) > 1 || strings.Count(line, `"rapid"`) > 1) {
			t.Errorf("the log line names the watch twice: %s", line)
		}
	}
	// The config is fine: the line says what to install, not to fix it.
	if strings.Contains(out, "fix its config") {
		t.Errorf("a missing engine is logged as a config to fix:\n%s", out)
	}
	if strings.Contains(out, `ERROR: watch "good"`) {
		t.Errorf("the good watch didn't start:\n%s", out)
	}
}

// A check for rapidocr that runs out of time doesn't call it missing: the
// watches that read with it wait and say so, the check runs again, and
// what it finds decides. Found, they start; out of time again or missing,
// they say that instead.
func TestRapidOCRIsCheckedAgain(t *testing.T) {
	rapidWatch := config.Watch{Name: "rapid", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(time.Second),
		Region: config.Region{W: 1, H: 1}, Engine: "rapidocr", Trigger: config.Trigger{Type: "ocr_match", Pattern: "x", Confirm: 1}}
	gated := config.Watch{Name: "gated", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(time.Second),
		Region: config.Region{W: 1, H: 1}, Engine: "sevenseg", Trigger: config.Trigger{Type: "value", Confirm: 1},
		Gate: &config.Gate{Region: config.Region{W: 1, H: 1}, Pattern: "x", Engine: "rapidocr"}}
	other := gated
	other.Name, other.Gate = "other", nil
	watches := []config.Watch{rapidWatch, gated, other}

	for _, c := range []struct {
		name   string
		check  func(context.Context) (*ocr.RapidOCR, error)
		runs   bool
		reason string // StartReason's start, when it doesn't run
		cause  error
	}{
		{"found", func(context.Context) (*ocr.RapidOCR, error) { return ocr.NewRapidOCR("python3"), nil }, true, "", nil},
		{"out of time again", func(context.Context) (*ocr.RapidOCR, error) {
			return nil, &probeTimedOut{errors.New("no Python with the rapidocr package (python3: probe timed out (context deadline exceeded))")}
		}, false, "rapidocr didn't answer in time, at start-up or when watchglass checked again", supervisor.ErrRapidOCRSlow},
		{"missing", func(context.Context) (*ocr.RapidOCR, error) {
			return nil, errors.New("no Python with the rapidocr package (python3: probe failed: ModuleNotFoundError)")
		}, false, "no Python with the rapidocr package was found", ocr.ErrNoRapidOCR},
	} {
		t.Run(c.name, func(t *testing.T) {
			sup := supervisor.New(nil, state.New(5), ocr.Engines{SevenSeg: ocr.NewSevenSeg()}, t.Logf)
			sup.NewSource = func(w config.Watch) (source.Source, error) { return fakeStartSource{}, nil }
			defer sup.StopAll()
			sup.SetRapidOCR(nil, supervisor.ErrRapidOCRChecking)
			for _, w := range watches {
				err := sup.Start(context.Background(), w)
				if w.Name == "other" {
					if err != nil {
						t.Fatalf("other: %v", err)
					}
					continue
				}
				if !errors.Is(err, supervisor.ErrRapidOCRChecking) {
					t.Fatalf("%s: start = %v, want it waiting for the check", w.Name, err)
				}
				if got := web.StartReason(err); !strings.Contains(got, "rapidocr didn't answer in time when watchglass started. watchglass is checking again") {
					t.Errorf("%s: reason %q", w.Name, got)
				}
			}
			var webEngine ocr.Engine
			recheckRapidOCR(context.Background(), c.check, func(e ocr.Engine, why error) {
				sup.SetRapidOCR(e, why)
				if e != nil {
					webEngine = e
				}
			}, func() int {
				return sup.RetryFailed(context.Background(), watches, supervisor.ErrRapidOCRChecking)
			}, t.Logf)
			running := strings.Join(sup.Running(), ",")
			if c.runs {
				if running != "gated,other,rapid" || webEngine == nil {
					t.Errorf("running %s, web engine %v; want all three and the engine", running, webEngine)
				}
				return
			}
			if running != "other" {
				t.Errorf("running %s, want only other", running)
			}
			for _, name := range []string{"rapid", "gated"} {
				f, ok := sup.StartFailure(name)
				if !ok || !errors.Is(f.Err, c.cause) || !strings.Contains(web.StartReason(f.Err), c.reason) {
					t.Errorf("%s: failure %v (%q); want %v with %q", name, f.Err, web.StartReason(f.Err), c.cause, c.reason)
				}
			}
		})
	}

	// Stopping before the check ends changes nothing.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recheckRapidOCR(ctx, func(context.Context) (*ocr.RapidOCR, error) { return nil, ctx.Err() },
		func(ocr.Engine, error) { t.Error("found called after the stop") }, func() int { t.Error("retry after the stop"); return 0 }, t.Logf)
}

// The start-up check running out of time says so, and isn't "not
// installed".
func TestFindEnginesSaysTheCheckRanOutOfTime(t *testing.T) {
	slow := func(string) (*ocr.RapidOCR, error) {
		return nil, &probeTimedOut{errors.New("no Python with the rapidocr package (python3: probe timed out (context deadline exceeded))")}
	}
	e, line, isSlow := findEngines("", "", func(string) (string, error) { return "/usr/bin/tesseract", nil }, slow)
	if !isSlow || e.RapidOCR != nil {
		t.Errorf("slow %v, engine %v", isSlow, e.RapidOCR)
	}
	if want := "rapidocr=didn't answer within 15s, checking again in the background"; !strings.HasSuffix(line, want) {
		t.Errorf("line %q, want it to end %q", line, want)
	}
	_, line, isSlow = findEngines("/opt/py", "", func(string) (string, error) { return "/usr/bin/tesseract", nil }, slow)
	if !isSlow || !strings.Contains(line, "checking again in the background (no Python with the rapidocr package (python3: probe timed out") {
		t.Errorf("with -python: slow %v, line %q", isSlow, line)
	}
	_, _, isSlow = findEngines("", "", func(string) (string, error) { return "/usr/bin/tesseract", nil },
		func(string) (*ocr.RapidOCR, error) { return nil, errors.New("no Python with the rapidocr package") })
	if isSlow {
		t.Error("a missing rapidocr reads as a slow one")
	}
}
