package web

import (
	"strings"
	"testing"
)

// assertOutsideLiveStatus checks that marker, in a rendered Live
// fragment, sits in the .live-actions block and not in .live-status:
// .live-status comes first, closes (its opening <div and every <div inside
// it have a </div> before .live-actions opens), and marker follows the
// .live-actions opening tag.
func assertOutsideLiveStatus(t *testing.T, body, marker string) {
	t.Helper()
	i := strings.Index(body, `<div class="live-status"`)
	j := strings.Index(body, `<div class="live-actions"`)
	k := strings.Index(body, marker)
	if i < 0 || j < 0 || k < 0 {
		t.Fatalf("live fragment lacks .live-status (%d), .live-actions (%d) or %q (%d):\n%s", i, j, marker, k, body)
	}
	if !(i < j && j < k) {
		t.Fatalf("%q at %d is not after .live-actions (%d), which is not after .live-status (%d):\n%s", marker, k, j, i, body)
	}
	between := body[i:j]
	if opens, closes := strings.Count(between, "<div"), strings.Count(between, "</div>"); opens != closes {
		t.Errorf(".live-status has not closed where .live-actions opens (%d <div, %d </div>):\n%s", opens, closes, between)
	}
}

// The delivery line, with its "Add one under Notify" and "Send test
// notification" links, gets the same treatment as the accept form: it is
// in .live-actions, not in .live-status, so a link a user tabbed to keeps
// its focus while the readout ticks.
func TestDeliveryLineIsOutsideLiveStatus(t *testing.T) {
	s, _ := newTestServer(t)
	_, body := get(t, s.Handler(), "/watch/printer/live")
	if !strings.Contains(body, `<a href="#f-notify">Add one under Notify</a>`) {
		t.Fatalf("a watch without notify URLs says where to add one:\n%s", body)
	}
	assertOutsideLiveStatus(t, body, `Add one under Notify`)
	// The data attributes app.js reads stay on .live-status.
	if !strings.Contains(body, `<div class="live-status" data-state="`) || !strings.Contains(body, ` data-delivery="none"`) {
		t.Errorf(".live-status lost the data-* attributes app.js reads:\n%s", body)
	}
}
