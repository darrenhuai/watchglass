package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
)

const (
	oldHTTPSErr = `grab: snapshot https://user:xxxxx@192.168.1.20/snap: %s (Get "https://user:***@192.168.1.20/snap": remote error: tls: protocol version not supported)`
	untrusted   = `grab: snapshot http://192.168.1.20/snap: %s (Get "https://192.168.1.20/snap": tls: failed to verify certificate: x509: certificate signed by unknown authority)`
)

// An old camera's https fails with Go's words about versions and alerts,
// which say nothing about what to do.
func TestOldHTTPSErrorIsExplained(t *testing.T) {
	msg := strings.Replace(oldHTTPSErr, "%s", source.ErrOldHTTPS.Error(), 1)
	if got, want := summarizeErr(msg), "Couldn't agree on https encryption with 192.168.1.20"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if got, want := summarizeErr("grab: "+source.ErrOldHTTPS.Error()), "Couldn't agree on https encryption with the camera"; got != want {
		t.Errorf("summary without a host = %q, want %q", got, want)
	}
	if got, want := errHint(msg), "An old camera may only have encryption that no longer counts as safe. Tick Certificate: Don't check it (under Polling) and save to allow it, or use the camera's http:// address."; got != want {
		t.Errorf("hint = %q, want %q", got, want)
	}
}

// A camera at http:// that redirects to its https has a certificate too.
// Once that is what fails, the checkbox the hint names is on the page.
func TestCertificateCheckboxShowsWhenAnHTTPCameraNeedsIt(t *testing.T) {
	s, _ := newTestServer(t)
	// The status on the page is the running watch's.
	if err := s.sup.Start(context.Background(), config.Watch{
		Name: "printer", Source: "http://x/snap.jpg", Interval: config.Duration(time.Hour),
		Region: config.Region{X: 0, Y: 0, W: 1, H: 1}, Trigger: config.Trigger{Type: "pixel_change", Threshold: 10},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.sup.StopAll)
	for _, c := range []struct {
		message string
		want    bool
	}{
		{"no reading for 3 consecutive polls: grab: dial tcp 192.168.1.20:80: connection refused", false},
		{"no reading for 3 consecutive polls: " + strings.Replace(untrusted, "%s", source.ErrCertNotTrusted.Error(), 1), true},
		{"no reading for 3 consecutive polls: " + strings.Replace(oldHTTPSErr, "%s", source.ErrOldHTTPS.Error(), 1), true},
	} {
		s.reg.SetHealth("printer", state.Health{Down: true, Message: c.message, Since: time.Now()})
		if _, body := get(t, s.Handler(), "/watch/printer"); strings.Contains(body, `id="f-tls"`) != c.want {
			t.Errorf("checkbox on the page: %v, want %v, for %q", !c.want, c.want, c.message)
		}
	}
}
