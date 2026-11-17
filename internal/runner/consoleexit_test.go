package runner

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/fakeclock"
	"github.com/darrenhuai/watchglass/internal/health"
)

// exitErr stands in for an *exec.ExitError: a child that ended with code.
type exitErr struct{ code int }

func (e exitErr) Error() string { return fmt.Sprintf("exit status %#x", uint32(e.code)) }
func (e exitErr) ExitCode() int { return e.code }

// childFailSource fails every grab the way a dead ffmpeg does: its exit
// error, wrapped as source.FFmpeg wraps it.
type childFailSource struct{ err error }

func (s childFailSource) Grab(context.Context) (image.Image, error) {
	return nil, fmt.Errorf("ffmpeg: %w", s.err)
}

// consoleRig is a health_after 1 watch whose grabs fail with err, on a
// clock the test moves.
func consoleRig(t *testing.T, err error) (*Runner, *fakeclock.Clock, *[]health.Event, *fakeNotifier) {
	t.Helper()
	w := watchCfg(config.Trigger{Type: "pixel_change", Threshold: 10})
	w.HealthAfter = 1
	n := &fakeNotifier{}
	r, e := New(w, childFailSource{err: err}, nil, n, nil, t.Logf)
	if e != nil {
		t.Fatal(e)
	}
	clock := fakeclock.New(time.Date(2026, 11, 17, 9, 0, 0, 0, time.Local))
	r.clock = clock
	var events []health.Event
	r.OnHealth = func(hev health.Event) { events = append(events, hev) }
	return r, clock, &events, n
}

// tickAsync runs one Tick and returns a channel closed when it is done.
func tickAsync(r *Runner, ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Tick(ctx)
	}()
	return done
}

// waitForGrace waits until the poll is waiting on the clock, or has
// finished without waiting (false).
func waitForGrace(clock *fakeclock.Clock, done <-chan struct{}) bool {
	for clock.Waiting() == 0 {
		select {
		case <-done:
			return false
		default:
			time.Sleep(time.Millisecond)
		}
	}
	return true
}

// Closing watchglass's window ends a child that shares its console with
// STATUS_CONTROL_C_EXIT, often a moment before the same event has
// cancelled the watch. That poll is not a verdict on the camera: with
// health_after 1 it used to send a "down" alert and save the watch as
// down on the way out, and the next start then sent "recovered".
func TestChildEndedByConsoleWhileStoppingIsNotAFailure(t *testing.T) {
	r, clock, events, n := consoleRig(t, exitErr{code: -1073741510}) // 0xC000013A, as a 32-bit build's ExitCode gives it
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := tickAsync(r, ctx)
	if !waitForGrace(clock, done) {
		t.Fatalf("the poll counted the child's console exit at once: events=%+v sent=%v", *events, n.sent)
	}
	cancel() // watchglass's own stop arrives
	<-done
	if len(*events) != 0 || len(n.sent) != 0 {
		t.Errorf("a child ended by the console while stopping tripped health: events=%+v sent=%v", *events, n.sent)
	}
}

// The wait is short and only for that exit code: a child ended by a
// console event while watchglass carries on (someone pressed Ctrl+C in a
// console ffmpeg had to itself) still counts once the grace has passed.
func TestChildEndedByConsoleWhileRunningStillCounts(t *testing.T) {
	code := uint32(statusControlCExit) // as ExitCode gives it on a 64-bit build
	r, clock, events, n := consoleRig(t, exitErr{code: int(code)})
	done := tickAsync(r, context.Background())
	if !waitForGrace(clock, done) {
		t.Fatal("the poll did not wait for the watch's context")
	}
	clock.Add(consoleExitGrace)
	<-done
	if len(*events) != 1 || (*events)[0].State != "down" || len(n.sent) != 1 {
		t.Errorf("want one down transition and alert after the grace, got events=%+v sent=%v", *events, n.sent)
	}
}

// Any other exit code counts at once, without waiting.
func TestChildFailingOtherwiseCountsAtOnce(t *testing.T) {
	r, clock, events, _ := consoleRig(t, exitErr{code: 1})
	r.Tick(context.Background())
	if clock.Waiting() != 0 || len(*events) != 1 || (*events)[0].State != "down" {
		t.Errorf("exit status 1: waiting=%d events=%+v, want one down transition at once", clock.Waiting(), *events)
	}
}

// A real process that Windows reports as ended by a console event is
// recognised through the wrapping a grab adds.
func TestRealConsoleExitIsRecognised(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("STATUS_CONTROL_C_EXIT is a Windows exit code")
	}
	err := exec.Command("cmd", "/c", "exit", "-1073741510").Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("cmd /c exit: %v, want an exit error", err)
	}
	r, _, _, _ := consoleRig(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !r.endedWithConsole(ctx, fmt.Errorf("grab: %w", fmt.Errorf("ffmpeg: %w", err))) {
		t.Errorf("%v (exit code %#x) not recognised as a console exit", err, uint32(ee.ExitCode()))
	}
}
