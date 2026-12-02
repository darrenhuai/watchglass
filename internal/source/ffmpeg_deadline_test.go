package source

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeFFmpegSleep, when set, makes this test binary a stand-in ffmpeg that
// sleeps that long and gives no frame: a camera that never answers.
const fakeFFmpegSleep = "WATCHGLASS_FAKE_FFMPEG_SLEEP"

func TestMain(m *testing.M) {
	if d, err := time.ParseDuration(os.Getenv(fakeFFmpegSleep)); err == nil {
		time.Sleep(d)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// hangUntilKilled is a run that never gives a frame and fails the way
// os/exec reports a process the context killed.
func hangUntilKilled(ctx context.Context, bin string, args ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, errors.New("signal: killed")
}

// An RTSP camera that doesn't answer read "ffmpeg couldn't read the
// stream: killed" on Linux and "exit status 1" on Windows, where the kill
// exits 1. A real process (this test binary standing in for ffmpeg)
// sleeps past the grab's timeout: the error names the camera, with the
// password masked, and says no frame came in time, so the page reads
// "Timed out reaching 192.0.2.1:554" as it does for an http camera.
func TestFFmpegCameraThatNeverAnswersTimesOut(t *testing.T) {
	t.Setenv(fakeFFmpegSleep, "60s")
	f, err := NewFFmpeg("rtsp://admin:pw-k16@192.0.2.1:554/stream")
	if err != nil {
		t.Fatal(err)
	}
	f.Bin = os.Args[0]
	f.Timeout = time.Second
	start := time.Now()
	_, err = f.Grab(context.Background())
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("Grab took %s with a 1s timeout", took)
	}
	if err == nil {
		t.Fatal("Grab of a camera that never answers succeeded")
	}
	msg := err.Error()
	t.Logf("error: %s", msg)
	// ffmpeg printed nothing, so how the killed process ended ("signal:
	// killed", or "exit status 1" on Windows) isn't in the text.
	if want := "ffmpeg: no frame from rtsp://admin:xxxxx@192.0.2.1:554/stream in 1s: context deadline exceeded"; msg != want {
		t.Errorf("error = %q, want %q", msg, want)
	}
	if strings.Contains(msg, "pw-k16") {
		t.Errorf("error shows the password: %q", msg)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, DeadlineExceeded) = false for %q", msg)
	}
	// The process's own error stays in the chain.
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) {
		t.Errorf("the exit error is gone from the chain: %q", msg)
	}
}

// The text says the time the grab had, not the grab's own timeout, when
// the caller gives up sooner (a snapshot or a Test gives a grab 10 s).
func TestFFmpegDeadlineTextUsesTheCallersDeadline(t *testing.T) {
	f, _ := NewFFmpeg("rtsp://192.0.2.1:554/stream")
	f.Timeout = 20 * time.Second
	f.run = hangUntilKilled
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := f.Grab(ctx)
	if err == nil || !strings.HasPrefix(err.Error(), "ffmpeg: no frame from rtsp://192.0.2.1:554/stream in 2s: ") {
		t.Errorf("error = %v, want the 2s the caller allowed", err)
	}
}

// A cancel (watchglass stopping, a Save, a browser leaving a Test) is not
// a camera that didn't answer.
func TestFFmpegCancelIsNotATimeout(t *testing.T) {
	f, _ := NewFFmpeg("rtsp://192.0.2.1:554/stream")
	f.Timeout = 20 * time.Second
	f.run = hangUntilKilled
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := f.Grab(ctx)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "no frame") || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a cancelled grab reads as a timeout: %q", err)
	}
}

// A local device has no URL to name.
func TestFFmpegDeviceDeadlineSaysTheDevice(t *testing.T) {
	f, _ := NewFFmpeg("dshow:video=K16 Stuck Camera")
	f.Timeout = 50 * time.Millisecond
	f.run = hangUntilKilled
	_, err := f.Grab(context.Background())
	if err == nil || err.Error() != "ffmpeg: no frame from the device in 50ms: context deadline exceeded" {
		t.Errorf("error = %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, DeadlineExceeded) = false for %v", err)
	}
}

// The brackets after the deadline are there for what ffmpeg printed, and
// only for that, however the killed process ended.
func TestFFmpegDeadlineBracketsAreFFmpegsWords(t *testing.T) {
	for said, want := range map[string]string{
		"exit status 1":                                                 "",
		"exit status 0xc000013a":                                        "",
		"signal: killed":                                                "",
		"signal: aborted (core dumped)":                                 "",
		"signal: user defined signal 1":                                 "",
		"context deadline exceeded":                                     "",
		"exec: WaitDelay expired before I/O complete":                   "",
		"signal: killed: [rtsp @ 0x1] method PLAY failed: 503 Busy":     " (signal: killed: [rtsp @ 0x1] method PLAY failed: 503 Busy)",
		"exit status 1: [h264 @ 0x1] no frame!\n[h264 @ 0x1] no frame!": " (exit status 1: [h264 @ 0x1] no frame!\n[h264 @ 0x1] no frame!)",
		"exec: \"ffmpeg\": executable file not found in %PATH%":         " (exec: \"ffmpeg\": executable file not found in %PATH%)",
	} {
		f, _ := NewFFmpeg("rtsp://192.0.2.1:554/stream")
		f.Timeout = 10 * time.Millisecond
		cause := errors.New(said)
		f.run = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			<-ctx.Done()
			return nil, cause
		}
		_, err := f.Grab(context.Background())
		if want := "ffmpeg: no frame from rtsp://192.0.2.1:554/stream in 10ms: context deadline exceeded" + want; err == nil || err.Error() != want {
			t.Errorf("%q: error = %v, want %s", said, err, want)
		}
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cause) {
			t.Errorf("%q: the deadline or the process's error is gone from the chain", said)
		}
	}
}

