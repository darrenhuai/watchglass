package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
)

// startLog records what OnStart and OnReport hear, in order.
type startLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *startLog) add(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *startLog) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.Join(l.lines, "; ")
	l.lines = nil
	return s
}

func (l *startLog) hook(s *Supervisor) {
	s.OnStart = func(name string, f *StartFailure) {
		if f == nil {
			l.add("%s starts", name)
		} else {
			l.add("%s: %v", name, f.Err)
		}
	}
}

// A start that fails, for a real reason of each kind, is kept as why the
// watch isn't running and told to OnStart. Since is the first failure's
// until a start works, and then nothing is kept.
func TestFailedStartIsKeptAndTold(t *testing.T) {
	number := testWatch("meter")
	number.Trigger = config.Trigger{Type: "value", Confirm: 1}
	number.Engine = "sevenseg"
	noTesseract, noGateEngine, badLine, badSource := number, number, number, number
	noTesseract.Engine = "tesseract"
	noGateEngine.Gate = &config.Gate{Region: config.Region{W: 1, H: 1}, Pattern: `1\.8\.0`, Engine: "rapidocr"}
	badLine.Notify = []string{"ntfy://ntfy.sh/printer-7f3kq2", "ntfy://ntfy.sh/"}
	badSource.Source = "rtmp://192.168.1.9/live"
	for _, c := range []struct {
		name string
		w    config.Watch
		is   error
		text string
	}{
		{"a notify line", badLine, nil, "notify: line 2 (ntfy://ntfy.sh): No topic"},
		{"an engine", noTesseract, ocr.ErrNoTesseract, ""},
		{"the gate's engine", noGateEngine, ocr.ErrNoRapidOCR, ""},
		{"the source", badSource, nil, "source: unsupported source"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := New(nil, state.New(5), ocr.Engines{}, func(string, ...any) {})
			s.NewSource = func(w config.Watch) (source.Source, error) {
				if _, err := source.For(w); err != nil {
					return nil, err
				}
				return &fakeSource{img: flat()}, nil
			}
			defer s.StopAll()
			var log startLog
			log.hook(s)
			polled := make(chan struct{}, 1)
			s.OnReport = func(name string, _ runner.Report) {
				log.add("%s polled", name)
				select {
				case polled <- struct{}{}:
				default:
				}
			}

			err := s.Start(context.Background(), c.w)
			if err == nil {
				t.Fatal("the start works")
			}
			if c.is != nil && !errors.Is(err, c.is) || !strings.Contains(err.Error(), c.text) {
				t.Fatalf("err = %v", err)
			}
			f, ok := s.StartFailure("meter")
			if !ok || !errors.Is(f.Err, err) || f.Since.IsZero() {
				t.Errorf("StartFailure = %+v, %v", f, ok)
			}
			if got, want := log.take(), "meter: "+err.Error(); got != want {
				t.Errorf("OnStart heard %q, want %q", got, want)
			}

			// Another Save that doesn't fix it, with another reason, once
			// the clock has moved on (Windows' ticks are coarse).
			for !time.Now().After(f.Since) {
				time.Sleep(time.Millisecond)
			}
			other := c.w
			other.Notify = []string{"nope://x"}
			if err = s.Restart(context.Background(), other); err == nil {
				t.Fatal("the second start works")
			}
			if again, _ := s.StartFailure("meter"); !again.Since.Equal(f.Since) || !errors.Is(again.Err, err) {
				t.Errorf("StartFailure = %+v, want the new reason since %v", again, f.Since)
			}
			log.take()

			// One that fixes it: told before its first poll, kept no more.
			if err := s.Restart(context.Background(), number); err != nil {
				t.Fatal(err)
			}
			if f, ok := s.StartFailure("meter"); ok {
				t.Errorf("a running watch has StartFailure %+v", f)
			}
			<-polled
			if got := log.take(); got != "meter starts; meter polled" {
				t.Errorf("the start that works: %q", got)
			}
			// A Save that works, and a start of a watch that runs already.
			if err := s.Restart(context.Background(), number); err != nil {
				t.Fatal(err)
			}
			if err := s.Start(context.Background(), number); err == nil {
				t.Error("a second start of a running watch works")
			}
			if f, ok := s.StartFailure("meter"); ok {
				t.Errorf("after a second start: %+v", f)
			}
			s.Stop("meter")
			if got := log.take(); strings.Count(got, "meter starts") != 1 || strings.Contains(got, "meter: ") {
				t.Errorf("a restart that works, and a stop: %q", got)
			}
		})
	}
}

// A watch that is gone takes its failure with it, without a history
// database too.
func TestForgetExceptForgetsFailedStarts(t *testing.T) {
	s := newSup(state.New(5))
	bad := testWatch("gone")
	bad.Notify = []string{"nope://x"}
	kept := bad
	kept.Name = "kept"
	for _, w := range []config.Watch{bad, kept} {
		if err := s.Start(context.Background(), w); err == nil {
			t.Fatal("the start works")
		}
	}
	s.ForgetExcept([]config.Watch{kept})
	if _, ok := s.StartFailure("gone"); ok {
		t.Error("the failure of a watch that is gone is kept")
	}
	if _, ok := s.StartFailure("kept"); !ok {
		t.Error("the failure of a watch that is still there is gone")
	}
}

// doorListener drops each connection while it is shut, or takes it and
// never answers it, as a homeserver that isn't up yet may.
type doorListener struct {
	net.Listener
	mode  atomic.Int32 // doorOpen, doorShut or doorStalled
	taken atomic.Int32
	mu    sync.Mutex
	held  []net.Conn
}

