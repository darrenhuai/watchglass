package web

import (
	"regexp"
	"testing"
)

// The Stale after field's title says the rule config/stale.go enforces: at
// least twice Interval, and with Max interval set, at least Max interval
// plus Interval. It used to say "at least as long as Interval and Max
// interval", which the save refuses.
func TestStaleAfterTitleSaysTheRule(t *testing.T) {
	s, _ := newMeterServer(t)
	_, body := get(t, s.Handler(), "/watch/meter")
	m := regexp.MustCompile(`id="f-staleafter"[^>]* title="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no title on the Stale after field")
	}
	want := "Empty for off, or a duration of at least twice Interval, and at least Max interval plus Interval when Max interval is set (a counter with Max rise always polls at Interval), like 15m"
	if m[1] != want {
		t.Errorf("Stale after title = %q, want %q", m[1], want)
	}
}
