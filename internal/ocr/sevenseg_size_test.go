package ocr

import (
	"context"
	"math"
	"testing"
)

// TestSevenSegDigitHeight: the decoder reports the digits' height in the
// picture's own pixels, whether it read the crop as it is or enlarged
// (a crop under 24 px is always read enlarged, and small digits in a
// taller one are read again enlarged). 1:05 drawn 200 px tall, shrunk the
// way a camera shrinks it to 12, 18 and 30 px, in a tight box and a loose
// one, lit and dark.
func TestSevenSegDigitHeight(t *testing.T) {
	for _, h := range []int{12, 18, 30} {
		for _, dark := range []bool{false, true} {
			for _, pad := range []int{0, h} {
				o := renderOpts{H: 200, Stroke: 22, Gap: 4, Dark: dark, Seed: int64(h)}
				img := withNoise(shrinkTo(render("1:05", o), 200/float64(h)), 3, int64(h+pad))
				if pad > 0 {
					img = padded(img, pad)
				}
				d, err := NewSevenSeg().RecognizeDetail(context.Background(), img)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%d px dark %v pad %d crop %dx%d: %q %.2f", h, dark, pad, img.Bounds().Dx(), img.Bounds().Dy(), d.Text, d.DigitHeight)
				if math.Abs(d.DigitHeight-float64(h)) > 2 {
					t.Errorf("%d px, dark %v, pad %d (crop %dx%d): read %q, digit height %.1f px",
						h, dark, pad, img.Bounds().Dx(), img.Bounds().Dy(), d.Text, d.DigitHeight)
				}
				if text, words, _ := NewSevenSeg().RecognizeWords(context.Background(), img); text != d.Text || len(words) != len(d.Words) {
					t.Errorf("%d px: RecognizeDetail read %q, RecognizeWords %q", h, d.Text, text)
				}
			}
		}
	}
}

// TestSevenSegDigitHeightNone: nothing read, no height; a row of dashes
// has no digit to measure either.
func TestSevenSegDigitHeightNone(t *testing.T) {
	blank := render("", renderOpts{H: 40, Stroke: 5, Gap: 1})
	if d, _ := NewSevenSeg().RecognizeDetail(context.Background(), blank); d.DigitHeight != 0 || d.Text != "" {
		t.Errorf("blank crop: read %q, height %.1f", d.Text, d.DigitHeight)
	}
	dashes := render("--", renderOpts{H: 40, Stroke: 5, Gap: 1})
	if d, _ := NewSevenSeg().RecognizeDetail(context.Background(), dashes); d.DigitHeight != 0 {
		t.Errorf("dashes: read %q, height %.1f", d.Text, d.DigitHeight)
	}
}
