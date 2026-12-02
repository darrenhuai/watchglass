package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/health"
	"github.com/darrenhuai/watchglass/internal/history"
)

// A down verdict saved by v0.1.12 holds the message as it was then, which
// didn't mask a password in the URL's path or after loginpas=. After the
// upgrade the restored verdict (the page, the list and the reassert) must
// not show it.
func TestRestoredDownMessageIsMasked(t *testing.T) {
	for _, msg := range []string{
		"no reading for 3 polls: ffmpeg: no frame from rtsp://192.0.2.7/user=admin&password=kestrelmagpie&channel=1&stream=0.sdp in 20s: context deadline exceeded",
		"no reading for 3 polls: ffmpeg: no frame from rtsp://192.0.2.7/user=admin_password=kestrelmagpie_channel=1_stream=0.sdp in 20s: context deadline exceeded",
		`no reading for 3 polls: Get "http://192.0.2.7/snapshot.cgi?loginuse=admin&loginpas=kestrelmagpie": dial tcp 192.0.2.7:80: connect: connection refused`,
	} {
		store := openStore(t)
		w := watchCfg(config.Trigger{Type: "pixel_change", Threshold: 10})
		if err := store.SaveHealth(w.Name, history.HealthState{Down: true, Since: time.Now().Add(-time.Hour), Message: msg}); err != nil {
			t.Fatal(err)
		}
		r, err := New(w, newFlakySource(true), nil, &fakeNotifier{}, store, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		h, ok := r.RestoredDown()
		if !ok {
			t.Fatal("the saved down verdict wasn't restored")
		}
		if strings.Contains(h.Message, "kestrel") || !strings.Contains(h.Message, "192.0.2.7") {
			t.Errorf("restored message %q, want the camera named and the password masked", h.Message)
		}
		var heard []health.Event
		r.SeedRestoredDown(func(hev health.Event) { heard = append(heard, hev) })
		for _, hev := range heard {
			if strings.Contains(hev.Message, "kestrel") {
				t.Errorf("seeded verdict %q shows the password", hev.Message)
			}
		}
	}
}
