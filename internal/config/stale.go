package config

import (
	"fmt"
	"time"
)

// A watch with stale_after tells Home Assistant when its reading has gone
// stale: once no clean reading has arrived for that long (a display that
// went dark, a '?' on every frame, a gate that stays closed, a camera that
// doesn't answer), its Value and Reading show as unavailable instead of
// the last number, until the next clean reading. watchglass keeps the last
// value all the same. Off unless set, so a config from before it behaves
// as it did.

// checkStale validates stale_after against the watch's type and interval.
// Validate calls it after the counter check.
func checkStale(w Watch) error {
	d := time.Duration(w.StaleAfter)
	if d == 0 {
		return nil
	}
	if d < 0 {
		return fmt.Errorf("stale_after must be a duration like 10m, or left out to keep the last value")
	}
	if w.Trigger.Type == "pixel_change" {
		return fmt.Errorf("stale_after only applies to watches that read text or digits, not pixel_change")
	}
	// At one interval a single unreadable frame (glare, a '?') would make
	// the value unavailable, and the next clean one bring it back: Home
	// Assistant would flip it all day. Two intervals take two in a row.
	// stale_after is new in this release, so no older config has one.
	if d < 2*time.Duration(w.Interval) {
		return fmt.Errorf("stale_after (%s) must be at least twice interval (%s): one unreadable frame shouldn't make the value unavailable", w.StaleAfter, w.Interval)
	}
	// It is checked at each poll, and with max_interval the polls slow
	// down to that while the reading doesn't change (a dark display reads
	// the same blank every time). One unreadable frame at a slowed poll
	// then comes max_interval after the last clean one, and the poll after
	// it is back on interval: stale_after has to reach past that one, as
	// twice interval does without max_interval. A counter with max_rise
	// never slows down (PollsSteadily), so twice interval covers it.
	if m := time.Duration(w.MaxInterval); m > time.Duration(w.Interval) && !w.PollsSteadily() && d < m+time.Duration(w.Interval) {
		return fmt.Errorf("stale_after (%s) must be at least max_interval plus interval (%s): polling slows down to max_interval while the reading doesn't change, and one unreadable frame shouldn't make the value unavailable", w.StaleAfter, m+time.Duration(w.Interval))
	}
	return nil
}
