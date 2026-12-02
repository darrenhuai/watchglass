package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const matrixPassword = "kettle-hat-91"

// homeserver is just enough of a Matrix homeserver for a login and a
// message. As the Matrix specification allows, a new login on a device
// ends that device's earlier one.
type homeserver struct {
	srv *httptest.Server

	mu       sync.Mutex
	down     bool              // connections are dropped as they come in
	requests int               // of any kind
	conns    int               // connections taken
	logins   []string          // each login's device, successful or not
	refuse   http.HandlerFunc  // answers logins instead, when set
	hold     chan struct{}     // logins wait for it, when set
	waiting  chan struct{}     // a login that waits says so
	tokens   map[string]string // device -> the one token that works
	sent     []string          // message bodies
	auth     []string          // every Authorization header
}

type droppingListener struct {
	net.Listener
	h *homeserver
}

func (l droppingListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		l.h.mu.Lock()
		down := l.h.down
		l.h.conns++
		l.h.mu.Unlock()
		if !down {
			return c, nil
		}
		c.Close()
	}
}

func newHomeserver(t *testing.T) *homeserver {
	t.Helper()
	h := &homeserver{tokens: map[string]string{}, waiting: make(chan struct{}, 10)}
	h.srv = httptest.NewUnstartedServer(http.HandlerFunc(h.serve))
	h.srv.Listener = droppingListener{h.srv.Listener, h}
	h.srv.Config.SetKeepAlivesEnabled(false) // so down also ends what is open
	h.srv.Start()
	t.Cleanup(h.srv.Close)
	return h
}

// url is a Matrix line for user, different for each room.
func (h *homeserver) url(user, room string) string {
	return "matrix://" + user + ":" + matrixPassword + "@" + strings.TrimPrefix(h.srv.URL, "http://") + "/?rooms=!" + room + ":home&disableTLS=yes"
}

func (h *homeserver) set(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn()
}

func (h *homeserver) counts() (requests, logins, sent int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.requests, len(h.logins), len(h.sent)
}

