package docscheck

import (
	"regexp"
	"strconv"
	"testing"
)

// The README and configuration.md quote how many of the 28 photos of
// reflective LCDs the seven-segment decoder reads right, and
// configuration.md's rapidocr section counts the same 73 digit displays
// in a table and in the bullets under it. The photos aren't in the
// repository, so a test can't re-measure them; it can make sure one
// figure is never updated without the others, which is how the README
// kept an older decoder's 8 of 28 for a release.
func TestDigitFiguresAgreeAcrossDocs(t *testing.T) {
	readme := readDoc(t, "README.md")
	conf := readDoc(t, "docs/configuration.md")

	num := func(doc, name string, re *regexp.Regexp) []int {
		t.Helper()
		m := re.FindStringSubmatch(doc)
		if m == nil {
			t.Fatalf("%s no longer says %q", name, re)
		}
		out := make([]int, 0, len(m)-1)
		for _, s := range m[1:] {
			n, err := strconv.Atoi(s)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, n)
		}
		return out
	}

	// Reflective LCDs: the README's sentence, configuration.md's Binarize
	// advice and its upscale comparison all name the same count.
	readmeLCD := num(readme, "README.md", regexp.MustCompile(`it read ([0-9]+) of 28 real photos right`))[0]
	confLCD := num(conf, "docs/configuration.md", regexp.MustCompile(`On 28 photos of reflective LCDs, ([0-9]+) read right`))[0]
	upscaleLCD := num(conf, "docs/configuration.md", regexp.MustCompile(`[0-9]+ against ([0-9]+) of the 28 reflective LCDs`))[0]
	if readmeLCD != confLCD || upscaleLCD != confLCD {
		t.Errorf("reflective LCDs read right: README says %d of 28, configuration.md says %d (Binarize) and %d (upscale); they are the same photos", readmeLCD, confLCD, upscaleLCD)
	}

	// rapidocr on digit displays: both table rows add up to the photo
	// count, and the bullets under the table use the sevenseg row's own
	// numbers.
	total := num(conf, "docs/configuration.md", regexp.MustCompile(`On ([0-9]+) photos of real digit displays`))[0]
	sevenseg := num(conf, "docs/configuration.md", regexp.MustCompile("\\| `sevenseg` \\| ([0-9]+) \\| ([0-9]+) \\| ([0-9]+) \\|"))
	rapid := num(conf, "docs/configuration.md", regexp.MustCompile(`\| rapidocr \| ([0-9]+) \| ([0-9]+) \| ([0-9]+) \|`))
	for name, row := range map[string][]int{"sevenseg": sevenseg, "rapidocr": rapid} {
		if sum := row[0] + row[1] + row[2]; sum != total {
			t.Errorf("the rapidocr table's %s row adds up to %d, the section counts %d photos", name, sum, total)
		}
	}
	unread := num(conf, "docs/configuration.md", regexp.MustCompile("On the ([0-9]+) displays `sevenseg` couldn't read, rapidocr read ([0-9]+) exactly and gave a confident wrong reading on ([0-9]+)"))
	if unread[0] != sevenseg[2] {
		t.Errorf("the bullet counts %d displays sevenseg couldn't read, the table says %d", unread[0], sevenseg[2])
	}
	if unread[1]+unread[2] > unread[0] {
		t.Errorf("rapidocr read %d exactly and %d wrong of %d displays, which is more than there are", unread[1], unread[2], unread[0])
	}
	read := num(conf, "docs/configuration.md", regexp.MustCompile("On the ([0-9]+) that `sevenseg` read, rapidocr got ([0-9]+) wrong"))
	if read[0] != sevenseg[0] {
		t.Errorf("the bullet counts %d displays sevenseg read, the table says %d", read[0], sevenseg[0])
	}
	if read[1] > read[0] {
		t.Errorf("rapidocr got %d wrong of %d displays, which is more than there are", read[1], read[0])
	}
}
