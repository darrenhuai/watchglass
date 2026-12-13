package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// The browser checks the Source URL field with its pattern before the
// server does, so a source one takes and the other doesn't is either
// stopped with no way on or refused after the fact.
func TestAddFormAndServerTakeTheSameSources(t *testing.T) {
	s, cfgPath := newTestServer(t)
	_, page := get(t, s.Handler(), "/")
	m := regexp.MustCompile(`id="new-source"[^>]* pattern="([^"]+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the Source URL field has no pattern")
	}
	pattern := regexp.MustCompile(`^(?:` + html.UnescapeString(m[1]) + `)$`)
	for i, c := range []struct{ typed, saved string }{
		{"http://cam/Snap.JPG", "http://cam/Snap.JPG"},
		{"Http://cam/Snap.JPG", "http://cam/Snap.JPG"},
		{" HTTPS://cam/snap.jpg ", "https://cam/snap.jpg"},
		{"Rtsp://cam/Live", "rtsp://cam/Live"},
		{"RTSPS://cam/live", "rtsps://cam/live"},
		{"ffmpeg:-i x.mp4", "ffmpeg:-i x.mp4"},
		{"Http://", ""},
		{"FTP://cam/snap.jpg", ""},
		{"cam/snap.jpg", ""},
	} {
		if got := pattern.MatchString(c.typed); got != (c.saved != "") {
			t.Errorf("%q: the field's pattern takes it: %v", c.typed, got)
		}
		name := "cam-" + string(rune('a'+i))
		resp, _ := postForm(t, s.Handler(), "/watch/new", url.Values{"name": {name}, "source": {c.typed}})
		if got := resp.StatusCode == http.StatusSeeOther; got != (c.saved != "") {
			t.Errorf("%q: the server takes it: %v (%d)", c.typed, got, resp.StatusCode)
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range cfg.Watches {
			if w.Name == name && w.Source != c.saved {
				t.Errorf("%q was saved as %q, want %q", c.typed, w.Source, c.saved)
			}
		}
	}
}