// The camera is the URL after the last -i (cameraURL): a proxy or a
// referer before it isn't what didn't answer, and isn't whose login was
// refused. A source without a URL before its -i keeps its camera, and so
// its login wait key.
func TestFFmpegCameraIsTheInput(t *testing.T) {
	for src, want := range map[string]string{
		"ffmpeg:-http_proxy http://127.0.0.1:3128 -i http://192.0.2.1/video":                      "http://192.0.2.1/video",
		"ffmpeg:-referer http://192.0.2.9/ -rtsp_transport tcp -i rtsp://a:word@192.0.2.1/s1 -an": "rtsp://a:xxxxx@192.0.2.1/s1",
		"ffmpeg:-i http://192.0.2.1/mask.png -i rtsp://192.0.2.2/s1":                              "rtsp://192.0.2.2/s1",
		"ffmpeg:-http_proxy http://127.0.0.1:3128 -f dshow -i video=Cam":                          "the device",
		// As before.
		"ffmpeg:-rtsp_transport udp -i rtsp://192.0.2.1/s1":            "rtsp://192.0.2.1/s1",
		"ffmpeg:-i rtsp://192.0.2.1/s1 -f lavfi -i anullsrc":           "rtsp://192.0.2.1/s1",
		"ffmpeg:rtsp://192.0.2.1/s1":                                   "rtsp://192.0.2.1/s1",
		"ffmpeg:-f lavfi -i testsrc -metadata url=x http://192.0.2.1/": "http://192.0.2.1/",
		"ffmpeg:-f gdigrab -i desktop":                                 "the device",
		"ffmpeg:-an -i":                                                "the device",
		"rtsp://192.0.2.1/s1":                                          "rtsp://192.0.2.1/s1",
	} {
		f, err := NewFFmpeg(src)
		if err != nil {
			t.Fatal(err)
		}
		f.Timeout = 10 * time.Millisecond
		f.run = hangUntilKilled
		_, err = f.Grab(context.Background())
		if want := "ffmpeg: no frame from " + want + " in 10ms: context deadline exceeded"; err == nil || err.Error() != want {
			t.Errorf("%s:\n  %v\nwant\n  %s", src, err, want)
		}
	}

	// A login the camera refuses through a proxy holds back that camera
	// only, not every other one behind the same proxy.
	freshLogins(t)
	grab := func(camera string, run ffmpegRunFunc) error {
		f, err := NewFFmpeg("ffmpeg:-http_proxy http://127.0.0.1:3128 -i " + camera)
		if err != nil {
			t.Fatal(err)
		}
		f.run = run
		_, err = f.Grab(context.Background())
		return err
	}
	err := grab("http://a:word@192.0.2.1/video", func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("exit status 1: Server returned 401 Unauthorized (authorization failed)")
	})
	if !errors.Is(err, ErrLoginRefused) {
		t.Fatalf("refused: %v", err)
	}
	asked := false
	ask := func(context.Context, string, ...string) ([]byte, error) { asked = true; return pngOf(t, 4, 4), nil }
	if err := grab("http://192.0.2.2/video", ask); err != nil || !asked {
		t.Errorf("another camera behind the proxy: asked %v, %v", asked, err)
	}
	asked = false
	if err := grab("http://a:word@192.0.2.1/video", ask); asked || !strings.Contains(err.Error(), "http://a:xxxxx@192.0.2.1/video: 401") {
		t.Errorf("the camera that refused: asked %v, %v", asked, err)
	}
}

// A camera that turned the login down once and is then switched off: the
// grab after the wait ends at the deadline, and the next grab still runs
// (the login gate's ticket is given back, not kept).
func TestFFmpegDeadlineAfterARefusalGivesTheTicketBack(t *testing.T) {
	old := logins
	clock := time.Unix(1_800_000_000, 0)
	logins = &gate{now: func() time.Time { return clock }, byID: map[string]*refusal{}}
	defer func() { logins = old }()

	f, _ := NewFFmpeg("rtsp://admin:wrong-k16@192.0.2.9:554/stream")
	f.Timeout = 50 * time.Millisecond
	f.run = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		return nil, errors.New("exit status 1: method DESCRIBE failed: 401 Unauthorized")
	}
	if _, err := f.Grab(context.Background()); err == nil {
		t.Fatal("expected the refusal")
	}
	clock = clock.Add(time.Hour)
	f.run = hangUntilKilled
	if _, err := f.Grab(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("after the wait, switched off: %v, want the deadline", err)
	}
	ran := false
	f.run = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		ran = true
		return hangUntilKilled(ctx, bin, args...)
	}
	_, err := f.Grab(context.Background())
	if !ran {
		t.Errorf("the next grab was held back: %v", err)
	}
}
