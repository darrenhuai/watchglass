package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// A rise the counter holds as too fast (a camera that froze and caught
// up): the Live panel and the watch list say why, the panel offers the
// accept for it, the accept posts through the CSRF check and reaches the
// runner, works under a base path and through ingress, and a refused one
// says why.
func TestLiveShowsHeldRiseAndAccepts(t *testing.T) {
	s, _ := newMeterServer(t)
	held := runner.ValueStatus{Value: 4820, HasValue: true, At: time.Unix(1700000000, 0), Counter: true, Last: 4820, HasLast: true,
		Held:      &trigger.Hold{Value: 5120, Last: 4820, Count: 3, Need: 5, MaxRise: 20, TooFast: true, OneReading: true},
		HeldSince: time.Unix(1700000010, 0)}
	s.valueOf = func(string) (runner.ValueStatus, bool) { return held, true }
	var accepted []float64
	s.acceptRiseOf = func(name string, v float64) error {
		accepted = append(accepted, v)
		return nil
	}
	s.acceptOf = func(string, float64) error { t.Error("a held rise posted to accept-lower"); return nil }
	_, body := get(t, s.Handler(), "/watch/meter/live")
	for _, want := range []string{
		`<p class="value-held">Held back: 5120 kWh is 300 above the last value 4820 kWh in one reading; accept it if the meter really shows it.</p>`,
		`<form method="post" action="/watch/meter/accept-rise" class="accept-form">`,
		`<input type="hidden" name="value" value="5120">`,
		`<button type="submit" class="btn btn-outline">Accept 5120 kWh as the new value</button>`,
		`Only if the meter really shows 5120 kWh.`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("live fragment missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "/accept-lower") {
		t.Error("a held rise offers the accept for a lower value")
	}
	assertOutsideLiveStatus(t, body, `class="accept-form"`)

	// Timed from the last value published (after a restart or a gap).
	s.valueOf = func(string) (runner.ValueStatus, bool) {
		h := held
		h.Held = &trigger.Hold{Value: 5120.5, Last: 4820.2, Need: 5, MaxRise: 20, TooFast: true, Over: 12 * time.Minute}
		return h, true
	}
	if _, body := get(t, s.Handler(), "/watch/meter/live"); !strings.Contains(body, "Held back: 5120.5 kWh is 300.3 above the last value 4820.2 kWh in 12 min; accept it") {
		t.Errorf("rise timed over a gap:\n%s", body)
	}
	// A rise still waiting for readings to agree keeps its sentence and
	// can be accepted as well.
	s.valueOf = func(string) (runner.ValueStatus, bool) {
		h := held
		h.Held = &trigger.Hold{Value: 4850, Last: 4820, Count: 1, Need: 3, MaxRise: 20}
		return h, true
	}
	if _, body := get(t, s.Handler(), "/watch/meter/live"); !strings.Contains(body, "It is published once 3 readings in a row agree (1 so far).") ||
		!strings.Contains(body, `action="/watch/meter/accept-rise"`) {
		t.Errorf("rise waiting for agreement:\n%s", body)
	}
	s.valueOf = func(string) (runner.ValueStatus, bool) { return held, true }

	// The list says why too.
	wc, _ := s.findWatch("meter")
	if err := s.sup.Start(context.Background(), wc); err != nil {
		t.Fatal(err)
	}
	s.reg.Add("meter", state.Sample{TS: time.Unix(1700000020, 0), Reading: "005120", PNG: []byte("png")})
	if _, index := get(t, s.Handler(), "/"); !strings.Contains(index, `<span class="tag tag-held" title="Held back: 5120 kWh is 300 above the last value 4820 kWh in one reading; accept it if the meter really shows it.">held: big jump</span>`) {
		t.Errorf("the list doesn't say why the value is held:\n%s", index)
	}
	// A rise still waiting for agreement keeps the plain tag.
	s.valueOf = func(string) (runner.ValueStatus, bool) {
		h := held
		h.Held = &trigger.Hold{Value: 4850, Last: 4820, Count: 1, Need: 3, MaxRise: 20}
		return h, true
	}
	if _, index := get(t, s.Handler(), "/"); !strings.Contains(index, `It is published once 3 readings in a row agree (1 so far).">held back</span>`) {
		t.Errorf("a rise waiting for agreement isn't tagged held back:\n%s", index)
	}
	s.valueOf = func(string) (runner.ValueStatus, bool) { return held, true }

	// A cross-site post is refused before it gets anywhere.
	resp, _ := postFormWithHeaders(t, s.Handler(), "/watch/meter/accept-rise", url.Values{"value": {"5120"}}, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusForbidden || len(accepted) != 0 {
		t.Fatalf("cross-site accept: %d, accepted %v", resp.StatusCode, accepted)
	}
	resp, _ = postForm(t, s.Handler(), "/watch/meter/accept-rise", url.Values{"value": {"5120"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/watch/meter" || len(accepted) != 1 || accepted[0] != 5120 {
		t.Fatalf("accept: %d %q, accepted %v", resp.StatusCode, resp.Header.Get("Location"), accepted)
	}
	if page := followFlash(t, s, resp); !strings.Contains(page, "Accepted <strong class=\"mono\">5120 kWh</strong> as the counter's new value.") {
		t.Errorf("no confirmation after the accept:\n%s", page)
	}

	for _, c := range []struct {
		err  error
		want string
	}{
		{runner.ErrRiseNotHeld, "The counter isn&#39;t holding it back any more, so there is nothing to accept."},
		{runner.ErrNotHigher, "The counter has reached it by itself, so there is nothing to accept."},
		{errors.New("disk full"), "It couldn&#39;t be saved: disk full"},
	} {
		s.acceptRiseOf = func(string, float64) error { return c.err }
		resp, _ := postForm(t, s.Handler(), "/watch/meter/accept-rise", url.Values{"value": {"5120"}})
		if page := followFlash(t, s, resp); !strings.Contains(page, "5120 kWh</strong> wasn't accepted. "+c.want) {
			t.Errorf("%v: the page should say %q", c.err, c.want)
		}
	}
	s.acceptRiseOf = func(name string, v float64) error {
		accepted = append(accepted, v)
		return nil
	}

	// Under a base path and through ingress the form posts to the
	// prefixed route, and the post gets through.
	s.BasePath = "/wg"
	if _, body := get(t, s.Handler(), "/watch/meter/live"); !strings.Contains(body, `action="/wg/watch/meter/accept-rise"`) {
		t.Errorf("base path:\n%s", body)
	}
	s.BasePath = ""
	s.Ingress = true
	s.IngressFrom = netip.MustParseAddr(ingressPeer)
	if _, body := viaIngress(t, s.Handler(), "GET", "/watch/meter/live", nil); !strings.Contains(body, `action="`+ingressPrefix+`/watch/meter/accept-rise"`) {
		t.Errorf("ingress:\n%s", body)
	}
	if resp, _ := viaIngress(t, s.Handler(), "POST", "/watch/meter/accept-rise", url.Values{"value": {"5120"}}); resp.StatusCode != http.StatusSeeOther || len(accepted) != 2 {
		t.Errorf("accept through ingress: %d, accepted %v", resp.StatusCode, accepted)
	}
}

// A misread that follows the meter up moves the held value on from the
// one first held: the text then says what jumped in one reading (or in
// 12 min) instead of calling the whole rise one jump. Before, it said
// "4374 kWh is 552 above the last value 3822 kWh in one reading" 18 min
// into a hold whose jump was 104.
func TestHoldTextNamesTheFirstJump(t *testing.T) {
	for _, c := range []struct {
		h    trigger.Hold
		want string
	}{
		{trigger.Hold{Value: 3926, First: 3926, Last: 3822, MaxRise: 5, TooFast: true, OneReading: true},
			"Held back: 3926 kWh is 104 above the last value 3822 kWh in one reading; accept it if the meter really shows it."},
		{trigger.Hold{Value: 3930, First: 3926, Last: 3822, MaxRise: 5, TooFast: true, OneReading: true},
			"Held back: 3930 kWh is 108 above the last value 3822 kWh in one reading; accept it if the meter really shows it."},
		{trigger.Hold{Value: 3926, Last: 3822, MaxRise: 5, TooFast: true, OneReading: true},
			"Held back: 3926 kWh is 104 above the last value 3822 kWh in one reading; accept it if the meter really shows it."},
		{trigger.Hold{Value: 4374, First: 3926, Last: 3822, MaxRise: 5, TooFast: true, OneReading: true},
			"Held back: 4374 kWh is 552 above the last value 3822 kWh. It jumped to 3926 kWh in one reading, faster than a meter climbs; accept it if the meter really shows it."},
		{trigger.Hold{Value: 4374, First: 3926, Last: 3822, MaxRise: 5, TooFast: true, Over: 12 * time.Minute},
			"Held back: 4374 kWh is 552 above the last value 3822 kWh. It jumped to 3926 kWh in 12 min, faster than a meter climbs; accept it if the meter really shows it."},
		{trigger.Hold{Value: 3960, First: 3950, Last: 3822, MaxRise: 5, TooFast: true, From: 3926, Over: 72 * time.Hour},
			"Held back: 3960 kWh is 138 above the last value 3822 kWh. It jumped to 3950 kWh from 3926 kWh, faster than a meter climbs; accept it if the meter really shows it."},
		{trigger.Hold{Value: 3950, First: 3950, Last: 3822, MaxRise: 5, TooFast: true, From: 3926, Over: 72 * time.Hour},
			"Held back: 3950 kWh is 128 above the last value 3822 kWh. It jumped from 3926 kWh, faster than a meter climbs; accept it if the meter really shows it."},
		{trigger.Hold{Value: 3895, First: 3882, Last: 3822, MaxRise: 5, Need: 5, TooFast: true, Cut: true, Over: time.Hour},
			"Held back: 3895 kWh is 73 above the last value 3822 kWh. Another value, too fast to be the meter, showed before 5 readings in a row agreed on it; accept it if the meter really shows it."},
	} {
		if got := holdText(c.h, "kWh"); got != c.want {
			t.Errorf("holdText(%+v)\n got %q\nwant %q", c.h, got, c.want)
		}
	}
}

// A hold carried on after a long gap says which misread it may be, not how
// that one rose: not when it was cut off, jumped from another value or has
// moved on either. Over the limit its size says it all.
func TestHoldTextAfterALongGap(t *testing.T) {
	for _, c := range []struct {
		h    trigger.Hold
		want string
	}{
		{trigger.Hold{Value: 4847.1, First: 4845.1, Last: 4815.1, MaxRise: 5, TooFast: true, OneReading: true, Before: 4845.1},
			"Held back: 4847.1 kWh is 32 above the last value 4815.1 kWh. It may be the same misread as before (4845.1 kWh then); accept it if the meter really shows it."},
		{trigger.Hold{Value: 5200.1, First: 5115.1, Last: 4815.1, MaxRise: 5, TooFast: true, OneReading: true, Before: 5115.1},
			"Held back: 5200.1 kWh is 385 above the last value 4815.1 kWh. It may be the same misread as before (5115.1 kWh then); accept it if the meter really shows it."},
		{trigger.Hold{Value: 4905, First: 4905, Last: 4815, MaxRise: 5, TooFast: true, From: 4875, Over: 48 * time.Hour, Before: 4900},
			"Held back: 4905 kWh is 90 above the last value 4815 kWh. It may be the same misread as before (4900 kWh then); accept it if the meter really shows it."},
		{trigger.Hold{Value: 4830, First: 4825, Last: 4815, MaxRise: 5, Need: 5, TooFast: true, Cut: true, Over: time.Minute, Before: 4825},
			"Held back: 4830 kWh is 15 above the last value 4815 kWh. It may be the same misread as before (4825 kWh then); accept it if the meter really shows it."},
		{trigger.Hold{Value: 5820, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true, Before: 5815},
			"Held back: 5820 kWh is 1005 above the last value 4815 kWh. A rise of more than 500 kWh (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
	} {
		if got := holdText(c.h, "kWh"); got != c.want {
			t.Errorf("holdText(%+v)\n got %q\nwant %q", c.h, got, c.want)
		}
	}
}

// The page's sentence for real sequences of readings: a misread 30 above
// 4815.1 (or 300), a stop or a dark spell, and then the meter. The real
// meter's climb was called an impossible jump: "32 above the last value in
// one reading" for 1.3 kW. The log and the Problem for the same sequences
// are in internal/runner's TestTextsAfterALongGap.
func TestHoldTextOfReadingsAfterALongGap(t *testing.T) {
	for _, c := range []struct {
		name      string
		mis, rise string
		stop      time.Duration
		dark      time.Duration
		again     bool // a 20 s restart after the meter has been read
		meter     string
		want      string
	}{
		{"stopped 24 h", "4845.1", "30", 24 * time.Hour, 0, false, "4847.1",
			"Held back: 4847.1 kWh is 32 above the last value 4815.1 kWh. It may be the same misread as before (4845.1 kWh then); accept it if the meter really shows it."},
		{"dark 24 h", "4845.1", "30", 0, 24 * time.Hour, false, "4847.1",
			"Held back: 4847.1 kWh is 32 above the last value 4815.1 kWh. It may be the same misread as before (4845.1 kWh then); accept it if the meter really shows it."},
		{"stopped 24 h, then a restart", "4845.1", "30", 24 * time.Hour, 0, true, "4847.1",
			"Held back: 4847.1 kWh is 32 above the last value 4815.1 kWh. It may be the same misread as before (4845.1 kWh then); accept it if the meter really shows it."},
		{"dark 48 h", "4845.1", "30", 0, 48 * time.Hour, false, "4875.1",
			"Held back: 4875.1 kWh is 60 above the last value 4815.1 kWh. It may be the same misread as before (4845.1 kWh then); accept it if the meter really shows it."},
		{"stopped 20 days", "5115.1", "300", 20 * 24 * time.Hour, 0, false, "5200.1",
			"Held back: 5200.1 kWh is 385 above the last value 4815.1 kWh. It may be the same misread as before (5115.1 kWh then); accept it if the meter really shows it."},
		{"stopped 9 min, the misread again", "4845.1", "30", 9 * time.Minute, 0, false, "4845.1",
			"Held back: 4845.1 kWh is 30 above the last value 4815.1 kWh in one reading; accept it if the meter really shows it."},
	} {
		now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		var e *trigger.Evaluator
		start := func() {
			var err error
			if e, err = trigger.New(config.Trigger{Type: "value", Confirm: 3}); err != nil {
				t.Fatal(err)
			}
			e.Now = func() time.Time { return now }
			e.SetCounter(5, 5)
			e.SetCounterBase(30 * time.Second)
		}
		var lastAt time.Time
		held := ""
		poll := func(s string, n int) {
			for i := 0; i < n; i++ {
				now = now.Add(30 * time.Second)
				e.CounterPolled()
				if s == "" {
					continue
				}
				ev := e.ObserveText(s)
				if ev.HasValue {
					lastAt, held = now, ""
				} else if ev.Held != nil {
					held = holdText(*ev.Held, "kWh")
				}
			}
		}
		restart := func(d time.Duration) {
			last, _ := e.CounterLast()
			h, _ := e.CounterHeld()
			now = now.Add(d)
			start()
			e.RestoreCounterAt(last, lastAt)
			e.RestoreCounterHeld(h)
		}
		start()
		poll("4815.1", 12)
		poll(c.mis, 10)
		if jump := "Held back: " + c.mis + " kWh is " + c.rise + " above the last value 4815.1 kWh in one reading; accept it if the meter really shows it."; held != jump {
			t.Errorf("%s: the misread\n says %q\n want %q", c.name, held, jump)
		}
		if c.stop > 0 {
			restart(c.stop)
		}
		poll("", int(c.dark/(30*time.Second)))
		poll(c.meter, 10)
		if c.again {
			restart(20 * time.Second)
			poll(c.meter, 10)
		}
		if held != c.want {
			t.Errorf("%s: the meter at %s\n says %q\n want %q", c.name, c.meter, held, c.want)
		}
	}
}

// A rise held for its size says so on the page, with the limit in the
// watch's unit, not that it was too fast; a jump from the last value in
// one reading says that. Both wait for Accept, as the watch list's label says.
func TestHoldTextForABigRise(t *testing.T) {
	for _, c := range []struct {
		h    trigger.Hold
		unit string
		want string
	}{
		{trigger.Hold{Value: 5415.1, Last: 4815.1, MaxRise: 5, TooBig: true}, "kWh",
			"Held back: 5415.1 kWh is 600 above the last value 4815.1 kWh. A rise of more than 500 kWh (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
		{trigger.Hold{Value: 5815, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, From: 5115, Over: 72 * time.Hour, TooBig: true}, "kWh",
			"Held back: 5815 kWh is 1000 above the last value 4815 kWh. A rise of more than 500 kWh (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
		// Timed from a last value the median published again after two
		// days in the dark: it had the time.
		{trigger.Hold{Value: 5392.6, First: 5392.6, Last: 4816.5, MaxRise: 5, TooFast: true, Over: 90 * time.Second, TooBig: true}, "kWh",
			"Held back: 5392.6 kWh is 576.1 above the last value 4816.5 kWh. A rise of more than 500 kWh (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
		{trigger.Hold{Value: 130.5, Last: 123.456, MaxRise: 0.07, TooBig: true}, "",
			"Held back: 130.5 is 7.044 above the last value 123.456. A rise of more than 7 (100 times Max rise) always waits for Accept; accept it if the meter really shows it."},
		{trigger.Hold{Value: 5815, First: 5815, Last: 4815, MaxRise: 5, TooFast: true, OneReading: true, TooBig: true}, "kWh",
			"Held back: 5815 kWh is 1000 above the last value 4815 kWh in one reading; accept it if the meter really shows it."},
	} {
		if got := holdText(c.h, c.unit); got != c.want {
			t.Errorf("holdText(%+v)\n got %q\nwant %q", c.h, got, c.want)
		}
		v := newValueView(runner.ValueStatus{Counter: true, Last: c.h.Last, HasLast: true, Held: &c.h}, c.unit)
		if v.Held == nil || v.Held.Lower || v.Held.Tag != "held: big jump" {
			t.Errorf("%+v on the page: %+v", c.h, v.Held)
		}
	}
}
