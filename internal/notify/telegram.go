package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// telegramHTTP sends for telegram:// lines. shoutrrr v0.17.1 reports a
// failure only when Telegram refuses the message in its own JSON with an
// HTTP error status. A request that gets no answer (connection refused, no
// such host, a certificate it doesn't trust), or any other answer (a 502
// page), counts as sent, so the alert would be lost and never tried again.
// telegramHTTP lets an answer through only when it is Telegram's own "ok":
// true. It hands everything else to shoutrrr as a refusal, which comes
// back as an error like any other service's. shoutrrr v0.22.0 returns the
// request's error itself, so this can go after a tested update to it.
type telegramHTTP struct{ client *http.Client }

// telegramClient has no transport of its own, so it uses the default one
// and HTTPS_PROXY works, as without it.
var telegramClient = telegramHTTP{&http.Client{Timeout: 10 * time.Second}}

// telegramAnswerMax is more than any answer to sendMessage. A longer one
// isn't Telegram's.
const telegramAnswerMax = 1 << 20

// telegramNotItsAnswer is the reason when something took the request and
// answered with a success that isn't Telegram's JSON: most likely a Wi-Fi
// login page or a proxy. It isn't tried again (TransientAt): whatever
// answered will answer the same way until someone deals with it.
const telegramNotItsAnswer = "a page that isn't Telegram's (a Wi-Fi login or a proxy?)"

func (t telegramHTTP) Do(req *http.Request) (*http.Response, error) {
	resp, err := t.client.Do(req)
	if err != nil {
		// A *url.Error quotes the address, and the bot token is in it.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return telegramRefusal(req, err.Error()), nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, telegramAnswerMax))
	resp.Body.Close()
	if err != nil {
		return telegramRefusal(req, err.Error()), nil
	}
	var answer struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	switch err := json.Unmarshal(body, &answer); {
	case (err != nil || !answer.OK && answer.Description == "") && resp.StatusCode < 300:
		// "HTTP 200" would read like a success to whoever sees it.
		return telegramRefusal(req, telegramNotItsAnswer), nil
	case err != nil, !answer.OK && answer.Description == "":
		return telegramRefusal(req, fmt.Sprintf("status %d", resp.StatusCode)), nil
	case !answer.OK:
		return telegramRefusal(req, answer.Description), nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// telegramRefusal is the answer Telegram gives when it refuses a message,
// with why as its reason.
func telegramRefusal(req *http.Request, why string) *http.Response {
	body, _ := json.Marshal(map[string]any{"ok": false, "description": why})
	return &http.Response{
		Status: "502 Bad Gateway", StatusCode: http.StatusBadGateway,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:  http.Header{"Content-Type": {"application/json"}},
		Body:    io.NopCloser(bytes.NewReader(body)),
		Request: req,
	}
}