const (
	doorOpen = iota
	doorShut
	doorStalled
)

func (l *doorListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		l.taken.Add(1)
		switch l.mode.Load() {
		case doorShut:
			c.Close()
		case doorStalled:
			l.mu.Lock()
			l.held = append(l.held, c)
			l.mu.Unlock()
		default:
			return c, nil
		}
	}
}

// open lets connections through, and ends those it held.
func (l *doorListener) open() {
	l.mode.Store(doorOpen)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.held {
		c.Close()
	}
	l.held = nil
}

// A homeserver that is down, or takes connections and never answers, when
// watchglass starts costs the watch nothing but its Matrix alert, which
// goes out once the server is up: the start contacts no server, the watch
// polls, and its webhook has the alert at once.
func TestMatrixServerNotUpAtTheStart(t *testing.T) {
	for mode, name := range map[int32]string{doorShut: "down", doorStalled: "stalled"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel() // each waits 10 s for the runner's retry
			door := &doorListener{}
			door.mode.Store(mode)
			messages := make(chan string, 10)
			home := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				answer := map[string]any{"event_id": "$1"}
				switch {
				case strings.HasSuffix(r.URL.Path, "/login") && r.Method == http.MethodGet:
					answer = map[string]any{"flows": []map[string]string{{"type": "m.login.password"}}}
				case strings.HasSuffix(r.URL.Path, "/login"):
					answer = map[string]any{"access_token": "t", "device_id": "D"}
				default:
					messages <- string(body)
				}
				_ = json.NewEncoder(w).Encode(answer)
			}))
			door.Listener = home.Listener
			home.Listener = door
			home.Start()
			defer home.Close()
			defer door.open()
			hook := make(chan string, 10)
			web := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				hook <- string(body)
			}))
			defer web.Close()

			reg := state.New(5)
			s := newSup(reg)
			defer s.StopAll()
			w := testWatch("oven")
			w.Trigger = config.Trigger{Type: "pixel_change", Threshold: 5}
			w.HealthAfter = 1
			s.NewSource = func(config.Watch) (source.Source, error) { return flakySource{}, nil }
			host := strings.TrimPrefix(home.URL, "http://")
			w.Notify = []string{"matrix://start:kettle-hat-91@" + host + "/?rooms=!a:home&disableTLS=yes", "generic+" + web.URL + "/hook"}
			if err := s.Start(context.Background(), w); err != nil {
				t.Fatalf("Start: %v", err)
			}
			select {
			case body := <-hook:
				if !strings.Contains(body, "oven") {
					t.Errorf("webhook got %q", body)
				}
			case <-time.After(60 * time.Second):
				t.Fatal("the webhook never got the alert")
			}
			// Only the alert's own try reached the server: wait for it,
			// so the door isn't opened before it.
			waitLong(t, "the Matrix line's first try", func() bool { return door.taken.Load() > 0 })
			if mode == doorShut {
				waitLong(t, "the retry", func() bool {
					d, ok := reg.GetDelivery("oven")
					return ok && strings.Contains(d.Retrying, "matrix://"+host)
				})
			}
			select {
			case m := <-messages:
				t.Fatalf("the server that isn't up got %q", m)
			default:
			}
			door.open()
			select {
			case m := <-messages:
				if !strings.Contains(m, "oven") {
					t.Errorf("Matrix got %q", m)
				}
			case <-time.After(3 * time.Minute):
				t.Fatal("the Matrix alert never went out once the server was up")
			}
			select {
			case body := <-hook:
				t.Errorf("the webhook got the alert twice: %q", body)
			default:
			}
		})
	}
}

// waitLong waits for what, however loaded the machine is.
func waitLong(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("no sign of %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A log line that names the watch doesn't name it again from the error.
func TestWithoutName(t *testing.T) {
	for _, c := range []struct{ err, want string }{
		{`watch "text" needs OCR but tesseract wasn't found`, "needs OCR but tesseract wasn't found"},
		{`watch "text": notify: line 1 (ntfy://ntfy.sh): no topic`, "notify: line 1 (ntfy://ntfy.sh): no topic"},
		{`watch "text" gate: needs the rapidocr engine`, "gate: needs the rapidocr engine"},
		{`watch "text" already running`, "already running"},
		{`watch "other" already running`, `watch "other" already running`},
		{`runner: no region`, `runner: no region`},
	} {
		if got := WithoutName("text", errors.New(c.err)); got != c.want {
			t.Errorf("WithoutName(%q) = %q, want %q", c.err, got, c.want)
		}
	}
}

// A missing tesseract says whether the watch names it and whether rapidocr
// is there, and is still ocr.ErrNoTesseract.
func TestNoTesseractSaysWhatTheWatchNamed(t *testing.T) {
	for _, c := range []struct {
		engine string
		rapid  bool
		want   NoTesseract
	}{
		{"", false, NoTesseract{}},
		{"tesseract", false, NoTesseract{Named: true}},
		{"", true, NoTesseract{RapidOCR: true}},
		{"tesseract", true, NoTesseract{Named: true, RapidOCR: true}},
	} {
		s := &Supervisor{}
		if c.rapid {
			s.engines.RapidOCR = ocr.NewSevenSeg()
		}
		_, err := s.engineFor(c.engine, false)
		var nt *NoTesseract
		if !errors.Is(err, ocr.ErrNoTesseract) || !errors.As(err, &nt) || *nt != c.want {
			t.Errorf("engine %q, rapidocr %v: err = %#v, want %+v", c.engine, c.rapid, err, c.want)
		}
		if err.Error() != ocr.ErrNoTesseract.Error() {
			t.Errorf("the text changed: %q", err)
		}
	}
}
