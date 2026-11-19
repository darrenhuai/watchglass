package web

import (
	"net/url"
	"strings"
	"testing"
)

// A bookmark to a deleted or renamed watch, or a Save pressed just after
// another tab deleted it, used to land on a bare "404 page not found"
// with no way back. It gets the error page now, still 404, with the name
// escaped and a link back to the list under the base path or the ingress
// prefix.
func TestUnknownWatchGetsTheErrorPage(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()
	check := func(what string, status int, ctype, body string) {
		t.Helper()
		if status != 404 || !strings.HasPrefix(ctype, "text/html") {
			t.Errorf("%s: status %d, %s; want a 404 page", what, status, ctype)
		}
		for _, want := range []string{
			"<title>No watch called gone · watchglass</title>",
			"<h1>No watch called gone</h1>",
			`<span>It may have been deleted or renamed.</span>`,
			`<a class="btn btn-primary" href="/">All watches</a>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %s; body:\n%s", what, want, body)
			}
		}
	}
	resp, body := get(t, h, "/watch/gone")
	check("GET /watch/gone", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	resp, body = get(t, h, "/watch/gone/history.csv")
	check("GET /watch/gone/history.csv", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	for _, path := range []string{"/watch/gone/save", "/watch/gone/delete", "/watch/gone/move-box", "/watch/gone/keep-box", "/watch/gone/accept-lower", "/watch/gone/accept-rise"} {
		resp, body := postForm(t, h, path, url.Values{"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}, "ttype": {"pixel_change"}})
		check("POST "+path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}

	// The name is the visitor's, from the URL: escaped like any other.
	resp, body = get(t, h, "/watch/"+url.PathEscape(`<script>alert(1)</script>`))
	if resp.StatusCode != 404 || strings.Contains(body, "<script>alert") ||
		!strings.Contains(body, "<h1>No watch called &lt;script&gt;alert(1)&lt;/script&gt;</h1>") {
		t.Errorf("a name with markup: status %d; body:\n%s", resp.StatusCode, body)
	}

	// Under -base-path the way back keeps the prefix.
	s.BasePath = "/wg"
	_, body = get(t, s.Handler(), "/watch/gone")
	if !strings.Contains(body, `<a class="btn btn-primary" href="/wg/">All watches</a>`) || !strings.Contains(body, `href="/wg/static/style.css"`) {
		t.Errorf("base path: body:\n%s", body)
	}
}

func TestUnknownWatchGetsTheErrorPageThroughIngress(t *testing.T) {
	s, _ := ingressServer(t)
	resp, body := viaIngress(t, s.Handler(), "GET", "/watch/gone", nil)
	if resp.StatusCode != 404 || !strings.Contains(body, `<a class="btn btn-primary" href="`+ingressPrefix+`/">All watches</a>`) ||
		!strings.Contains(body, "<h1>No watch called gone</h1>") {
		t.Errorf("status %d; body:\n%s", resp.StatusCode, body)
	}
}

// The requests app.js makes itself show the body as text, so they get the
// sentence alone: Test this region and Send test notification put it in
// their result box, and the snapshot's diagnosis shows it.
func TestUnknownWatchFetchesGetASentence(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()
	const want = "No watch called gone. It may have been deleted or renamed.\n"
	resp, body := get(t, h, "/watch/gone/snapshot")
	if resp.StatusCode != 404 || body != want || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("snapshot: %d %q", resp.StatusCode, body)
	}
	for _, path := range []string{"/watch/gone/test", "/watch/gone/test-notify"} {
		resp, body := postForm(t, h, path, url.Values{"notify": {"ntfy://ntfy.sh/x"}})
		if resp.StatusCode != 404 || body != want || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			t.Errorf("%s: %d %q", path, resp.StatusCode, body)
		}
	}
	// The Live poll takes any 404 as "deleted" and never shows the body.
	if resp, _ := get(t, h, "/watch/gone/live"); resp.StatusCode != 404 {
		t.Errorf("live: %d", resp.StatusCode)
	}
}
