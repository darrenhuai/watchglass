package runner

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/fakeclock"
)

// slowSource is a camera whose every grab takes took on the test's clock,
// or fails when fail is set.
type slowSource struct {
	clock *fakeclock.Clock
	took  time.Duration
	fail  bool
	img   image.Image
}

func (s *slowSource) Grab(ctx context.Context) (image.Image, error) {
	s.clock.Add(s.took)
	if s.fail {
		return nil, errors.New("connection refused")
	}
	return s.img, nil
}

// Five polls in a row longer than the interval log one warning and show
// it (OnSlow, which the page reads through the registry); a single slow
// poll, or four, says nothing; five that fit take it back.
func TestSlowPollsWarnOnceAndClear(t *testing.T) {
	clock := fakeclock.New(time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
	src := &slowSource{clock: clock, img: image.NewRGBA(image.Rect(0, 0, 8, 8))}
	l := &logs{}
	w := textWatch(config.Trigger{Type: "ocr_match", Pattern: "DONE"})
	w.Notify = nil
	r, err := New(w, src, &fakeOCR{texts: []string{"idle"}}, nil, nil, l.logf)
	if err != nil {
		t.Fatal(err)
	}
	r.clock = clock
	var heard []string
	r.OnSlow = func(msg string) { heard = append(heard, msg) }
	poll := func(took time.Duration, n int) {
		t.Helper()
		src.took = took
		for range n {
			if _, err := r.Tick(context.Background()); err != nil && !src.fail {
				t.Fatalf("Tick: %v", err)
			}
		}
	}
	const warning = "polls take 3.4 s, longer than the 2 s interval; readings are later than the interval says"

	// The interval is 2 s. One slow poll, then four: nothing.
	poll(3400*time.Millisecond, 1)
	poll(time.Second, 1)
	poll(3400*time.Millisecond, 4)
	if len(heard) != 0 || l.count("polls take") != 0 || r.slow.msg != "" {
		t.Fatalf("fewer than 5 slow polls in a row warned: heard %q, logs %q", heard, l.lines)
	}
	// A failed poll (a camera timing out) neither counts nor breaks the run.
	src.fail = true
	poll(10*time.Second, 3)
	src.fail = false
	// The fifth slow poll in a row that read: one warning, logged once.
	poll(3400*time.Millisecond, 1)
	if len(heard) != 1 || heard[0] != warning || r.slow.msg != warning {
		t.Fatalf("after 5 slow polls: heard %q, warning %q", heard, r.slow.msg)
	}
	if n := l.count("watch " + w.Name + ": " + warning); n != 1 {
		t.Fatalf("logged %d times, want once; logs %q", n, l.lines)
	}
	// More slow polls: still one warning.
	poll(3400*time.Millisecond, 10)
	if len(heard) != 1 || l.count("polls take") != 1 {
		t.Fatalf("a run of slow polls warned again: heard %q", heard)
	}
	// Four polls that fit, then a slow one: the warning stays.
	poll(time.Second, 4)
	poll(3400*time.Millisecond, 1)
	if len(heard) != 1 || r.slow.msg != warning {
		t.Fatalf("four fitting polls cleared it: heard %q", heard)
	}
	// Five that fit: cleared, and said so.
	poll(1500*time.Millisecond, 5)
	if len(heard) != 2 || heard[1] != "" || r.slow.msg != "" {
		t.Fatalf("after 5 fitting polls: heard %q, warning %q", heard, r.slow.msg)
	}
	if !l.has("watch "+w.Name+": polls fit the 2 s interval again") || l.count("polls take") != 1 {
		t.Fatalf("logs %q", l.lines)
	}
	// It can come back.
	poll(2500*time.Millisecond, 5)
	if len(heard) != 3 || !strings.HasPrefix(heard[2], "polls take 2.5 s, longer than the 2 s interval") {
		t.Fatalf("a second run of slow polls: heard %q", heard)
	}
}

func TestSlowPollsWords(t *testing.T) {
	for _, c := range []struct {
		took, interval time.Duration
		want           string
	}{
		{3400 * time.Millisecond, 2 * time.Second, "polls take 3.4 s, longer than the 2 s interval"},
		{1260 * time.Millisecond, time.Second, "polls take 1.3 s, longer than the 1 s interval"},
		{900 * time.Millisecond, 500 * time.Millisecond, "polls take 0.9 s, longer than the 0.5 s interval"},
		{12 * time.Second, 10 * time.Second, "polls take 12 s, longer than the 10 s interval"},
		// Just over the interval: rounded up, never shown as equal to it.
		{1040 * time.Millisecond, time.Second, "polls take 1.1 s, longer than the 1 s interval"},
		{1001 * time.Millisecond, time.Second, "polls take 1.1 s, longer than the 1 s interval"},
		{2010 * time.Millisecond, 2 * time.Second, "polls take 2.1 s, longer than the 2 s interval"},
	} {
		var s slowPolls
		var msg string
		for range slowRun {
			msg, _ = s.notePoll(c.took, c.interval)
		}
		if !strings.HasPrefix(msg, c.want+"; readings are later than the interval says") {
			t.Errorf("%v at %v: %q", c.took, c.interval, msg)
		}
	}
}

// While the warning stands, its figure follows the latest slow polls:
// the page shows how long polls take now, not how long they took when
// the warning came. The log still has the one line.
func TestSlowPollsFigureFollows(t *testing.T) {
	clock := fakeclock.New(time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
	src := &slowSource{clock: clock, img: image.NewRGBA(image.Rect(0, 0, 8, 8))}
	l := &logs{}
	w := textWatch(config.Trigger{Type: "ocr_match", Pattern: "DONE"})
	w.Notify = nil
	r, err := New(w, src, &fakeOCR{texts: []string{"idle"}}, nil, nil, l.logf)
	if err != nil {
		t.Fatal(err)
	}
	r.clock = clock
	var heard []string
	r.OnSlow = func(msg string) { heard = append(heard, msg) }
	poll := func(took time.Duration, n int) {
		t.Helper()
		src.took = took
		for range n {
			if _, err := r.Tick(context.Background()); err != nil {
				t.Fatalf("Tick: %v", err)
			}
		}
	}
	last := func() string {
		t.Helper()
		if len(heard) == 0 {
			t.Fatal("no warning")
		}
		return heard[len(heard)-1]
	}
	const tail = ", longer than the 2 s interval; readings are later than the interval says"

	poll(3400*time.Millisecond, 5)
	if last() != "polls take 3.4 s"+tail {
		t.Fatalf("heard %q", heard)
	}
	// Polls get slower: one 5 s poll moves the mean of the latest five to
	// 3.72 s, and five of them make it 5 s.
	poll(5*time.Second, 1)
	if last() != "polls take 3.8 s"+tail {
		t.Fatalf("after one 5 s poll: heard %q", heard)
	}
	poll(5*time.Second, 4)
	if last() != "polls take 5 s"+tail || r.slow.msg != last() {
		t.Fatalf("after five 5 s polls: heard %q", heard)
	}
	// Same figure again: nothing new to say.
	n := len(heard)
	poll(5*time.Second, 3)
	if len(heard) != n {
		t.Fatalf("an unchanged figure was said again: %q", heard[n:])
	}
	// A poll that fits doesn't clear the warning or empty its figure: the
	// next slow poll still averages over the latest five slow ones.
	poll(time.Second, 2)
	poll(2500*time.Millisecond, 1)
	if last() != "polls take 4.5 s"+tail {
		t.Fatalf("after fitting polls and a 2.5 s one: heard %q", heard)
	}
	if c := l.count("polls take"); c != 1 {
		t.Fatalf("the warning was logged %d times, want once; logs %q", c, l.lines)
	}
	// Five that fit clear it, and the next warning starts its own figure.
	poll(time.Second, 5)
	if last() != "" || r.slow.msg != "" {
		t.Fatalf("not cleared: heard %q", heard)
	}
	poll(2200*time.Millisecond, 5)
	if last() != "polls take 2.2 s"+tail || l.count("polls take") != 2 {
		t.Fatalf("second warning: heard %q, logs %q", heard, l.lines)
	}
}
