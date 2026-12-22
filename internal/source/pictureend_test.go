package source

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// openReader gives data and then waits, as the answer of a camera that
// never ends it does, until the test is over.
func openReader(t *testing.T, data []byte) io.Reader {
	pr, pw := io.Pipe()
	go pw.Write(data)
	t.Cleanup(func() { pw.Close() })
	return pr
}

// decodeSoon is decodeImage on r, and fails the test if that is still
// waiting for more after 3 seconds.
func decodeSoon(t *testing.T, r io.Reader) (image.Image, error) {
	t.Helper()
	type result struct {
		img image.Image
		err error
	}
	got := make(chan result, 1)
	go func() {
		img, err := decodeImage(r)
		got <- result{img, err}
	}()
	select {
	case res := <-got:
		return res.img, res.err
	case <-time.After(3 * time.Second):
		t.Fatal("decodeImage is still waiting for the answer to end, with the whole picture in it")
		return nil, nil
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			m.Set(x, y, color.NRGBA{uint8(x * 6), uint8(y * 8), 90, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// smallJPEG is a picture of another size than testJPEG's.
func smallJPEG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 6)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withThumbnail puts a small JPEG, with its own end marker, in an APP1
// segment after the start of frame, as cameras that write Exif data do.
func withThumbnail(t *testing.T, frame []byte) []byte {
	t.Helper()
	payload := append([]byte("Exif\x00\x00"), smallJPEG(t)...)
	n := len(payload) + 2
	seg := append([]byte{0xFF, 0xE1, byte(n >> 8), byte(n)}, payload...)
	return slices.Concat(frame[:2], seg, frame[2:])
}

// A camera that never ends its answer, or sends the next picture after
// the first, has sent a whole picture once its end has arrived: the read
// stops there instead of waiting for the answer to end.
func TestDecodeImageStopsAtTheEndOfThePicture(t *testing.T) {
	frame := testJPEG(t)
	bare, _ := withoutTables(t, frame)
	progressive, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(progressiveJPEG), ""))
	if err != nil {
		t.Fatal(err)
	}
	pic := testPNG(t)
	for _, c := range []struct {
		name       string
		sent, want []byte
	}{
		{"jpeg", frame, frame},
		{"png", pic, pic},
		{"progressive jpeg", progressive, progressive},
		{"jpeg without its tables", bare, frame},
		{"jpeg with a thumbnail", withThumbnail(t, frame), frame},
		{"jpeg after a blank line", append([]byte("\r\n"), frame...), frame},
		{"jpeg, then the next one", slices.Concat(frame, smallJPEG(t)), frame},
		{"png, then the next one", slices.Concat(pic, pic), pic},
	} {
		want, err := decodeImage(bytes.NewReader(c.want))
		if err != nil {
			t.Fatalf("%s: decoding the closed answer: %v", c.name, err)
		}
		t.Run(c.name, func(t *testing.T) {
			img, err := decodeSoon(t, openReader(t, c.sent))
			if err != nil {
				t.Fatalf("decodeImage: %v", err)
			}
			samePicture(t, img, want)
		})
		t.Run(c.name+", one byte at a time", func(t *testing.T) {
			img, err := decodeSoon(t, iotest.OneByteReader(openReader(t, c.sent)))
			if err != nil {
				t.Fatalf("decodeImage: %v", err)
			}
			samePicture(t, img, want)
		})
	}
}

// JPEG markers for the cases below.
var (
	soi     = []byte{0xFF, 0xD8}
	eoi     = []byte{0xFF, 0xD9}
	scanHdr = []byte{0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0}
)

func segment(marker byte, payload ...byte) []byte {
	n := len(payload) + 2
	return append([]byte{0xFF, marker, byte(n >> 8), byte(n)}, payload...)
}

func pngChunk(kind string, data ...byte) []byte {
	n := len(data)
	out := append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}, kind...)
	return append(append(out, data...), 0, 0, 0, 0) // the CRC isn't checked here
}

