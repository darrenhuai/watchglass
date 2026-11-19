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
	} {
		if got := holdText(c.h, "kWh"); got != c.want {
			t.Errorf("holdText(%+v)\n got %q\nwant %q", c.h, got, c.want)
		}
	}
}
