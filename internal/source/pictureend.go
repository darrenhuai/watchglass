package source

import (
	"bytes"
	"encoding/binary"
	"io"
)

// readPicture reads r until it ends, or until the JPEG or PNG at its start
// has all arrived: some cameras never end their answer, or go on with the
// next picture, and a stream frame without a length only ends where the
// next one starts.
func readPicture(r io.Reader) ([]byte, error) {
	var end pictureEnd
	buf := make([]byte, 0, 512)
	for {
		if len(buf) == cap(buf) {
			buf = append(buf, 0)[:len(buf)]
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if n > 0 && end.find(buf) >= 0 {
			return buf, nil
		}
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return buf, err
		}
	}
}

// pictureEnd finds where the JPEG or PNG at the start of a picture's bytes
// ends, as more of them arrive. It follows the format's structure, so the
// end of a thumbnail inside a JPEG, or bytes in a PNG chunk that read
// "IEND", don't count. Anything else, or a picture it can't follow, has no
// end here, and is read until the answer ends, as before.
type pictureEnd struct {
	i    int  // where to go on from
	kind byte // 0 not known yet, 'j' JPEG, 'p' PNG, '?' neither
	scan bool // in a JPEG's compressed data, between two markers
}

// find returns the length of the picture in buf, or -1 if not all of it
// has arrived. Each call is given everything that has arrived so far.
func (f *pictureEnd) find(buf []byte) int {
	if f.kind == 0 {
		// The blank line some cameras send before the picture (decodeBytes).
		start := len(buf) - len(bytes.TrimLeft(buf, "\r\n"))
		switch rest := buf[start:]; {
		case len(rest) < len(pngMagic):
			return -1
		case rest[0] == 0xFF && rest[1] == 0xD8:
			f.kind, f.i = 'j', start+2
		case bytes.HasPrefix(rest, pngMagic):
			f.kind, f.i = 'p', start+len(pngMagic)
		default:
			f.kind = '?'
		}
	}
	switch f.kind {
	case 'j':
		return f.jpeg(buf)
	case 'p':
		return f.png(buf)
	}
	return -1
}

func (f *pictureEnd) jpeg(buf []byte) int {
	for f.i <= len(buf) {
		if f.scan {
			k := bytes.IndexByte(buf[f.i:], 0xFF)
			if k < 0 {
				f.i = len(buf)
				return -1
			}
			k += f.i
			if k+1 == len(buf) {
				f.i = k
				return -1
			}
			if m := buf[k+1]; m == 0x00 || 0xD0 <= m && m <= 0xD7 {
				// A stuffed 0xFF in the data, or a restart marker.
				f.i = k + 2
			} else {
				f.i, f.scan = k, false
			}
			continue
		}
		if f.i+2 > len(buf) {
			return -1
		}
		if buf[f.i] != 0xFF {
			f.kind = '?'
			return -1
		}
		switch m := buf[f.i+1]; {
		case m == 0xD9: // the end of the picture
			return f.i + 2
		case m == 0xFF:
			f.i++
			continue
		case m == 0x01 || 0xD0 <= m && m <= 0xD7: // markers with no length
			f.i += 2
			continue
		}
		if f.i+4 > len(buf) {
			return -1
		}
		n := int(buf[f.i+2])<<8 | int(buf[f.i+3])
		if n < 2 {
			f.kind = '?'
			return -1
		}
		// A segment, skipped whole: a thumbnail's end marker in it doesn't
		// count. After a scan's header comes its data.
		f.scan = buf[f.i+1] == 0xDA
		f.i += 2 + n
	}
	return -1
}

func (f *pictureEnd) png(buf []byte) int {
	for f.i+8 <= len(buf) {
		// A chunk: its length, its type, the data and a CRC.
		n := binary.BigEndian.Uint32(buf[f.i:])
		if n > maxImageBytes {
			f.kind = '?'
			return -1
		}
		next := f.i + 12 + int(n)
		if string(buf[f.i+4:f.i+8]) == "IEND" {
			if next <= len(buf) {
				return next
			}
			return -1
		}
		f.i = next
	}
	return -1
}
