package notify

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestSendPostsToGenericWebhook(t *testing.T) {
	bodyCh := make(chan string, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodyCh <- string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	// shoutrrr's generic service; "generic+http" targets a plain-HTTP webhook.
	url := "generic+" + ts.URL + "/hook"
	n, err := NewShoutrrr([]string{url})
	if err != nil {
		t.Fatalf("NewShoutrrr: %v", err)
	}
	if err := n.Send(context.Background(), "watchglass: printer-lcd", "pattern matched — PRINT COMPLETE"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case got := <-bodyCh:
		if !strings.Contains(got, "PRINT COMPLETE") {
			t.Errorf("webhook body = %q, want it to contain the message", got)
		}
	default:
		t.Fatal("webhook was never called")
	}
}

func TestNewShoutrrrRejectsBadURL(t *testing.T) {
	if _, err := NewShoutrrr([]string{"not-a-scheme"}); err == nil {
		t.Fatal("expected error for invalid notification URL")
	}
}

func TestNtfyURLPartitioning(t *testing.T) {
	n, err := NewShoutrrr([]string{
		"ntfy://ntfy.example/topic",
		"ntfys://ntfy.example/secure",
		"ntfy+http://127.0.0.1:8099/local",
		"generic+https://example.com/hook",
	})
	if err != nil {
		t.Fatalf("NewShoutrrr: %v", err)
	}
	var ntfy []string
	for _, tg := range n.targets {
		if tg.ntfy != "" {
			ntfy = append(ntfy, tg.ntfy)
		} else if tg.sender == nil {
			t.Errorf("line %d has neither an ntfy endpoint nor a router", tg.line)
		}
	}
	want := []string{
		"https://ntfy.example/topic",
		"https://ntfy.example/secure",
		"http://127.0.0.1:8099/local",
	}
	if !reflect.DeepEqual(ntfy, want) {
		t.Errorf("ntfy targets = %v, want %v", ntfy, want)
	}
	if len(n.targets) != 4 || n.targets[3].line != 4 || n.targets[3].label != "generic+https://example.com" {
		t.Errorf("targets = %+v, want 4 in list order with labels", n.targets)
	}
}

func TestSendImagePutsAttachmentToNtfy(t *testing.T) {
	var gotBody []byte
	var gotHeaders http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		gotBody, _ = io.ReadAll(r.Body)
		gotHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	n, err := NewShoutrrr([]string{"ntfy+" + ts.URL + "/mytopic"})
	if err != nil {
		t.Fatal(err)
	}
	png := []byte{0x89, 'P', 'N', 'G', 0}
	if err := n.SendImage(context.Background(), "watchglass: printer", "pattern matched", png); err != nil {
		t.Fatalf("SendImage: %v", err)
	}
	if !bytes.Equal(gotBody, png) {
		t.Errorf("body = %v, want png bytes", gotBody)
	}
	if gotHeaders.Get("X-Title") != "watchglass: printer" {
		t.Errorf("X-Title = %q", gotHeaders.Get("X-Title"))
	}
	if gotHeaders.Get("X-Message") != "pattern matched" {
		t.Errorf("X-Message = %q", gotHeaders.Get("X-Message"))
	}
	if gotHeaders.Get("X-Filename") != "watch.png" {
		t.Errorf("X-Filename = %q", gotHeaders.Get("X-Filename"))
	}
}

func TestSendImageWithoutNtfyFallsBackToText(t *testing.T) {
	bodyCh := make(chan string, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodyCh <- string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	n, err := NewShoutrrr([]string{"generic+" + ts.URL + "/hook"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.SendImage(context.Background(), "t", "image-less body", []byte{1, 2, 3}); err != nil {
		t.Fatalf("SendImage fallback: %v", err)
	}
	select {
	case got := <-bodyCh:
		if !strings.Contains(got, "image-less body") {
			t.Errorf("fallback text not delivered: %q", got)
		}
	default:
		t.Fatal("generic webhook never called")
	}
}

func TestSendStillReachesNtfyAsText(t *testing.T) {
	var gotHeaders http.Header
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	n, err := NewShoutrrr([]string{"ntfy+" + ts.URL + "/mytopic"})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Send(context.Background(), "title", "plain text"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if string(gotBody) != "plain text" {
		t.Errorf("text body = %q", gotBody)
	}
	if gotHeaders.Get("X-Title") != "title" {
		t.Errorf("X-Title = %q", gotHeaders.Get("X-Title"))
	}
}

// A web page answering an ntfy line (a Wi-Fi login, a proxy) hasn't
// passed the alert on: it is a failure, tried again. ntfy's own answer,
// and a server that answers 200 with no body, still count as sent.
func TestNtfyWebPageIsNotSent(t *testing.T) {
	for _, c := range []struct {
		name, ctype, body string
		sent              bool
	}{
		{"ntfy's JSON", "application/json", `{"id":"x","event":"message"}`, true},
		{"no body", "", "", true},
		{"a Wi-Fi login page", "text/html; charset=utf-8", "<html>log in</html>", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.ctype != "" {
					w.Header().Set("Content-Type", c.ctype)
				}
				_, _ = io.WriteString(w, c.body)
			}))
			defer ts.Close()
			n, err := NewShoutrrr([]string{"ntfy+" + ts.URL + "/mytopic"})
			if err != nil {
				t.Fatal(err)
			}
			err = n.SendLine(context.Background(), 0, "title", "body", nil)
			switch {
			case c.sent && err != nil:
				t.Errorf("not sent: %v", err)
			case !c.sent && err == nil:
				t.Error("a web page counts as sent")
			case !c.sent && !TransientAt("ntfy+http://h", err.Error()):
				t.Errorf("not tried again: %v", err)
			case !c.sent && !strings.Contains(err.Error(), "a page that isn't ntfy's"):
				t.Errorf("failure %q doesn't say whose page it was", err)
			}
		})
	}
}
