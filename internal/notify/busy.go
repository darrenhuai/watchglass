package notify

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// busyHTTP sends for the lines whose shoutrrr sender handles a busy answer
// (HTTP 429, 408 or 5xx) badly, so watchglass sees it and tries again once
// on its own schedule (TransientAt, internal/runner/retry.go).
//
// shoutrrr v0.17.1's Discord sender tries a 429 or a 5xx again by itself
// for up to 5 minutes, long after the router gave up on it at 10 s. The
// runner then sends the alert again, and Discord can get it twice; a Test
// reported as not delivered can still arrive. For Discord (final) busyHTTP
// hands shoutrrr the answer as a 400, which it doesn't try again, with the
// real status line, so the error still says it ("unexpected response
// status code: 503 Service Unavailable"). A request that gets no answer is
// handed over the same way, or Discord would try that again too.
//
// The Slack and PagerDuty senders report a busy answer that has a body by
// the body alone ("rollup_error", "rate_limited"), without the status, so
// TransientAt can't tell it was busy and the alert is never tried again.
// For them busyHTTP keeps the status and drops the body, and they say the
// code ("webhook status failure: 500 Internal Server Error (rollup_error)",
// "HTTP 503").
//
// The Bark sender reads the code from the answer's JSON and nothing else,
// so a busy answer that isn't Bark's JSON (a proxy's 502 page) read as
// "decoding response: invalid character" and was never tried again. For
// it (code) busyHTTP answers with the code in Bark's JSON, and it says
// "unexpected status code: 503".
type busyHTTP struct {
	client *http.Client
	final  bool // answer busy as 400, for a sender that retries anything else itself
	code   bool // put the code in the body as Bark's JSON, for a sender that reads only that
}

// busyTimeout is a second less than the router's 10 s, so a slow answer is
// a timeout watchglass sees, not a send still going on after it was
// reported as failed and then getting through.
const busyTimeout = 9 * time.Second

// The clients have no transport of their own, so they use the default one
// and HTTPS_PROXY works, as without them.
var (
	discordClient = busyHTTP{client: &http.Client{Timeout: busyTimeout}, final: true}
	bodylessBusy  = busyHTTP{client: &http.Client{Timeout: busyTimeout}}
	barkClient    = busyHTTP{client: &http.Client{Timeout: busyTimeout}, code: true}
)

// busyBodyMax is as much of a busy answer's body as is read, for the few
// words it may carry.
const busyBodyMax = 512

func (b busyHTTP) Do(req *http.Request) (*http.Response, error) {
	resp, err := b.client.Do(req)
	if err != nil {
		if !b.final {
			return nil, err
		}
		// A *url.Error quotes the address, and the token is in it.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return busyAnswer(req, http.StatusBadRequest, err.Error()), nil
	}
	if !busyStatus(resp.StatusCode) {
		return resp, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, busyBodyMax))
	resp.Body.Close()
	status := resp.Status
	if status == "" {
		status = strconv.Itoa(resp.StatusCode) + " " + http.StatusText(resp.StatusCode)
	}
	// The status line comes first, as StatusCode reads it ("503 Service
	// Unavailable"); a short plain-text reason follows it. An HTML page or
	// JSON says nothing a person reading a status line needs.
	if s := strings.TrimSpace(strings.SplitN(string(body), "\n", 2)[0]); s != "" && !strings.ContainsAny(s, "<{") {
		status += " (" + clipCause(s) + ")"
	}
	code := resp.StatusCode
	if b.final {
		code = http.StatusBadRequest
	}
	answer := busyAnswer(req, code, status)
	if b.code {
		answer.Header.Set("Content-Type", "application/json")
		answer.Body = io.NopCloser(strings.NewReader(`{"code":` + strconv.Itoa(resp.StatusCode) + `}`))
	}
	return answer, nil
}

// busyStatus is an answer that means "not now": TransientAt tries these
// again.
func busyStatus(code int) bool {
	return code >= 500 || code == http.StatusTooManyRequests || code == http.StatusRequestTimeout
}

// busyAnswer is an answer with code and status and no body.
func busyAnswer(req *http.Request, code int, status string) *http.Response {
	return &http.Response{
		Status: status, StatusCode: code,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:  http.Header{},
		Body:    io.NopCloser(bytes.NewReader(nil)),
		Request: req,
	}
}
