package web

import (
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// After a restart the Live panel says what becomes of a fire whose alert
// may not have gone out, for the kind of watch it is (runner/persist.go
// restoreState): a match or number watch whose condition still holds
// fires again, while a change watch starts fresh, takes its first reading
// as the one to compare with, and never sends that alert.
func TestRestoredLineSaysWhatHappensForEachKind(t *testing.T) {
	const (
		again = "That alert may not have gone out, so it goes out again if the condition still holds."
		never = "That alert may not have gone out, and it isn't sent again: after a restart the watch compares with its first new reading."
	)
	fired := time.Now().Add(-time.Minute).Truncate(time.Second)
	for _, c := range []struct {
		trig config.Trigger
		want string
	}{
		{config.Trigger{Type: "numeric", Op: "gt", Threshold: 50}, again},
		{config.Trigger{Type: "ocr_match", Pattern: "(?i)done"}, again},
		{config.Trigger{Type: "ocr_changed"}, never},
		{config.Trigger{Type: "pixel_change", Threshold: 10}, never},
	} {
		s := restartedServerWith(t, fired, false, c.trig)
		_, live := get(t, s.Handler(), "/watch/printer/live")
		if !strings.Contains(live, "before watchglass restarted. "+c.want+"</p>") {
			t.Errorf("%s: want %q; fragment:\n%s", c.trig.Type, c.want, live)
		}
	}
}
