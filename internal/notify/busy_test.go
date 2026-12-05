package notify

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// standInFor answers for host (discord.com, hooks.slack.com) over TLS:
// the default transport, which the busy clients use, dials it instead,
// and refuses any other address.
func standInFor(t *testing.T, host string, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != host+":443" {
			return nil, fmt.Errorf("test: dialed %s", addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	standInTransport(t, tr)
	t.Cleanup(func() { tr.CloseIdleConnections(); srv.CloseClientConnections(); srv.Close() })
}

// busyCase is one stand-in webhook: busy (status, headers and body) for
// the first busyFor of the test or the first busyTries requests, then
// taking the message. delivered counts the messages it took.
type busyCase struct {
	name      string
	status    int
	header    map[string]string
	body      string
	busyFor   time.Duration
	busyTries int

	mu        sync.Mutex
	start     time.Time
	tries     int
	delivered int
}

func (c *busyCase) serve(w http.ResponseWriter, ok int, okBody string) {
	c.mu.Lock()
	c.tries++
	busy := c.tries <= c.busyTries || time.Since(c.start) < c.busyFor
	if !busy {
		c.delivered++
	}
	c.mu.Unlock()
	if !busy {
		w.WriteHeader(ok)
		io.WriteString(w, okBody)
		return
	}
	for k, v := range c.header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(c.status)
	io.WriteString(w, c.body)
}

func (c *busyCase) counts() (tries, delivered int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries, c.delivered
}

// retryLikeTheRunner sends one alert to line 0 of s and tries again after
// every gap while the failure is one TransientAt retries, as the runner
// does, at most tries times. It returns the last error.
func retryLikeTheRunner(s *Shoutrrr, gap time.Duration, tries int) error {
	var err error
	for i := 0; i < tries; i++ {
		if i > 0 {
			time.Sleep(gap)
		}
		if err = s.SendLine(context.Background(), 0, "watchglass: oven", "oven: pattern matched", nil); err == nil || !TransientAt(s.Lines()[0], err.Error()) {
			return err
		}
	}
	return err
}

// Discord that is rate limited or down gets an alert once. shoutrrr's own
// Discord sender kept trying in the background for minutes after
// watchglass gave up on the send at 10 s, so the alert watchglass sent
// again arrived twice.
func TestDiscordBusyGetsTheAlertOnce(t *testing.T) {
	cases := map[string]*busyCase{
		"111111111111111111": {name: "429 with Retry-After 12", status: 429, header: map[string]string{"Retry-After": "12"},
			body: `{"message": "You are being rate limited.", "retry_after": 12.0, "global": false}`, busyFor: 12 * time.Second},
		"222222222222222222": {name: "503 for 14 s", status: 503, body: "upstream connect error", busyFor: 14 * time.Second},
		"333333333333333333": {name: "403", status: 403, body: `{"message": "Invalid Webhook Token", "code": 50027}`, busyFor: time.Hour},
		"444444444444444444": {name: "404", status: 404, body: `{"message": "Unknown Webhook", "code": 10015}`, busyFor: time.Hour},
	}
	standInFor(t, "discord.com", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/") // /api/webhooks/ID/TOKEN
		if len(parts) < 5 || cases[parts[3]] == nil {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		cases[parts[3]].serve(w, http.StatusNoContent, "")
	})
	var wg sync.WaitGroup
	errs := map[string]error{}
	var mu sync.Mutex
	for id, c := range cases {
		c.start = time.Now()
		s, err := NewShoutrrr([]string{"discord://" + strings.Repeat("t", 68) + "@" + id})
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := retryLikeTheRunner(s, 10*time.Second, 4)
			mu.Lock()
			errs[id] = err
			mu.Unlock()
		}()
	}
	wg.Wait()
	// Long enough for any send still going on in the background to land.
	time.Sleep(4 * time.Second)
	for id, c := range cases {
		tries, delivered := c.counts()
		final := c.status == 403 || c.status == 404
		switch {
		case final && (errs[id] == nil || TransientAt("discord://"+id, errs[id].Error()) || tries != 1):
			t.Errorf("%s: %d requests, error %v; want one request and a final error", c.name, tries, errs[id])
		case !final && (delivered != 1 || errs[id] != nil):
			t.Errorf("%s: delivered %d times in %d requests, last error %v; want once", c.name, delivered, tries, errs[id])
		}
		if errs[id] != nil && strings.Contains(errs[id].Error(), "tttt") {
			t.Errorf("%s: the error shows the token: %v", c.name, errs[id])
		}
	}
}

// Send test notification is one try. When it says the test wasn't
// delivered, the test must not turn up later.
func TestDiscordTestNotDeliveredNeverArrives(t *testing.T) {
	c := &busyCase{name: "429 with Retry-After 12", status: 429, header: map[string]string{"Retry-After": "12"},
		body: `{"message": "You are being rate limited.", "retry_after": 12.0}`, busyTries: 1, start: time.Now()}
	standInFor(t, "discord.com", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		c.serve(w, http.StatusNoContent, "")
	})
	s, err := NewShoutrrr([]string{"discord://" + strings.Repeat("t", 68) + "@555555555555555555"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.SendLine(context.Background(), 0, "watchglass test", "test", nil)
	if err == nil {
		t.Fatal("the test went through at the first try")
	}
	if !strings.Contains(err.Error(), "429 Too Many Requests") {
		t.Errorf("error %q doesn't give the status", err)
	}
	time.Sleep(14 * time.Second)
	if _, delivered := c.counts(); delivered != 0 {
		t.Errorf("a test reported as not delivered arrived %d times afterwards", delivered)
	}
}

// Slack that is busy says so with a body; the alert is tried again and
// gets there once. A refused token or a removed webhook stays final.
func TestSlackBusyWithABodyIsTriedAgain(t *testing.T) {
	cases := map[string]*busyCase{
		"T00000001": {name: "500 rollup_error", status: 500, body: "rollup_error", busyTries: 1},
		"T00000002": {name: "429 rate_limited", status: 429, header: map[string]string{"Retry-After": "1"}, body: "rate_limited", busyTries: 1},
		"T00000003": {name: "Envoy's 503", status: 503, body: "upstream connect error or disconnect/reset before headers. reset reason: connection termination", busyTries: 1},
		"T00000004": {name: "403 invalid_token", status: 403, body: "invalid_token", busyTries: 9},
		"T00000005": {name: "404 no_service", status: 404, body: "no_service", busyTries: 9},
	}
	standInFor(t, "hooks.slack.com", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/") // /services/A/B/C
		if len(parts) < 5 || cases[parts[2]] == nil {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		cases[parts[2]].serve(w, http.StatusOK, "ok")
	})
	for a, c := range cases {
		s, err := NewShoutrrr([]string{"slack://hook:" + a + "-B00000000-" + strings.Repeat("x", 24) + "@webhook"})
		if err != nil {
			t.Fatal(err)
		}
		err = retryLikeTheRunner(s, 0, 3)
		tries, delivered := c.counts()
		if c.status == 403 || c.status == 404 {
			if err == nil || tries != 1 {
				t.Errorf("%s: %d requests, error %v; want one request and a final error", c.name, tries, err)
			}
			continue
		}
		if delivered != 1 || tries != 2 || err != nil {
			t.Errorf("%s: delivered %d times in %d requests, last error %v; want once at the second", c.name, delivered, tries, err)
		}
	}
	// What the page says about a busy Slack names the status.
	c := &busyCase{status: 500, body: "rollup_error", busyTries: 9}
	cases["T00000006"] = c
	s, _ := NewShoutrrr([]string{"slack://hook:T00000006-B00000000-" + strings.Repeat("x", 24) + "@webhook"})
	err := s.SendLine(context.Background(), 0, "t", "b", nil)
	if err == nil {
		t.Fatal("no error")
	}
	if got := Describe("slack://webhook", err.Error()); got != "slack://webhook answered HTTP 500" {
		t.Errorf("Describe = %q", got)
	}
	if !strings.Contains(err.Error(), "500 Internal Server Error (rollup_error)") {
		t.Errorf("error %q lost Slack's words", err)
	}
}

// The busy clients answer only for a status that means "not now"; any
// other answer reaches shoutrrr as it came.
func TestBusyHTTPPassesOtherAnswers(t *testing.T) {
	for _, code := range []int{200, 400, 401, 403, 404} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			io.WriteString(w, "body")
		}))
		for _, b := range []busyHTTP{{client: srv.Client(), final: true}, {client: srv.Client()}} {
			req, _ := http.NewRequest(http.MethodPost, srv.URL, nil)
			resp, err := b.Do(req)
			if err != nil {
				t.Fatalf("%d: %v", code, err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != code || string(body) != "body" {
				t.Errorf("%d (final %v): got %d %q", code, b.final, resp.StatusCode, body)
			}
		}
		srv.Close()
	}
	// No answer at all: Discord's client hands it over as a refusal without
	// the address; the others' pass the error on.
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:1/api/webhooks/1/secrettoken", nil)
	resp, err := busyHTTP{client: &http.Client{}, final: true}.Do(req)
	if err != nil || resp.StatusCode != 400 || strings.Contains(resp.Status, "secrettoken") {
		t.Errorf("final: %v, %+v", err, resp)
	}
	req, _ = http.NewRequest(http.MethodPost, "http://127.0.0.1:1/x", nil)
	if _, err := (busyHTTP{client: &http.Client{}}).Do(req); err == nil {
		t.Error("bodyless: no error for no answer")
	}
}