// The end is found from the format's structure: bytes that look like an
// end inside a segment, a chunk or compressed data don't count, and the
// answer is the same however the bytes arrive.
func TestPictureEnd(t *testing.T) {
	pngStart := slices.Concat(pngMagic, pngChunk("IHDR", make([]byte, 13)...))
	for _, c := range []struct {
		name string
		buf  []byte
		end  int // -1: not all of it yet
	}{
		{"jpeg", slices.Concat(soi, segment(0xDB, 1, 2), scanHdr, []byte{1, 2, 3}, eoi), -2},
		{"stuffed byte and restart markers in the scan",
			slices.Concat(soi, scanHdr, []byte{0x12, 0xFF, 0x00, 0x34, 0xFF, 0xD3, 0x56, 0xFF, 0xD7}, eoi), -2},
		{"markers with no length between segments",
			slices.Concat(soi, segment(0xDB, 1), []byte{0xFF, 0xD0, 0xFF, 0x01}, scanHdr, []byte{9}, eoi), -2},
		{"fill bytes before the end", slices.Concat(soi, scanHdr, []byte{7, 0xFF, 0xFF, 0xFF}, eoi), -2},
		{"another scan after the first", slices.Concat(soi, scanHdr, []byte{1}, segment(0xC4, 9), scanHdr, []byte{2}, eoi), -2},
		{"an end marker inside a segment", slices.Concat(soi, segment(0xE1, 0xFF, 0xD9, 0xFF, 0xD9), scanHdr, []byte{5}), -1},
		{"a thumbnail's end", slices.Concat(soi, segment(0xE1, slices.Concat(soi, scanHdr, []byte{1}, eoi)...), scanHdr), -1},
		{"bytes after the end", slices.Concat(soi, scanHdr, eoi, []byte{0xFF, 0xD9, 0, 0}), len(soi) + len(scanHdr) + 2},
		{"after a blank line", slices.Concat([]byte("\r\n\r\n"), soi, scanHdr, eoi), -2},
		{"jpeg cut in its scan", slices.Concat(soi, scanHdr, []byte{1, 2, 3, 0xFF}), -1},
		{"png", slices.Concat(pngStart, pngChunk("IDAT", 1, 2, 3), pngChunk("IEND")), -2},
		{"IEND inside a chunk", slices.Concat(pngStart, pngChunk("tEXt", []byte("IEND\x00\x00\x00\x00")...)), -1},
		{"png cut in IEND", slices.Concat(pngStart, pngChunk("IEND"))[:len(pngStart)+10], -1},
		// 2^31, a negative int on a 32-bit build.
		{"a chunk longer than any picture", slices.Concat(pngStart, []byte{0x80, 0, 0, 0}, []byte("IDAT"), make([]byte, 16)), -1},
		{"gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), -1},
		{"web page", []byte("<!DOCTYPE html><html></html>"), -1},
	} {
		end := c.end
		if end == -2 {
			end = len(c.buf)
		}
		t.Run(c.name, func(t *testing.T) {
			var whole pictureEnd
			if got := whole.find(c.buf); got != end {
				t.Errorf("all at once: end = %d, want %d", got, end)
			}
			var growing pictureEnd
			for n := 0; n <= len(c.buf); n++ {
				got := growing.find(c.buf[:n])
				want := -1
				if end >= 0 && n >= end {
					want = end
				}
				if got != want {
					t.Fatalf("with %d of %d bytes: end = %d, want %d", n, len(c.buf), got, want)
				}
				if got >= 0 {
					break
				}
			}
		})
	}
}

// Grab takes the picture as soon as it has arrived, from a snapshot
// answer that never ends and from a stream frame with no length.
func TestGrabDoesNotWaitForAnAnswerThatNeverEnds(t *testing.T) {
	frame := testJPEG(t)
	for name, answer := range map[string]string{
		"snapshot with no length": "HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\n\r\n",
		"stream frame with no length": "HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace;boundary=cam\r\n\r\n" +
			"--cam\r\nContent-Type: image/jpeg\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			url, _ := rawCamera(t, append([]byte(answer), frame...), true, nil)
			s := NewHTTPSnapshot(url)
			s.Timeout = 5 * time.Second
			start := time.Now()
			img, err := s.Grab(context.Background())
			if err != nil {
				t.Fatalf("Grab: %v", err)
			}
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("Grab took %v, waiting for the answer to end", took.Round(time.Millisecond))
			}
			want, _ := decodeImage(bytes.NewReader(frame))
			samePicture(t, img, want)
		})
	}
}
