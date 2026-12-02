package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/notify"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// startSecrets are passwords and tokens the failing watches below hold.
// None may show on a page or in Home Assistant's reason.
var startSecrets = []string{"kettle-hat-91", "hallway-cam-pw", "X1Y2Z3"}

// failingWatches is a watch that can't start for a real reason of each
// kind, with the reason the pages give.
func failingWatches() map[string]struct {
	w      config.Watch
	reason string
} {
	base := config.Watch{Name: "printer", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(1e9),
		Region: config.Region{W: 1, H: 1}, Engine: "sevenseg", Trigger: config.Trigger{Type: "numeric", Op: "gt", Threshold: 1, Confirm: 1}}
	line, matrix, engine, gate, src, header := base, base, base, base, base, base
	line.Notify = []string{"generic+http://127.0.0.1:1/kettle-hat-91?template=json", "ntfy://admin:kettle-hat-91@ntfy.sh/"}
	matrix.Notify = []string{"matrix://rc:kettle-hat-91@127.0.0.1:1/?nosuchoption=kettle-hat-91"}
	engine.Engine = "tesseract"
	gate.Gate = &config.Gate{Region: config.Region{W: 1, H: 1}, Pattern: "x", Engine: "rapidocr"}
	src.Source = "rtmp://admin:hallway-cam-pw@192.168.1.9/live?password=hallway-cam-pw"
	header.Headers = []string{"X-Api-Key X1Y2Z3"}
	return map[string]struct {
		w      config.Watch
		reason string
	}{
		"notify line":   {line, "Notify line 2 (ntfy://ntfy.sh) can't be used: no topic: add a topic name after the slash, for example ntfy://ntfy.sh/my-topic."},
		"matrix option": {matrix, "Notify line 1 (matrix://127.0.0.1:1) can't be used: the matrix URL has an option it doesn't take: nosuchoption. Its options are disabletls, room, rooms, title."},
		"engine":        {engine, "This trigger type reads text with tesseract, and tesseract isn't installed. Install it ("},
		"gate engine":   {gate, "The gate is read with rapidocr, and no Python with the rapidocr package was found."},
		"source":        {src, "The source can't be used: unsupported source: expected one of http:// https://"},
		"header":        {header, `The source can't be used: headers: header must look like "Name: value".`},
	}
}

// Where the list and the watch page say a watch is stopped, they say why
// its last start failed: the same words everywhere, and no secret. A start
// that works takes it away.
func TestStoppedSaysWhyTheStartFailed(t *testing.T) {
	for name, c := range failingWatches() {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestServerWith(t, ocr.Engines{})
			s.sup.NewSource = source.For
			err := s.sup.Start(context.Background(), c.w)
			if err == nil {
				t.Fatal("the start works")
			}
			why := friendlyStartError(err)
			if !strings.HasPrefix(why, c.reason) {
				t.Errorf("reason = %q, want %q", why, c.reason)
			}
			for _, secret := range startSecrets {
				if strings.Contains(why, secret) || strings.Contains(StartReason(err), secret) {
					t.Errorf("the reason shows %q: %s", secret, why)
				}
			}
			if got, want := StartReason(err), strings.ToLower(why[:1])+strings.TrimSuffix(why[1:], "."); got != want {
				t.Errorf("StartReason = %q, want %q", got, want)
			}

			esc := html.EscapeString(why)
			_, index := get(t, s.Handler(), "/")
			_, page := get(t, s.Handler(), "/watch/printer")
			_, live := get(t, s.Handler(), "/watch/printer/live")
			for view, want := range map[string]string{
				index: `<span class="tag">Stopped</span><span class="reading-error-msg" title="` + esc + `">` + esc + `</span>`,
				page:  "<div id=\"status-detail\" class=\"status-detail status-detail-stopped\">\n    <p class=\"status-summary\" title=\"" + esc + `">` + esc + "</p>",
				live:  `data-state="stopped" data-summary="` + esc + `"`,
			} {
				if !strings.Contains(view, want) {
					t.Errorf("no %q in:\n%s", want, view)
				}
				for _, secret := range startSecrets {
					if strings.Contains(view, secret) {
						t.Errorf("a page shows %q", secret)
					}
				}
			}
			if !strings.Contains(page, `<details class="tech-detail" hidden>`) {
				t.Error("the page has an empty technical detail")
			}

			s.sup.NewSource = func(config.Watch) (source.Source, error) { return &fakeSource{img: testImage()}, nil }
			wc, _ := s.findWatch("printer")
			if err := s.sup.Start(context.Background(), wc); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/", "/watch/printer", "/watch/printer/live"} {
				if _, body := get(t, s.Handler(), path); strings.Contains(body, esc) {
					t.Errorf("%s still gives the reason after a start that worked", path)
				}
			}
		})
	}
}

