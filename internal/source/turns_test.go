package source

import (
	"context"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

type grabbed struct {
	img image.Image
	err error
}

// held is a fetch the test lets go of: it says it has started, and then
// waits for its answer or its context.
type held struct {
	started chan struct{}
	answer  chan grabbed
	runs    atomic.Int32
}

func newHeld() *held {
	return &held{started: make(chan struct{}, 16), answer: make(chan grabbed, 16)}
}

func (h *held) fetch(ctx context.Context) (image.Image, error) {
	h.runs.Add(1)
	h.started <- struct{}{}
	select {
	case a := <-h.answer:
		return a.img, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func start(t *turns, ctx context.Context, h *held) chan grabbed {
	out := make(chan grabbed, 1)
	go func() {
		img, err := t.grab(ctx, "cam", "snapshot http://cam/", h.fetch)
		out <- grabbed{img, err}
	}()
	return out
}

// soon is what c gives, and fails the test if that takes 3 seconds.
func soon[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("no %s after 3 s", what)
		panic("unreachable")
	}
}

func queue(t *testing.T, tr *turns, n int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); tr.waiting("cam") != n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d grabs are waiting, want %d", tr.waiting("cam"), n)
		}
	}
}

var errCam = errors.New("camera says no")

// Grabs of one camera that overlap make one request, and all of them get
// what it brought, a picture or a failure. A later one asks anew.
func TestTurnsShareOneFetch(t *testing.T) {
	pic := image.NewGray(image.Rect(0, 0, 2, 2))
	for name, want := range map[string]grabbed{"a picture": {img: pic}, "a failure": {err: errCam}} {
		t.Run(name, func(t *testing.T) {
			var tr turns
			h := newHeld()
			ctx := context.Background()
			grabs := []chan grabbed{start(&tr, ctx, h)}
			soon(t, "first fetch", h.started)
			grabs = append(grabs, start(&tr, ctx, h), start(&tr, ctx, h))
			queue(t, &tr, 2)
			h.answer <- want
			for _, g := range grabs {
				if got := soon(t, "answer", g); got != want {
					t.Errorf("got %v, want %v", got, want)
				}
			}
			if n := h.runs.Load(); n != 1 {
				t.Errorf("%d requests for 3 grabs at once, want 1", n)
			}
			if n := tr.keys(); n != 0 {
				t.Errorf("%d cameras still on the list with nothing under way", n)
			}
			h.answer <- grabbed{img: pic}
			if got := soon(t, "later answer", start(&tr, ctx, h)); got.err != nil || h.runs.Load() != 2 {
				t.Errorf("a later grab: err %v after %d requests, want its own, the 2nd", got.err, h.runs.Load())
			}
		})
	}
}

// A watch that is stopped, or a page that is closed, while it fetches
// takes nothing from the others: the next in line fetches for itself.
func TestTurnsOutliveACancelledFetch(t *testing.T) {
	var tr turns
	h := newHeld()
	ctx, cancel := context.WithCancel(context.Background())
	first := start(&tr, ctx, h)
	soon(t, "first fetch", h.started)
	second, third := start(&tr, context.Background(), h), start(&tr, context.Background(), h)
	queue(t, &tr, 2)
	cancel()
	if got := soon(t, "cancelled answer", first); !errors.Is(got.err, context.Canceled) {
		t.Errorf("the cancelled grab: %v", got.err)
	}
	soon(t, "second fetch", h.started)
	h.answer <- grabbed{img: image.Black}
	for _, g := range []chan grabbed{second, third} {
		if got := soon(t, "answer", g); got.err != nil {
			t.Errorf("a grab that wasn't cancelled: %v", got.err)
		}
	}
	if n := h.runs.Load(); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

// One that is cancelled while it waits returns at once and is out of the
// line.
func TestTurnsWaitIsCancelled(t *testing.T) {
	var tr turns
	h := newHeld()
	first := start(&tr, context.Background(), h)
	soon(t, "first fetch", h.started)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	second := start(&tr, ctx, h)
	if got := soon(t, "end of the wait", second); !errors.Is(got.err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", got.err)
	} else if !strings.HasPrefix(got.err.Error(), "snapshot http://cam/: ") {
		t.Errorf("err = %v, want it to name the camera", got.err)
	}
	queue(t, &tr, 0)
	h.answer <- grabbed{img: image.Black}
	if got := soon(t, "answer", first); got.err != nil {
		t.Errorf("the first grab: %v", got.err)
	}
	if h.runs.Load() != 1 || tr.keys() != 0 {
		t.Errorf("%d requests, %d cameras on the list, want 1 and 0", h.runs.Load(), tr.keys())
	}
}

// Test this region asks the camera itself when the fetch it waited for
// failed: that one may only have been told to wait after a refused login.
func TestTurnsForcedGrabAsksAfterAFailure(t *testing.T) {
	var tr turns
	h := newHeld()
	first := start(&tr, context.Background(), h)
	soon(t, "first fetch", h.started)
	forced := start(&tr, Forced(context.Background()), h)
	queue(t, &tr, 1)
	h.answer <- grabbed{err: errCam}
	if got := soon(t, "answer", first); got.err != errCam {
		t.Errorf("the first grab: %v", got.err)
	}
	soon(t, "forced fetch", h.started)
	h.answer <- grabbed{img: image.Black}
	if got := soon(t, "forced answer", forced); got.err != nil {
		t.Errorf("the forced grab: %v", got.err)
	}
}

// A fetch that panics is its own caller's to report (runner.Contain); the
// next in line fetches for itself instead of waiting for ever.
func TestTurnsOutliveAPanic(t *testing.T) {
	var tr turns
	h := newHeld()
	entered, boom := make(chan struct{}), make(chan struct{})
	caught := make(chan any, 1)
	go func() {
		defer func() { caught <- recover() }()
		tr.grab(context.Background(), "cam", "snapshot http://cam/", func(context.Context) (image.Image, error) {
			close(entered)
			<-boom
			panic("bad stream")
		})
	}()
	soon(t, "first fetch", entered)
	second := start(&tr, context.Background(), h)
	queue(t, &tr, 1)
	close(boom)
	if v := soon(t, "panic", caught); v != "bad stream" {
		t.Errorf("the first caller got %v, want its panic", v)
	}
	h.answer <- grabbed{img: image.Black}
	if got := soon(t, "answer", second); got.err != nil || got.img != image.Black {
		t.Errorf("the next grab got %v, %v, want its own picture", got.img, got.err)
	}
}

// Watches on a camera that serves one client at a time and refuses the
// rest all get their picture. A watch that asks in another way (another
// address, other headers) isn't given a picture meant for that one.
func TestWatchesOnACameraWithOneClient(t *testing.T) {
	frame := testJPEG(t)
	var busy, asked, refused atomic.Int32
	cam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if busy.Add(1) > 1 && r.URL.Path == "/one" {
			refused.Add(1)
			busy.Add(-1)
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		time.Sleep(200 * time.Millisecond)
		busy.Add(-1)
		w.Write(frame)
	}))
	defer cam.Close()
	grabAll := func(ws ...config.Watch) {
		t.Helper()
		var wg sync.WaitGroup
		for _, w := range ws {
			src, err := For(w)
			if err != nil {
				t.Fatal(err)
			}
			wg.Go(func() {
				if _, err := src.Grab(context.Background()); err != nil {
					t.Errorf("%s: %v", w.Name, err)
				}
			})
		}
		wg.Wait()
	}
	one := cam.URL + "/one"
	for range 3 {
		grabAll(config.Watch{Name: "a", Source: one}, config.Watch{Name: "b", Source: one}, config.Watch{Name: "c", Source: one})
	}
	if refused.Load() != 0 {
		t.Errorf("the camera refused %d of %d requests", refused.Load(), asked.Load())
	}
	asked.Store(0)
	other := cam.URL + "/two"
	grabAll(config.Watch{Name: "plain", Source: other}, config.Watch{Name: "other address", Source: other + "?x=1"},
		config.Watch{Name: "header", Source: other, Headers: []string{"X-Key: 1"}},
		config.Watch{Name: "another header", Source: other, Headers: []string{"X-Key: 2"}},
		config.Watch{Name: "unchecked", Source: other, TLSInsecure: true})
	if n := asked.Load(); n != 5 {
		t.Errorf("%d requests for 5 watches that ask in different ways, want 5", n)
	}
}

