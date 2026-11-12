package ocr

import (
	"context"
	"image"
)

// Detail is a reading with what the engine measured on the way to it.
type Detail struct {
	Text  string
	Words []Word
	// DigitHeight is the median height of the digits read, in the
	// picture's own pixels (before any enlargement the decoder made), or
	// 0 when no digit was read.
	DigitHeight float64
}

// MeasuringEngine is a DetailedEngine that also measures what it read:
// the seven-segment decoder. The web UI's Test uses it to say when the
// digits are too small to read reliably.
type MeasuringEngine interface {
	DetailedEngine
	RecognizeDetail(ctx context.Context, img image.Image) (Detail, error)
}

var _ MeasuringEngine = (*SevenSeg)(nil)

// RecognizeDetail is RecognizeWords with the digits' height.
func (s *SevenSeg) RecognizeDetail(ctx context.Context, img image.Image) (Detail, error) {
	if err := ctx.Err(); err != nil {
		return Detail{}, err
	}
	best := s.read(img)
	text, words := best.text()
	return Detail{Text: text, Words: words, DigitHeight: best.digitHeight()}, nil
}

// digitHeight is the median height of the numerals in r, read or unsure,
// in the picture's own pixels: a reading of an enlarged crop (scale) is
// measured in the enlarged pixels. Letters, dashes and '?' cells are left
// out: a lower-case letter or a dash is shorter than the digits, and a
// '?' may be a sliver the box cut. 0 when r has no numeral.
func (r reading) digitHeight() float64 {
	var hs []int
	for _, gl := range r.glyphs {
		if gl.numeral() {
			hs = append(hs, gl.ink.Dy())
		}
	}
	if len(hs) == 0 {
		return 0
	}
	return float64(median(hs)) / float64(max(1, r.scale))
}