// A watch that is stopped for another reason (it never was started) has
// nothing to say.
func TestStoppedWithoutAFailedStart(t *testing.T) {
	s, _ := newTestServer(t)
	_, page := get(t, s.Handler(), "/watch/printer")
	if !strings.Contains(page, `<div id="status-detail" class="status-detail status-detail-stopped" hidden>`) {
		t.Error("the page shows a reason")
	}
}

// After a Save that breaks the watch, and after Move the box on a watch
// that can't start again, the list says why; a Save that fixes it clears
// it.
func TestReasonAfterSaveAndMoveTheBox(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{Watches: []config.Watch{{
		Name: "printer", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(1e9),
		Region: config.Region{W: 1, H: 1}, Trigger: config.Trigger{Type: "ocr_match", Pattern: "x"},
	}}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	reg := state.New(5)
	sup := supervisor.New(nil, reg, ocr.Engines{}, func(string, ...any) {})
	sup.NewSource = func(config.Watch) (source.Source, error) { return stillSource{}, nil }
	t.Cleanup(sup.StopAll)
	s, err := New(cfgPath, cfg, sup, reg, ocr.Engines{}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	running := cfg.Watches[0]
	running.Engine = "sevenseg"
	if err := sup.Start(context.Background(), running); err != nil {
		t.Fatal(err)
	}
	const why = "tesseract isn&#39;t installed. Install it ("
	form := url.Values{"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}, "ttype": {"ocr_match"}, "pattern": {"x"},
		"confirm": {"1"}, "cooldown": {"0s"}, "interval": {"5s"}}
	if resp, body := postForm(t, s.Handler(), "/watch/printer/save", form); resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if _, index := get(t, s.Handler(), "/"); !strings.Contains(index, why) {
		t.Errorf("after the Save, the list has no reason:\n%s", index)
	}
	form.Set("engine", "sevenseg")
	if resp, body := postForm(t, s.Handler(), "/watch/printer/save", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	if _, index := get(t, s.Handler(), "/"); strings.Contains(index, why) || strings.Contains(index, "Stopped") {
		t.Errorf("after the Save that fixes it:\n%s", index)
	}

	m, _ := newMoveServer(t)
	m.sup.Drift.Set("clock", movedStatus)
	m.sup.NewSource = func(config.Watch) (source.Source, error) { return nil, errors.New("no such device") }
	if resp, _ := postForm(t, m.Handler(), "/watch/clock/move-box", url.Values{"dx": {"16"}, "dy": {"-8"}}); resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("move: status = %d", resp.StatusCode)
	}
	if _, index := get(t, m.Handler(), "/"); !strings.Contains(index, "The source can&#39;t be used: no such device.") {
		t.Errorf("after Move the box, the list has no reason:\n%s", index)
	}
}

// A refused Matrix login and a Telegram alert that can't get through say
// in Send test notification what is wrong, and never the credential.
func TestDeliveryTextOfAMatrixLogin(t *testing.T) {
	for msg, want := range map[string]string{
		"matrix: status 403: failed to log in: Invalid username or password": "Turned the request down (HTTP 403): check the token or password in the URL.",
		"matrix: status 429: failed to log in: Slow down":                    "Is limiting how often it takes messages (HTTP 429).",
		"matrix: logging in: context deadline exceeded":                      "Didn't answer in time.",
		`matrix: failed to get login flows: executing GET request: performing HTTP request: Get "https://home.lan/_matrix/client/v3/login": dial tcp 10.0.0.4:443: connect: connection refused`: "Refused the connection.",
		// A proxy that isn't there: the advice is about the proxy.
		"telegram: proxyconnect tcp: dial tcp 127.0.0.1:3128: connect: connection refused": "Couldn't be reached through the proxy set in HTTPS_PROXY or HTTP_PROXY (connection refused). Check that the proxy is running.",
	} {
		if got := upperFirst(deliveryCause(notify.Scrub(msg, nil), "matrix://home.lan")); !strings.HasPrefix(got, want) {
			t.Errorf("%s\n got %q\nwant %q", msg, got, want)
		}
	}
}

// The quoted source or header is left out whatever is in it.
func TestStartErrorsQuoteNoInput(t *testing.T) {
	for _, in := range []string{`rtmp://a:kettle-hat-91@h/x`, `C:\cams\"kettle-hat-91"`, "kettle-hat-91"} {
		err := fmt.Errorf("watch %q: source: %w", "cam", fmt.Errorf("unsupported source %q: expected one of http://", in))
		if got, want := friendlyStartError(err), "The source can't be used: unsupported source: expected one of http://."; got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
