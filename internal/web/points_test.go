package web

import (
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/state"
)

// Live and the dashboard title a '?' that stands for a missed decimal
// point (state.Sample.Points, from the runner) as Test does, and a '?'
// over a digit as before; where every '?' is a point, Live's hint and the
// dashboard's "skipped" say a point wasn't seen.
func TestLiveTitlesAMissedPoint(t *testing.T) {
	s, _ := newTestServer(t)
	startBlocked(t, s, "sevenseg")
	h := s.Handler()
	s.mu.Lock()
	s.cfg.Watches[0].Trigger = config.Trigger{Type: "numeric", Op: "gt", Threshold: 100, Confirm: 3}
	s.mu.Unlock()
	point := `<span class="digit-unknown" title="Decimal point not seen">?</span>`
	digit := `<span class="digit-unknown" title="Digit not read">?</span>`
	t0 := time.Unix(1700000000, 0)
	png := pngBytes(t)
	esc := func(s string) string { return strings.ReplaceAll(s, "'", "&#39;") }
	pointHint, digitHint := "marks where the display must have a decimal point that the seven-segment decoder didn't see, so the watch skips", "marks a digit the seven-segment decoder couldn't read"
	pointSkip, digitSkip := `title="`+esc(pointSkippedNote)+`">skipped`, `title="`+esc(skippedNote)+`">skipped`
	for i, c := range []struct{ reading, points, want, sr, hint, skip string }{
		{"22?0", "  . ", "22" + point + "0", "(decimal point not seen)", pointHint, pointSkip},
		{"2??5", "  . ", "2" + digit + point + "5", "(some digits not read)", digitHint, digitSkip},
		{"2?.5", "", "2" + digit + ".5", "(some digits not read)", digitHint, digitSkip},
	} {
		s.reg.Add("printer", state.Sample{TS: t0.Add(time.Duration(i) * time.Second), Reading: c.reading, PNG: png, Unsure: true, Points: c.points})
		_, index := get(t, h, "/")
		row := index[strings.Index(index, `data-label="Last reading"`):]
		row = row[:strings.Index(row, "</td>")]
		if !strings.Contains(row, c.want+`<span class="sr-only"> `+c.sr+`</span>`) || !strings.Contains(row, c.skip) {
			t.Errorf("%s: dashboard row want %s %s and %s; row:\n%s", c.reading, c.want, c.sr, c.skip, row)
		}
		_, live := get(t, h, "/watch/printer/live")
		if !strings.Contains(live, `<strong class="readout-value mono">`+c.want) || !strings.Contains(live, c.hint) {
			t.Errorf("%s: Live readout want %s and the hint %q; body:\n%s", c.reading, c.want, c.hint, live)
		}
		for _, other := range []string{pointHint, digitHint} {
			if other != c.hint && strings.Contains(live, other) {
				t.Errorf("%s: Live says %q too", c.reading, other)
			}
		}
	}
}