func (h *homeserver) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.requests++
	if a := r.Header.Get("Authorization"); a != "" {
		h.auth = append(h.auth, a)
	}
	refuse, hold := h.refuse, h.hold
	h.mu.Unlock()
	answer := func(code int, v map[string]any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	if strings.HasSuffix(r.URL.Path, "/login") {
		if r.Method == http.MethodGet {
			answer(200, map[string]any{"flows": []map[string]string{{"type": "m.login.password"}}})
			return
		}
		var login struct {
			Password string `json:"password"`
			DeviceID string `json:"device_id"`
		}
		_ = json.Unmarshal(body, &login)
		h.mu.Lock()
		h.logins = append(h.logins, login.DeviceID)
		n := len(h.logins)
		h.mu.Unlock()
		if hold != nil {
			h.waiting <- struct{}{}
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		if refuse != nil {
			refuse(w, r)
			return
		}
		if login.Password != matrixPassword {
			answer(403, map[string]any{"errcode": "M_FORBIDDEN", "error": "Invalid username or password"})
			return
		}
		token := fmt.Sprintf("access-%d", n)
		h.set(func() { h.tokens[login.DeviceID] = token })
		answer(200, map[string]any{"access_token": token, "device_id": login.DeviceID, "user_id": "@a:home"})
		return
	}
	h.mu.Lock()
	good := false
	for _, token := range h.tokens {
		good = good || r.Header.Get("Authorization") == "Bearer "+token
	}
	if good {
		var msg struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(body, &msg)
		h.sent = append(h.sent, msg.Body)
	}
	h.mu.Unlock()
	if !good {
		answer(401, map[string]any{"errcode": "M_UNKNOWN_TOKEN", "error": "Unknown access token"})
		return
	}
	answer(200, map[string]any{"event_id": "$1"})
}

func newLines(t *testing.T, urls ...string) *Shoutrrr {
	t.Helper()
	s, err := NewShoutrrr(urls)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// failed is err's text, which must not show the password, and whether the
// alert is tried again.
func failed(t *testing.T, s *Shoutrrr, err error) (string, bool) {
	t.Helper()
	if err == nil {
		t.Fatal("reported as sent")
	}
	if strings.Contains(err.Error(), matrixPassword) {
		t.Errorf("the failure shows the password: %v", err)
	}
	return err.Error(), TransientAt(s.Lines()[0], err.Error())
}

// Checking a Matrix line and making its sender test its form, options and
// all, and don't contact the server.
func TestCheckingAMatrixLineContactsNoServer(t *testing.T) {
	h := newHomeserver(t)
	line := h.url("check", "a")
	if p := Check(line); p != nil {
		t.Errorf("Check: %s", p.Reason)
	}
	newLines(t, line, line)
	host := strings.TrimPrefix(h.srv.URL, "http://")
	for _, c := range []struct{ url, reason string }{
		{"matrix://check@" + host + "/?rooms=!a:home", "password or access token is required"},
		{"matrix://check:" + matrixPassword + "@/?rooms=!a:home", "host is required"},
		{"matrix://check:" + matrixPassword + "@" + host + "/?disableTLS=perhaps", "The matrix URL doesn't work"},
		{"matrix://check:" + matrixPassword + "@" + host + "/?nosuchoption=1", "The matrix URL has an option it doesn't take: nosuchoption."},
	} {
		p := Check(c.url)
		if p == nil {
			t.Errorf("Check(%s) = nil, want %q", Redact(c.url), c.reason)
			continue
		}
		if !strings.Contains(p.Reason, c.reason) || strings.Contains(p.Reason, matrixPassword) {
			t.Errorf("Check(%s) = %q, want %q", Redact(c.url), p.Reason, c.reason)
		}
		if _, err := NewShoutrrr([]string{c.url}); err == nil {
			t.Errorf("NewShoutrrr took %s, which Check refuses", Redact(c.url))
		}
	}
	h.set(func() {
		if h.conns != 0 || h.requests != 0 {
			t.Errorf("the server saw %d connections and %d requests, want none", h.conns, h.requests)
		}
	})
}

// A homeserver that is down when the sender is made costs only its own
// line a failed send, which is tried again. Once a login worked, it is
// used for every later message.
func TestMatrixServerDownAtTheStart(t *testing.T) {
	h := newHomeserver(t)
	h.set(func() { h.down = true })
	s := newLines(t, h.url("down", "a"))
	msg, again := failed(t, s, s.SendLine(context.Background(), 0, "t", "first", nil))
	if !again {
		t.Errorf("not tried again: %s", msg)
	}
	h.set(func() { h.down = false })
	for _, body := range []string{"first", "second", "third"} {
		if err := s.SendLine(context.Background(), 0, "t", body, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, logins, sent := h.counts(); logins != 1 || sent != 3 {
		t.Errorf("%d logins for %d messages, want 1 for 3", logins, sent)
	}
	h.set(func() {
		if !strings.Contains(h.sent[0], "first") {
			t.Errorf("message = %q", h.sent[0])
		}
		for _, a := range h.auth {
			if a != "Bearer access-1" {
				t.Errorf("a request carried %q, want the login's token only", a)
			}
		}
	})
}

// What a refused login says, and whether the alert is tried again, comes
// from the server's status, whatever its words.
func TestMatrixLoginRefused(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		again  bool
	}{
		{401, `{"errcode":"M_UNAUTHORIZED","error":"Service unavailable to you"}`, false},
		{403, `{"errcode":"M_FORBIDDEN","error":"Invalid username or password"}`, false},
		{404, `<html>not here</html>`, false},
		{429, `{"errcode":"M_LIMIT_EXCEEDED","error":"Too Many Requests","retry_after_ms":300000}`, true},
		{429, `{"errcode":"M_LIMIT_EXCEEDED","error":"Slow down"}`, true},
		{500, `{"errcode":"M_UNKNOWN","error":"Something went wrong"}`, true},
		{502, `<html>502 Bad Gateway</html>`, true},
	} {
		h := newHomeserver(t)
		h.set(func() {
			h.refuse = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}
		})
		s := newLines(t, h.url("refused", "a"))
		msg, again := failed(t, s, s.SendLine(context.Background(), 0, "t", "b", nil))
		if again != c.again {
			t.Errorf("%d %s: tried again = %v, want %v (%s)", c.status, c.body, again, c.again, msg)
		}
		if got, want := ShortCauseAt(s.Lines()[0], msg), fmt.Sprintf("HTTP %d", c.status); got != want {
			t.Errorf("short cause = %q, want %q", got, want)
		}
		// The next send tries again, and works once the server takes it.
		h.set(func() { h.refuse = nil })
		if err := s.SendLine(context.Background(), 0, "t", "b", nil); err != nil {
			t.Errorf("after %d: %v", c.status, err)
		}
	}
	// A wrong password, as the server answers it.
	h := newHomeserver(t)
	wrong := strings.Replace(h.url("refused", "a"), matrixPassword, "not-"+matrixPassword, 1)
	s := newLines(t, wrong)
	if msg, again := failed(t, s, s.SendLine(context.Background(), 0, "t", "b", nil)); again || !strings.Contains(msg, "status 403") {
		t.Errorf("wrong password: tried again = %v, %s", again, msg)
	}
}

// A server that takes the request and never answers: the send ends with
// the caller's time, nothing is locked meanwhile, the other lines' alerts
// go out, and the login that was under way is the one used afterwards.
func TestMatrixLoginThatHangs(t *testing.T) {
	h := newHomeserver(t)
	hold := make(chan struct{})
	h.set(func() { h.hold = hold })
	hook := make(chan struct{}, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hook <- struct{}{} }))
	defer srv.Close()
	s := newLines(t, h.url("hang", "a"), "generic+"+srv.URL+"/hook", h.url("another", "a"))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.SendLine(ctx, 0, "t", "b", nil) }()
	<-h.waiting
	// The login hangs now, and another line's alert still goes out.
	if err := s.SendLine(context.Background(), 1, "t", "b", nil); err != nil {
		t.Errorf("the webhook beside it: %v", err)
	}
	<-hook
	// So does another account's login, on the same server.
	h.set(func() { h.hold = nil })
	if err := s.SendLine(context.Background(), 2, "t", "b", nil); err != nil {
		t.Errorf("another account: %v", err)
	}
	cancel()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("the hanging line = %v, want it to end with its context", err)
	}
	_, before, _ := h.counts()
	close(hold)
	if err := s.SendLine(context.Background(), 0, "t", "b", nil); err != nil {
		t.Errorf("after the server answered: %v", err)
	}
	if _, after, sent := h.counts(); after != before || sent != 2 {
		t.Errorf("logins %d -> %d, %d messages, want the first login used", before, after, sent)
	}
}

