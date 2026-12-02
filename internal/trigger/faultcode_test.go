package trigger

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// The boiler recipe's fault pattern. On a display that leans left, or with
// the camera turned about 3 degrees anticlockwise or more, the decoder can
// read a point after an E or a C, and the same fault then reads E4 on one
// frame and E.4 on the next. The patterns without the [.]? don't match E.4,
// which counts as "no code", so three readings in a row never came and the
// alert didn't go out.
const boilerFault = `^[EF][.]?[0-9]+$`

func TestBoilerFaultPatternTakesAPointAfterTheLetter(t *testing.T) {
	const recipe, reference = "../../docs/recipes/heat-pump-boiler-panel.md", "../../docs/configuration.md"
	for _, p := range []struct {
		doc, quote string // where the docs give the pattern, between these quotes
		pattern    string
		yes        []string
	}{
		{recipe, `"`, boilerFault, []string{"E4", "E.4", "E11", "E.11", "F28"}},
		{recipe, "`", `^[EFHA][.]?[0-9]+$`, []string{"E4", "E.4", "H1", "A1"}},
		{recipe, "`", `^[A-Z][.]?[0-9]+$`, []string{"E4", "E.4", "C4", "C.4"}},
		{reference, "`", `^E[.]?[0-9]+$`, []string{"E4", "E.4", "E.04"}},
	} {
		doc, err := os.ReadFile(p.doc)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(doc), p.quote+p.pattern+p.quote) {
			t.Errorf("%s doesn't give the pattern %s", p.doc, p.pattern)
		}
		re := regexp.MustCompile(p.pattern)
		for _, s := range p.yes {
			if !re.MatchString(s) {
				t.Errorf("%s doesn't match %s", p.pattern, s)
			}
		}
		for _, s := range []string{"4", "?4", "45", "4.5", "?.4", "E.", "E", ""} {
			if re.MatchString(s) {
				t.Errorf("%s matches %q", p.pattern, s)
			}
		}
	}
}

// The recipe's watch (confirm: 3) alerts once on a fault that reads E4 and
// E.4 in turn. Readings that hold no letter before the number don't alert:
// a lone 4, a ?4 with the E unread, or the temperature 45.
func TestBoilerFaultAlertsWhenTheCodeReadsWithAPoint(t *testing.T) {
	cfg := config.Trigger{Type: "ocr_match", Pattern: boilerFault, Confirm: 3}
	for _, c := range []struct {
		name string
		seq  []string
		want int // the reading it alerts on, -1 for none
	}{
		{"E4", []string{"52", "52", "52", "E4", "E4", "E4", "E4"}, 5},
		{"E.4", []string{"52", "52", "52", "E.4", "E.4", "E.4", "E.4"}, 5},
		{"E4 and E.4 in turn", []string{"52", "52", "52", "E4", "E.4", "E4", "E.4", "E.4"}, 5},
		{"4", []string{"52", "52", "52", "4", "4", "4", "4"}, -1},
		{"?4", []string{"52", "52", "52", "?4", "?4", "?4", "?4"}, -1},
		{"45", []string{"52", "52", "52", "45", "45", "45", "45"}, -1},
	} {
		got := -1
		for i, f := range feed(sevenseg(t, cfg), c.seq...) {
			if f {
				if got >= 0 {
					t.Errorf("%s: alerted again on reading %d %q", c.name, i, c.seq[i])
				}
				got = i
			}
		}
		if got != c.want {
			t.Errorf("%s: alerted on reading %d, want %d (%v)", c.name, got, c.want, c.seq)
		}
	}

	// Test this region judges them the same way.
	for s, want := range map[string]bool{"E4": true, "E.4": true, "4": false, "?4": false, "45": false} {
		if c, err := CheckEngine(cfg, "sevenseg", s); err != nil || c.Met != want {
			t.Errorf("Test on %q: %+v, %v; want met %v", s, c, err, want)
		}
	}
}
