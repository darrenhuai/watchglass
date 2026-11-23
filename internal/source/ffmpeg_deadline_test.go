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
	if want := "ffmpeg: no frame from rtsp://admin:xxxxx@192.0.2.1:554/stream in 1s: context deadline exceeded ("; !strings.HasPrefix(msg, want) {
		t.Errorf("error = %q, want it to start %q", msg, want)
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
	if err == nil || !strings.HasPrefix(err.Error(), "ffmpeg: no frame from the device in 50ms: context deadline exceeded (signal: killed)") {
		t.Errorf("error = %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, DeadlineExceeded) = false for %v", err)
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
