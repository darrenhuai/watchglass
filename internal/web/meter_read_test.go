package web

import (
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// The page's sentence for a rise too fast only from when the last value
// was published, which the median did again on the first readings after a
// dark spell: how fast it rose isn't known, and when the last value was
// read. It said "72 above the last value 4815.1 kWh in 2 min" of a meter at
// 1 kW after three days dark and one odd frame. The log and the Problem
// for the same sequences are in internal/runner's
// TestHoldTextsOfARiseNotTimed.
func TestHoldTextOfARiseNotTimed(t *testing.T) {
	for _, c := range []struct {
		h    trigger.Hold
		want string
	}{
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true, LastRead: 72 * time.Hour},
			"Held back: 4887.1 kWh is 72 above the last value 4815.1 kWh, which was read 3 days before it was last published. How fast it rose isn't known, so it may be a misread; accept it if the meter really shows it."},
		{trigger.Hold{Value: 4887.1, First: 4887.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true},
			"Held back: 4887.1 kWh is 72 above the last value 4815.1 kWh. How fast it rose isn't known, so it may be a misread; accept it if the meter really shows it."},
		{trigger.Hold{Value: 5415.1, First: 5415.1, Last: 4815.1, MaxRise: 5, TooFast: true, Over: 90 * time.Second, Unknown: true, LastRead: 72 * time.Hour, TooBig: true},
			"Held back: 5415.1 kWh is 600 above the last value 4815.1 kWh. A rise of more than 500 kWh (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
	} {
		if got := holdText(c.h, "kWh"); got != c.want {
			t.Errorf("holdText(%+v)\n got %q\nwant %q", c.h, got, c.want)
		}
	}

	for _, c := range []struct {
		name  string
		dark  int      // polls
		first []string // after the dark
		meter string
		want  string
	}{
		{"an odd frame first", 8640, []string{"9887.1"}, "4887.1",
			"Held back: 4887.1 kWh is 72 above the last value 4815.1 kWh, which was read 3 days before it was last published. How fast it rose isn't known, so it may be a misread; accept it if the meter really shows it."},
		{"a lower frame second", 8640, []string{"4887.1", "4715.1"}, "4887.1",
			"Held back: 4887.1 kWh is 72 above the last value 4815.1 kWh, which was read 3 days before it was last published. How fast it rose isn't known, so it may be a misread; accept it if the meter really shows it."},
	} {
		now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		e, err := trigger.New(config.Trigger{Type: "value", Confirm: 3})
		if err != nil {
			t.Fatal(err)
		}
		e.Now = func() time.Time { return now }
		e.SetCounter(5, 5)
		e.SetCounterBase(30 * time.Second)
		held := ""
		poll := func(s string) {
			now = now.Add(30 * time.Second)
			e.CounterPolled()
			if s == "" {
				return
			}
			if ev := e.ObserveText(s); ev.HasValue {
				held = ""
			} else if ev.Held != nil {
				held = holdText(*ev.Held, "kWh")
			}
		}
		for i := 0; i < 12; i++ {
			poll("4815.1")
		}
		for i := 0; i < c.dark; i++ {
			poll("")
		}
		for _, s := range c.first {
			poll(s)
		}
		for i := 0; i < 12; i++ {
			poll(c.meter)
		}
		if held != c.want {
			t.Errorf("%s:\n says %q\n want %q", c.name, held, c.want)
		}
	}
}