// waitingCtx tells when get has joined a login and waits for it: Done is
// what it asks for next.
type waitingCtx struct {
	context.Context
	joined chan struct{}
}

func (c waitingCtx) Done() <-chan struct{} {
	c.joined <- struct{}{}
	return nil
}

// Sends that come while a login is under way wait for it and share how it
// ends: a server that limits logins isn't asked again at once.
func TestMatrixSendsAtOnceLogInOnce(t *testing.T) {
	for _, works := range []bool{true, false} {
		h := newHomeserver(t)
		hold := make(chan struct{})
		h.set(func() {
			h.hold = hold
			if !works {
				h.refuse = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
			}
		})
		// One watch's line, and another watch's for another room.
		user := fmt.Sprintf("once-%v", works)
		a, b := newLines(t, h.url(user, "a")), newLines(t, h.url(user, "b"))
		login := a.targets[0].login
		if login != b.targets[0].login {
			t.Fatal("two lines for one account have a login each")
		}
		errs := make(chan error, 7)
		go func() { errs <- a.SendLine(context.Background(), 0, "t", "b", nil) }()
		<-h.waiting // the login is under way, and held
		ctx := waitingCtx{context.Background(), make(chan struct{})}
		for range 6 {
			go func() {
				token, err := login.get(ctx, "")
				if err == nil && token != "access-1" {
					err = fmt.Errorf("token %q", token)
				}
				errs <- err
			}()
		}
		for range 6 {
			<-ctx.joined
		}
		close(hold)
		for range 7 {
			if err := <-errs; works != (err == nil) {
				t.Errorf("works = %v, but a send ended with %v", works, err)
			}
		}
		if _, logins, _ := h.counts(); logins != 1 {
			t.Errorf("works = %v: %d logins, want 1", works, logins)
		}
		if !works {
			continue
		}
		// Sends at once, after the login and before it alike.
		h.set(func() { h.hold, h.tokens = nil, map[string]string{} })
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := []*Shoutrrr{a, b}[i%2].SendLine(context.Background(), 0, "t", "b", nil); err != nil {
					t.Errorf("sends at once: %v", err)
				}
			}()
		}
		wg.Wait()
		if _, logins, sent := h.counts(); logins != 2 || sent != 9 {
			t.Errorf("%d logins for %d messages, want 2 for 9", logins, sent)
		}
	}
}

