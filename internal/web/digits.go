package web

import (
	"math"

	"github.com/darrenhuai/watchglass/internal/config"
)

// smallDigitH is the digit height, in the camera's pixels, under which the
// seven-segment decoder can read a wrong number rather than a '?': on a
// probe of digits drawn and shrunk the way a camera shrinks them, 2 to 14%
// of reads 10 to 17 px tall came back a wrong number a watch would act on,
// in a tight box as well as a loose one, and none at 18 px or more.
const smallDigitH = 18

// smallDigits is the height of the digits a seven-segment Test read, in
// whole px of the camera's picture, when it is under smallDigitH; 0 when
// it isn't or nothing was read. h is the height the decoder measured on
// the crop it was given, which Upscale enlarged.
func smallDigits(h float64, prep config.Preprocess) int {
	if prep.Upscale > 1 {
		h /= float64(prep.Upscale)
	}
	px := int(math.Round(h))
	if px <= 0 || px >= smallDigitH {
		return 0
	}
	return px
}

// smallBox is the height of a seven-segment Test's box, in whole px of
// the camera's picture, when the decoder read no digit there (h is 0) and
// the box is under smallDigitH tall: whatever digits it holds are smaller
// still. 0 otherwise. A '?' gives no height of its own to go on: the ink
// of a cell that spells nothing is as often the whole box, or a sliver of
// a bar, as a digit. boxH is the height of the crop the decoder was given,
// which Upscale enlarged.
func smallBox(h float64, boxH int, prep config.Preprocess) int {
	if h > 0 {
		return 0
	}
	if prep.Upscale > 1 {
		boxH /= prep.Upscale
	}
	if boxH <= 0 || boxH >= smallDigitH {
		return 0
	}
	return boxH
}
