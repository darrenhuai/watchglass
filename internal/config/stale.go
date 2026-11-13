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
	if d < time.Duration(w.Interval) {
		return fmt.Errorf("stale_after (%s) must be at least interval (%s): it is how long the watch may go without a clean reading", w.StaleAfter, w.Interval)
	}
	// It is checked at each poll, and a dark display reads the same blank
	// every time, so with max_interval the polls slow down to that while it
	// is dark: a shorter stale_after would be noticed late.
	if m := time.Duration(w.MaxInterval); m > time.Duration(w.Interval) && d < m {
		return fmt.Errorf("stale_after (%s) must be at least max_interval (%s): polling slows down to that while the display stays dark", w.StaleAfter, w.MaxInterval)
	}
	return nil
}
