package config

import (
	"strings"
	"testing"
)

// move_alert is raised by the position check, so with check_moves off it
// could never be sent: that is refused rather than left looking set.
// Neither setting existed in v0.1.12, so no older config is affected.
func TestMoveAlertNeedsCheckMoves(t *testing.T) {
	watch := func(alert bool, check *bool) *Config {
		return &Config{Watches: []Watch{{
			Name: "a", Source: "http://x", Region: Region{W: 1, H: 1},
			Trigger: Trigger{Type: "ocr_changed"}, MoveAlert: alert, CheckMoves: check,
		}}}
	}
	off, on := false, true
	err := watch(true, &off).Validate()
	if err == nil || !strings.Contains(err.Error(), `watch "a": move_alert needs check_moves on: it alerts when the check sees a move`) {
		t.Errorf("move_alert with check_moves: false: err = %v", err)
	}
	for name, c := range map[string]*Config{
		"move_alert with the check on by default": watch(true, nil),
		"move_alert with check_moves: true":       watch(true, &on),
		"check_moves: false alone":                watch(false, &off),
	} {
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
