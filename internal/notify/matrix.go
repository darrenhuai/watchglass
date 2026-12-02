package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/matrix"
)

// A Matrix line with a user and a password has to log in before it can
// send. shoutrrr logs in as soon as a sender is made for the line, so a
// homeserver that was down, slow or limiting logins when a watch started
// kept the watch from starting at all, and checking the line logged in
// too. watchglass logs in at the first send instead: the line's sender is
// made from its access token form (matrixSenderURL), which contacts
// nothing, and its requests go through matrixHTTP, which puts in the
// token of a login made when it is first needed. A failed login is a
// failed send, tried again like any other (TransientAt).
//
// The login is shared by every line with the same server, user and
// password, in every watch and in Send test notification. shoutrrr gives
// the homeserver the same device for each of them, and a homeserver may
// end a device's earlier login when it logs in again (the Matrix
// specification allows it, and some do). With a login each, one watch's
// first alert would end another's login, and that one's next alert would
// be refused and not tried again. A login ended by something else
// (another watchglass with the same user, an administrator) is made again
// when the server turns its token down, and the message goes out with the
// new one.

// matrixUser is u parsed, when it is a Matrix URL that logs in with a
// user and a password, not one with an access token.
func matrixUser(u string) (*url.URL, bool) {
	p, err := url.Parse(strings.TrimSpace(u))
	if err != nil || !strings.EqualFold(p.Scheme, matrix.Scheme) || p.User.Username() == "" {
		return nil, false
	}
	return p, true
}

// checkURL is the URL to check u's form with: u itself, or, for a Matrix
// URL that logs in, the same without its user. shoutrrr tests everything
// else in it (the password, the host, each option) and contacts nothing.
func checkURL(u string) string {
	p, ok := matrixUser(u)
	if !ok {
		return u
	}
	if pass, has := p.User.Password(); has {
		p.User = url.UserPassword("", pass)
	} else {
		p.User = nil // refused either way: a password is required
	}
	return p.String()
}

// matrixSenderURL is p with a placeholder for its access token, which
// matrixHTTP replaces in every request, so the password is never sent as
// one.
func matrixSenderURL(p *url.URL) string {
	u := *p
	u.User = url.UserPassword("", "token")
	return u.String()
}

// matrixLogin is one Matrix account's login, shared by every line that
// uses it (matrixLoginFor).
type matrixLogin struct {
	url *url.URL // matrix://USER:PASSWORD@HOST with disableTLS, nothing else
	hc  *http.Client

	mu    sync.Mutex
	token string
	cur   *matrixAttempt // the login under way, if any
}

// matrixAttempt is one login under way. done is closed when it ended, and
// token and err are its outcome from then on.
type matrixAttempt struct {
	done  chan struct{}
	token string
	err   error
}

// matrixLogins holds each account's login by its URL, for as long as
// watchglass runs, as internal/source keeps each camera's login.
var matrixLogins sync.Map // string -> *matrixLogin

// matrixTimeout bounds each request, and a send's wait for a login, as
// shoutrrr's own limits do.
const matrixTimeout = 10 * time.Second

// matrixLoginFor is the login for p's account.
func matrixLoginFor(p *url.URL) *matrixLogin {
	u := &url.URL{Scheme: matrix.Scheme, User: p.User, Host: p.Host, Path: "/"}
	q := url.Values{}
	for k, vs := range p.Query() {
		if strings.EqualFold(k, "disableTLS") && len(vs) > 0 {
			q.Set("disableTLS", vs[0])
		}
	}
	u.RawQuery = q.Encode()
	// No transport of its own: the default one, so HTTPS_PROXY works.
	l, _ := matrixLogins.LoadOrStore(u.String(), &matrixLogin{url: u, hc: &http.Client{Timeout: matrixTimeout}})
	return l.(*matrixLogin)
}

// get is the account's access token, after logging in when there is none
// yet. refused is a token the server has turned down, which is never
// returned again ("" when there is none). Calls that come while a login
// is under way wait for that one and share its outcome, a failure
// included. A login that outlasts ctx goes on, and a later send uses it.
// Nothing is locked while a login runs.
func (l *matrixLogin) get(ctx context.Context, refused string) (string, error) {
	l.mu.Lock()
	if l.cur == nil {
		if l.token != "" && l.token != refused {
			defer l.mu.Unlock()
			return l.token, nil
		}
		l.token = ""
		l.cur = &matrixAttempt{done: make(chan struct{})}
		go l.login(l.cur)
	}
	a := l.cur
	l.mu.Unlock()
	select {
	case <-a.done:
		return a.token, a.err
	case <-ctx.Done():
		return "", fmt.Errorf("logging in: %w", ctx.Err())
	}
}

// login runs one login for get. It has its own goroutine, where a panic
// would end watchglass, so one is the login's error instead.
func (l *matrixLogin) login(a *matrixAttempt) {
	defer func() {
		if v := recover(); v != nil {
			a.token, a.err = "", fmt.Errorf("logging in crashed; this is a bug in watchglass, please report it (%v)", v)
		}
		l.mu.Lock()
		l.token, l.cur = a.token, nil
		l.mu.Unlock()
		close(a.done)
	}()
	a.token, a.err = l.try()
}

// try logs in once, through shoutrrr (so with the login and the device it
// has always used), and returns the access token. The server's status
// leads the error's text, since its words alone ("Invalid username or
// password") don't always say whether another try may work.
func (l *matrixLogin) try() (string, error) {
	c := &matrixLoginHTTP{hc: l.hc}
	s := &matrix.Service{}
	s.SetHTTPClient(c)
	if err := s.Initialize(l.url, nil); err != nil {
		if c.status >= http.StatusBadRequest {
			return "", fmt.Errorf("status %d: %w", c.status, err)
		}
		return "", err
	}
	if c.token == "" {
		return "", errors.New("failed to log in: the server's answer has no access token")
	}
	return c.token, nil
}

// matrixLoginHTTP makes a login's requests. It keeps the access token
// from the answer, which shoutrrr keeps to itself, and the last answer's
// status.
type matrixLoginHTTP struct {
	hc     *http.Client
	status int
	token  string
}

func (c *matrixLoginHTTP) Do(req *http.Request) (*http.Response, error) {
	c.status = 0
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	c.status = resp.StatusCode
	if req.Method != http.MethodPost || resp.StatusCode >= http.StatusBadRequest {
		return resp, nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(body, &answer) // shoutrrr reports what it can't read
	c.token = answer.AccessToken
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// matrixHTTP sends the requests of a line that logs in, with its login's
// access token. When the server turns the token down (HTTP 401), it logs
// in again, once, unless another line has meanwhile, and sends the
// request again.
type matrixHTTP struct{ login *matrixLogin }

func (m matrixHTTP) Do(req *http.Request) (*http.Response, error) {
	token, err := m.login.get(req.Context(), "")
	if err != nil {
		return nil, err
	}
	resp, err := m.send(req, token)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// Read to its end (a short error), so the connection is used again.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if token, err = m.login.get(req.Context(), token); err != nil {
		return nil, err
	}
	again := req.Clone(req.Context())
	if req.GetBody != nil {
		if again.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	return m.send(again, token)
}

func (m matrixHTTP) send(req *http.Request, token string) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+token)
	return m.login.hc.Do(req)
}
