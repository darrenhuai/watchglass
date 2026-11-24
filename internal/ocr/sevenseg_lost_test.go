package ocr

import (
	"strings"
	"testing"
)

// TestSevenSegLostDigitElsewhere: an LED with faint unlit segments
// (ghosts at 0.3), a shadow or a falloff over one end. The tight level
// loses the digit in the dark; the loose level reads it surely but lights
// a ghost bar beside a 1 and reads that '?', and the tight level wins.
// 68.1 read a confident 8.1. The digit the loose level read must come back
// as a '?' (or as itself), never as nothing; and where a later step reads
// the dim digit after all (the 2 of -3.2, past the reading's end), the
// reading stays exact.
func TestSevenSegLostDigitElsewhere(t *testing.T) {
	shadow := func(at float64) func(x, y float64) float64 {
		return func(x, y float64) float64 {
			if x < 0.3 {
				return at
			}
			return 1
		}
	}
	rightToLeft := func(to float64) func(x, y float64) float64 {
		return func(x, y float64) float64 { return to + (1-to)*x }
	}
	leftToRight := func(to float64) func(x, y float64) float64 {
		return func(x, y float64) float64 { return 1 - (1-to)*x }
	}
	cases := []struct {
		name, text string
		seed       int64
		light      func(x, y float64) float64
		exact      bool
	}{
		{"shadow at 0.7", "68.1", 12, shadow(0.7), false},
		{"shadow at 0.5", "68.1", 11, shadow(0.5), false},
		{"falloff to 0.3, seed 11", "68.1", 11, rightToLeft(0.3), false},
		{"falloff to 0.3, seed 12", "68.1", 12, rightToLeft(0.3), false},
		{"falloff to 0.35", "-3.2", 11, leftToRight(0.35), true},
	}
	for _, c := range cases {
		o := renderOpts{H: 60, Stroke: 8, Gap: 1, Ghost: 0.3, Noise: 6, Blur: 1, Seed: c.seed}
		got, words := decode(t, lightField(render(c.text, o), c.light))
		switch {
		case c.exact && got != c.text:
			t.Errorf("%s %s: read %q %v, want %s", c.name, c.text, got, words, c.text)
		case got != c.text && !strings.Contains(got, "?"):
			t.Errorf("%s %s: read a confident %q %v, want %s or a '?'", c.name, c.text, got, words, c.text)
		}
	}
}