// Four watches with one account on a homeserver that ends a device's
// earlier login and takes one login: all of them send, again and again.
func TestMatrixWatchesShareOneLogin(t *testing.T) {
	h := newHomeserver(t)
	var watches []*Shoutrrr
	for i := range 4 {
		watches = append(watches, newLines(t, h.url("shared", fmt.Sprintf("room%d", i))))
	}
	for round := range 2 {
		for i, s := range watches {
			if err := s.SendLine(context.Background(), 0, "t", "b", nil); err != nil {
				t.Errorf("round %d, watch %d: %v", round, i, err)
			}
			h.set(func() {
				h.refuse = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
			})
		}
	}
	if _, logins, sent := h.counts(); logins != 1 || sent != 8 {
		t.Errorf("%d logins for %d messages, want 1 for 8", logins, sent)
	}
}

// A login the server has ended is made again, and the message still goes
// out, once. Two lines that find out together share the new login.
func TestMatrixLoginEndedByTheServer(t *testing.T) {
	h := newHomeserver(t)
	a, b := newLines(t, h.url("ended", "a")), newLines(t, h.url("ended", "b"))
	if err := a.SendLine(context.Background(), 0, "t", "one", nil); err != nil {
		t.Fatal(err)
	}
	h.set(func() { h.tokens = map[string]string{} })
	for _, s := range []*Shoutrrr{a, b} {
		if err := s.SendLine(context.Background(), 0, "t", "two", nil); err != nil {
			t.Errorf("after the login ended: %v", err)
		}
	}
	if _, logins, sent := h.counts(); logins != 2 || sent != 3 {
		t.Errorf("%d logins for %d messages, want 2 for 3", logins, sent)
	}
	h.set(func() {
		if len(h.logins) == 2 && h.logins[0] != h.logins[1] {
			t.Errorf("the second login is a new device: %v", h.logins)
		}
		h.tokens = map[string]string{}
		h.refuse = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	})
	// The new login fails: so does the send, and it is tried again.
	if msg, again := failed(t, a, a.SendLine(context.Background(), 0, "t", "three", nil)); !again {
		t.Errorf("not tried again: %s", msg)
	}
	h.set(func() { h.refuse = nil })
	if err := a.SendLine(context.Background(), 0, "t", "three", nil); err != nil {
		t.Errorf("once it works again: %v", err)
	}
}

// A panic while logging in fails that send, and nothing else.
func TestMatrixLoginPanic(t *testing.T) {
	h := newHomeserver(t)
	s := newLines(t, h.url("panic", "a"))
	standInTransport(t, roundTrip(func(*http.Request) (*http.Response, error) { panic("boom") }))
	if msg, again := failed(t, s, s.SendLine(context.Background(), 0, "t", "b", nil)); again || !strings.Contains(msg, "please report it") {
		t.Errorf("tried again = %v: %s", again, msg)
	}
}
