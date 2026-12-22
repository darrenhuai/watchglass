package source

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
)

// pngMagic is the signature every PNG starts with.
var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// pngTooLarge is the pixel cap error for a PNG that Go's decoder refused
// with "dimension overflow", which it says when the picture's pixel buffer
// wouldn't fit in an int. On a 32-bit build (armv7) that is any PNG over
// 2^28 pixels, so the decoder gives up before decodeBytes gets a size to
// check. The size is read from the PNG header instead, and the error says
// what it says on a 64-bit build. It is nil for any other error.
func pngTooLarge(buf []byte, err error) error {
	var unsupported png.UnsupportedError
	if !errors.As(err, &unsupported) || unsupported != "dimension overflow" {
		return nil
	}
	// The signature, then the IHDR chunk: length, type, width, height.
	if len(buf) < 24 || !bytes.HasPrefix(buf, pngMagic) || string(buf[12:16]) != "IHDR" {
		return nil
	}
	w, h := binary.BigEndian.Uint32(buf[16:20]), binary.BigEndian.Uint32(buf[20:24])
	return fmt.Errorf("image dimensions %dx%d exceed %d pixel cap", w, h, maxImagePixels)
}
