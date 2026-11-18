package runner

import (
	"os"
	"strings"
	"testing"
	"time"
)

// docs/home-assistant.md's Problem row names the cause report.go tells
// while a display reads again after a stale spell but the Value isn't back
// yet, in the words Home Assistant shows.
func TestProblemRowNamesTheSettlingCause(t *testing.T) {
	w := ungated(staleWatch(2 * time.Minute))
	w.Trigger.Confirm = 3
	g := newReportRig(t, w)
	for i := 0; i < 10; i++ {
		g.poll("x", "9")
	}
	for i := 0; i < 30; i++ {
		g.poll("x", "")
	}
	rp := g.poll("x", "2000")
	if !rp.Settling || !rp.Problem {
		t.Fatalf("first clean poll after the spell: %+v", rp)
	}
	words := strings.TrimSuffix(rp.Reason, "5 min")
	b, err := os.ReadFile("../../docs/home-assistant.md")
	if err != nil {
		t.Fatal(err)
	}
	row := ""
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "| Problem |") {
			row = line
		}
	}
	if row == "" {
		t.Fatal("no Problem row in docs/home-assistant.md")
	}
	if words == rp.Reason || !strings.Contains(row, `"`+words) {
		t.Errorf("the Problem row doesn't name %q (reason %q):\n%s", words, rp.Reason, row)
	}
}