// Bark busy behind a proxy (an HTML 502, an empty 503, a 429 in words) is
// tried again and gets the alert once. Bark's sender reads only its own
// JSON, so these read as "decoding response" and were never tried again.
func TestBarkBusyIsTriedAgain(t *testing.T) {
	cases := map[string]*busyCase{
		"key1": {name: "502 from a proxy", status: 502, body: "<html>502 Bad Gateway</html>", busyTries: 1},
		"key2": {name: "503 empty", status: 503, busyTries: 1},
		"key3": {name: "429 in words", status: 429, body: "slow down", busyTries: 1},
		"key4": {name: "Bark's own 400", status: 400, body: `{"code":400,"message":"failed to get device token"}`, busyTries: 9},
	}
	standInFor(t, "bark.example", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		for key, c := range cases {
			if strings.Contains(string(body), `"`+key+`"`) {
				c.serve(w, http.StatusOK, `{"code":200,"message":"success"}`)
				return
			}
		}
		http.NotFound(w, r)
	})
	for key, c := range cases {
		s, err := NewShoutrrr([]string{"bark://:" + key + "@bark.example"})
		if err != nil {
			t.Fatal(err)
		}
		err = retryLikeTheRunner(s, 0, 3)
		tries, delivered := c.counts()
		if c.status == 400 {
			if err == nil || tries != 1 || delivered != 0 {
				t.Errorf("%s: %d requests, error %v; want one request and a final error", c.name, tries, err)
			}
			continue
		}
		if delivered != 1 || tries != 2 || err != nil {
			t.Errorf("%s: delivered %d times in %d requests, last error %v; want once at the second", c.name, delivered, tries, err)
		}
	}
	c := &busyCase{status: 502, body: "<html>502</html>", busyTries: 9}
	cases["key5"] = c
	s, _ := NewShoutrrr([]string{"bark://:key5@bark.example"})
	err := s.SendLine(context.Background(), 0, "t", "b", nil)
	if err == nil {
		t.Fatal("no error")
	}
	if got := Describe("bark://bark.example", err.Error()); got != "bark://bark.example answered HTTP 502" {
		t.Errorf("Describe = %q (%v)", got, err)
	}
}