// Two watches on one RTSP camera run one ffmpeg, and a page that gives up
// waiting for it names the camera, without the password.
func TestFFmpegWatchesShareOneRun(t *testing.T) {
	w := config.Watch{Name: "a", Source: "rtsp://admin:hunter2@192.0.2.7/stream1"}
	pic := testPNG(t)
	started, finish := make(chan struct{}, 4), make(chan struct{})
	source := func() *FFmpeg {
		src, err := For(w)
		if err != nil {
			t.Fatal(err)
		}
		f := src.(*FFmpeg)
		f.run = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
			started <- struct{}{}
			select {
			case <-finish:
				return pic, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return f
	}
	first := make(chan error, 1)
	go func() { _, err := source().Grab(context.Background()); first <- err }()
	soon(t, "ffmpeg", started)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := source().Grab(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "192.0.2.7") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, want the deadline, the camera and no password", err)
	}
	close(finish)
	if err := soon(t, "first picture", first); err != nil {
		t.Error(err)
	}
	if n := len(started); n != 0 {
		t.Errorf("ffmpeg ran %d times, want once", n+1)
	}
}

// A wait can end at the moment its turn to ask comes. The turn then goes
// to the next in line, which would otherwise wait for a fetch nobody makes.
func TestTurnsPassOnATurnNobodyTakes(t *testing.T) {
	gone, next := &waiter{turn: make(chan turn, 1)}, &waiter{turn: make(chan turn, 1)}
	tr := turns{on: map[string]*line{"cam": {waiting: []*waiter{gone, next}}}}
	tr.next("cam", turn{}, false)
	tr.leave("cam", gone)
	if got := soon(t, "turn", next.turn); !got.ask {
		t.Errorf("the next in line was told %+v, want to ask", got)
	}
	tr.next("cam", turn{img: image.Black}, true)
	if n := tr.keys(); n != 0 {
		t.Errorf("%d cameras still on the list", n)
	}
}

// A page that gives up waiting for a snapshot camera names it too, without
// the password.
func TestSnapshotWaitHidesThePassword(t *testing.T) {
	asked, finish := make(chan struct{}, 4), make(chan struct{})
	frame := testJPEG(t)
	cam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-finish:
			w.Write(frame)
		case <-r.Context().Done():
		}
	}))
	defer cam.Close()
	host := strings.TrimPrefix(cam.URL, "http://")
	src, err := For(config.Watch{Name: "a", Source: "http://admin:hunter2@" + host + "/snap.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() { _, err := src.Grab(context.Background()); first <- err }()
	soon(t, "request", asked)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = src.Grab(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), host) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, want the deadline, the camera and no password", err)
	}
	close(finish)
	if err := soon(t, "first picture", first); err != nil {
		t.Error(err)
	}
	if n := len(asked); n != 0 {
		t.Errorf("the camera was asked %d times, want once", n+1)
	}
}
