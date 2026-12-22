package source

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
)

// A PNG too big for Go's decoder to size its pixel buffer is refused in
// the same words as one over the cap, so the page says the image is too
// large. On a 32-bit build (armv7) that is any PNG over 2^28 pixels, such
// as TestGrabRejectsDimensionBomb's; this one is too big for any build.
func TestDecodeNamesAPNGTooBigForTheDecoder(t *testing.T) {
	const side = 1<<31 - 1
	_, err := decodeImage(bytes.NewReader(pngBomb(t, side, side)))
	if err == nil || !strings.Contains(err.Error(), "2147483647x2147483647 exceed") || !strings.Contains(err.Error(), " pixel cap") {
		t.Errorf("got %v, want the pixel cap error naming 2147483647x2147483647", err)
	}
}

// Only the decoder's "dimension overflow" on a PNG header is read that way.
func TestPNGTooLargeLeavesOtherErrorsAlone(t *testing.T) {
	bomb := pngBomb(t, 40000, 40000)
	for _, c := range []struct {
		name string
		buf  []byte
		err  error
	}{
		{"another png error", bomb, png.UnsupportedError("interlaced")},
		{"not a png", append([]byte("GIF89a"), bomb[6:]...), png.UnsupportedError("dimension overflow")},
		{"header cut short", bomb[:20], png.UnsupportedError("dimension overflow")},
	} {
		if got := pngTooLarge(c.buf, c.err); got != nil {
			t.Errorf("%s: got %v, want nil", c.name, got)
		}
	}
}
