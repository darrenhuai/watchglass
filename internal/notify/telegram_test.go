package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
)

// standInTransport replaces the default transport, which the Telegram
// line's client uses, for one test. Nothing else in the package runs
// meanwhile (no test here is parallel), and nothing leaves this machine.
func standInTransport(t *testing.T, rt http.RoundTripper) {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = orig })
}

// telegramServer answers for api.telegram.org: the default transport
// dials it instead, and refuses any other address. With trust false its
// certificate isn't accepted.
func telegramServer(t *testing.T, trust bool, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshake
	srv.StartTLS()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != "api.telegram.org:443" {
			return nil, fmt.Errorf("test: dialed %s", addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: trust}
	standInTransport(t, tr)
	t.Cleanup(func() { tr.CloseIdleConnections(); srv.CloseClientConnections(); srv.Close() })
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// sendTelegram sends one alert to a Telegram line. A failure must not
// show any part of the bot token.
func sendTelegram(t *testing.T) error {
	t.Helper()
	secret := strings.Repeat("q", 35) // made here, so it reads as no one's token
	s, err := NewShoutrrr([]string{"telegram://123456789:" + secret + "@telegram?chats=1"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.SendLine(context.Background(), 0, "watchglass: oven", "camera down", nil)
	if err != nil {
		for _, text := range []string{err.Error(), Describe("telegram://telegram", err.Error())} {
			if strings.Contains(text, "qq") || strings.Contains(text, "123456789") || strings.Contains(text, "/bot") {
				t.Errorf("the failure shows the bot token or its address: %s", text)
			}
		}
	}
	return err
}

// A Telegram alert that didn't get there is a failure, tried again when
// the cause may clear by itself, whatever answered instead of Telegram.
func TestTelegramFailuresAreFailures(t *testing.T) {
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	for _, c := range []struct {
		name  string
		h     http.HandlerFunc
		sent  bool
		again bool
		words string // in the failure's text
	}{
		{"200 ok:true", answer(200, `{"ok":true,"result":{"message_id":7,"chat":{"id":1,"type":"private"},"date":1,"text":"x"}}`), true, false, ""},
		{"200 ok:false", answer(200, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`), false, true, "Internal Server Error"},
		{"200 ok:false, no description", answer(200, `{"ok":false}`), false, true, "isn't Telegram's"},
		{"200 with other JSON", answer(200, `{"login":"needed"}`), false, true, "isn't Telegram's"},
		{"200 null", answer(200, `null`), false, true, "isn't Telegram's"},
		{"200 empty", answer(200, ""), false, true, "isn't Telegram's"},
		{"200 HTML (a Wi-Fi login page)", answer(200, "<html>log in</html>"), false, true, "isn't Telegram's"},
		{"200 with more than any answer", answer(200, `{"ok":true,"result":"`+strings.Repeat("x", telegramAnswerMax)+`"}`), false, true, "isn't Telegram's"},
		{"302 to a login page", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/login") {
				_, _ = io.WriteString(w, "<html>log in</html>")
				return
			}
			http.Redirect(w, r, "/login?from="+r.URL.Path, http.StatusFound)
		}, false, true, "isn't Telegram's"},
		{"a redirect loop", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
		}, false, false, "redirects"},
		{"a redirect to a bad address", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://api.telegram.org:x"+r.URL.Path)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, false, false, "Location"},
		{"400", answer(400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`), false, false, "chat not found"},
		{"401", answer(401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`), false, false, "Unauthorized"},
		{"429", answer(429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 35"}`), false, true, "Too Many Requests"},
		{"502 ok:false", answer(502, `{"ok":false,"error_code":502,"description":"Bad Gateway"}`), false, true, "Bad Gateway"},
		{"502 with other JSON", answer(502, `{"message":"An invalid response was received from the upstream server"}`), false, true, "status 502"},
		{"502 HTML", answer(502, "<html>502 Bad Gateway</html>"), false, true, "status 502"},
		{"503 empty", answer(503, ""), false, true, "status 503"},
		{"504 HTML", answer(504, "<html>504</html>"), false, true, "status 504"},
		{"hangs up before answering", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}, false, true, "EOF"},
		{"hangs up in the answer", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "500")
			_, _ = io.WriteString(w, `{"ok":true,`)
			panic(http.ErrAbortHandler)
		}, false, true, "EOF"},
	} {
		t.Run(c.name, func(t *testing.T) {
			telegramServer(t, true, c.h)
			checkTelegram(t, sendTelegram(t), c.sent, c.again, c.words)
		})
	}

	// A router answering for Telegram while the line is down has a
	// certificate of its own: the alert is tried again.
	t.Run("a certificate that isn't trusted", func(t *testing.T) {
		telegramServer(t, false, answer(200, `{"ok":true,"result":{}}`))
		checkTelegram(t, sendTelegram(t), false, true, "certificate")
	})
	for _, c := range []struct {
		name  string
		err   error
		words string
	}{
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "refused"},
		{"no such host", &net.DNSError{Err: "no such host", Name: "api.telegram.org", IsNotFound: true}, "no such host"},
		{"the proxy answers with an error", errors.New("Bad Gateway"), "Bad Gateway"},
		{"timed out", context.DeadlineExceeded, "deadline exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			standInTransport(t, roundTrip(func(*http.Request) (*http.Response, error) { return nil, c.err }))
			checkTelegram(t, sendTelegram(t), false, true, c.words)
		})
	}
}

func checkTelegram(t *testing.T, err error, sent, again bool, words string) {
	t.Helper()
	switch {
	case sent && err != nil:
		t.Errorf("a message Telegram took is reported as failed: %v", err)
	case sent:
	case err == nil:
		t.Error("reported as sent")
	default:
		if got := TransientAt("telegram://telegram", err.Error()); got != again {
			t.Errorf("tried again = %v, want %v: %v", got, again, err)
		}
		// A failure never reads like a success.
		short, said := ShortCauseAt("telegram://telegram", err.Error()), Describe("telegram://telegram", err.Error())
		if strings.Contains(short, "HTTP 2") || strings.Contains(said, "HTTP 2") {
			t.Errorf("a failure reads %q (%q)", said, short)
		}
		if words == "isn't Telegram's" && short != telegramNotItsAnswer {
			t.Errorf("short cause = %q, want %q", short, telegramNotItsAnswer)
		}
		// Connection errors come in the operating system's own words.
		if !strings.Contains(err.Error(), words) && ShortCauseAt("telegram://telegram", err.Error()) != "connection "+words {
			t.Errorf("failure %q doesn't say %q", err, words)
		}
	}
}

// A webhook line and a Matrix line with an access token keep shoutrrr's
// own clients (Discord, Slack and PagerDuty have busyHTTP, busy.go).
func TestOnlyTelegramAndMatrixLoginsHaveTheirOwnClient(t *testing.T) {
	hits := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { hits <- r.URL.Path }))
	defer srv.Close()
	// A webhook that answers without "ok": true still took the alert.
	s, err := NewShoutrrr([]string{"generic+" + srv.URL + "/hook", "matrix://:token@127.0.0.1:1/?rooms=!a:b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendLine(context.Background(), 0, "t", "b", nil); err != nil {
		t.Errorf("webhook: %v", err)
	}
	if got := <-hits; got != "/hook" {
		t.Errorf("hit %s", got)
	}
	if s.targets[1].login != nil {
		t.Error("a Matrix line with an access token has a login")
	}
}
