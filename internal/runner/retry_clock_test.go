package runner

import (
	"context"
	"errors"
	"image"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/fakeclock"
)

// slipClock is a fake clock that moves on by slip the next time the
// sender arms its timer, the way a test's Add can land between the sender
// reading the time and waiting on it when the machine is busy.
type slipClock struct {
	*fakeclock.Clock
	slip atomic.Int64 // nanoseconds
}

func (c *slipClock) before() {
	if d := time.Duration(c.slip.Swap(0)); d > 0 {
		c.Clock.Add(d)
	}
}

func (c *slipClock) After(d time.Duration) <-chan time.Time {
	c.before()
	return c.Clock.After(d)
}

func (c *slipClock) AfterAt(t time.Time) <-chan time.Time {
	c.before()
	return c.Clock.AfterAt(t)
}

// The clock reaches the next try's time just as the sender arms its timer
// for it: the try still goes out. Waiting the span measured before the
// move would put the try one whole wait late, and the retry tests that
// move the clock right after a report would hang on a busy machine.
func TestRetryTimerArmedForItsTime(t *testing.T) {
	n := &lineFake{labels: []string{"generic+http://b"}, errs: map[int]error{0: errors.New("status 503")}}
	clk := &slipClock{Clock: fakeclock.New(time.Date(2026, 10, 26, 12, 0, 0, 0, time.Local))}
	disp := &liveDisplay{text: "idle"}
	logs := &logBook{}
	r, err := New(retryWatch("generic+http://b/h"), &fakeSource{imgs: []image.Image{flat(10, 10, 128)}}, disp, n, nil, logs.logf)
	if err != nil {
		t.Fatal(err)
	}
	r.clock = clk
	reports := make(chan Delivery, 256)
	r.OnDelivery = func(d Delivery) {
		if d.Retrying != "" && d.Tries == 1 {
			// The service is back, and the clock gets to the try's time
			// while the sender is between reading it and waiting.
			n.set(0, nil)
			clk.slip.Store(int64(10 * time.Second))
		}
		reports <- d
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
		wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer wcancel()
		r.WaitSent(wctx)
	}()
	disp.show("GO")

	deadline := time.After(5 * time.Second)
	for {
		select {
		case d := <-reports:
			if d.Pending || d.Retrying != "" {
				continue
			}
			if !d.OK || d.Tries != 2 {
				t.Fatalf("report = %+v, want delivered on the second try", d)
			}
			return
		case <-deadline:
			t.Fatalf("the try that was due when the clock moved never went out; log:\n%s", strings.Join(logs.all(), "\n"))
		}
	}
}
