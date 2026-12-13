package source

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testJPEG is a frame with detail in every block, so a cut anywhere in it
// loses picture.
func testJPEG(t *testing.T) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			m.Set(x, y, color.RGBA{uint8(x * 37), uint8(y * 53), uint8((x ^ y) * 29), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// streamOf serves frame over and over as a multipart stream: first, then
// for each frame a delimiter line, the part's headers and the frame.
func streamOf(t *testing.T, contentType, first, delimiter, headers string, frame []byte) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		fmt.Fprint(w, first)
		for {
			if _, err := fmt.Fprint(w, delimiter+"\r\n"+headers+"\r\n"); err != nil {
				return
			}
			w.Write(frame)
			fmt.Fprint(w, "\r\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func grabQuick(url string) (image.Image, error) {
	s := NewHTTPSnapshot(url)
	s.Timeout = 2 * time.Second
	return s.Grab(context.Background())
}

// The delimiter in the stream is what separates the frames, whatever the
// Content-Type header says about it.
func TestGrabFindsTheStreamsOwnDelimiter(t *testing.T) {
	frame := testJPEG(t)
	const mixed = "multipart/x-mixed-replace"
	withLength := fmt.Sprintf("Content-Type: image/jpeg\r\nContent-Length: %d\r\n", len(frame))
	// A whole frame before the first delimiter (older ESP32-CAM sketches
	// send the delimiter after each frame), with a line in it that starts
	// like a delimiter.
	headless := withLength + "\r\n" + string(frame) + "\n--\x01\x02\xff\n--x\n\xff\r\n"
	cases := []struct{ name, contentType, first, delimiter, headers string }{
		{"a space in it (D-Link DCS-900)", mixed + ";boundary=--video boundary--", "", "--video boundary--", withLength},
		{"a space in it, no dashes in the header", mixed + ";boundary=video boundary--", "", "--video boundary--", withLength},
		{"no Content-Length on the part", mixed + ";boundary=video boundary--", "", "--video boundary--", "Content-Type: image/jpeg\r\n"},
		{"characters Go's mime package refuses", mixed + "; boundary==:cam:=", "", "--=:cam:=", withLength},
		{"dashes declared and two more sent, as the RFC has it", mixed + ";boundary=--cam", "", "----cam", withLength},
		{"not declared", mixed, "", "--cam", withLength},
		{"not the one declared", mixed + ";boundary=cam", "", "--other", withLength},
		{"capitals in the type", "Multipart/X-Mixed-Replace;boundary=video boundary--", "", "--video boundary--", withLength},
		{"declared, and the parts have no headers", mixed + ";boundary=cam", "", "--cam", ""},
		{"a frame before the first one", mixed + ";boundary=cam", headless, "--cam", withLength},
		{"a frame before the first one, not declared", mixed, headless, "--cam", withLength},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := streamOf(t, c.contentType, c.first, c.delimiter, c.headers, frame)
			img, err := grabQuick(ts.URL)
			if err != nil {
				t.Fatalf("Grab: %v", err)
			}
			if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 48 {
				t.Errorf("frame is %v, want 64x48", b)
			}
		})
	}
}

// A stream that isn't one (a multipart type and a body with no delimiter)
// is an error that says so.
func TestGrabSaysWhenAStreamHasNoDelimiter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "multipart/x-mixed-replace")
		fmt.Fprint(w, "nothing here\r\n-- \r\n")
	}))
	defer ts.Close()
	if _, err := grabQuick(ts.URL); err == nil || !strings.Contains(err.Error(), "first frame of the stream") {
		t.Fatalf("err = %v, want one about the stream's first frame", err)
	}
}

// Cameras send a blank line before the picture, or leave its end marker
// off. The picture is all there, so it is a frame.
func TestDecodeImageTakesAWholeJPEGWithRoughEdges(t *testing.T) {
	frame := testJPEG(t)
	want, err := decodeImage(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"a blank line before it": append([]byte("\r\n"), frame...),
		"no end marker":          frame[:len(frame)-2],
		"half the end marker":    frame[:len(frame)-1],
		// The blank line isn't in the part's Content-Length, so the last
		// two bytes are cut.
		"a blank line before it and no end marker": append([]byte("\r\n"), frame[:len(frame)-2]...),
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := decodeImage(bytes.NewReader(b))
			if err != nil {
				t.Fatalf("decodeImage: %v", err)
			}
			if g, w := got.(*image.YCbCr), want.(*image.YCbCr); !bytes.Equal(g.Y, w.Y) || !bytes.Equal(g.Cb, w.Cb) || !bytes.Equal(g.Cr, w.Cr) {
				t.Error("the picture isn't the one sent")
			}
		})
	}
}

// A JPEG cut off in its picture data stays an error: the rest of the frame
// would be grey, and a display half in it would be read wrong.
func TestDecodeImageRefusesAJPEGCutOffInThePicture(t *testing.T) {
	frame := testJPEG(t)
	for n := 0; n < len(frame)-2; n++ {
		img, err := decodeImage(bytes.NewReader(frame[:n]))
		if err != nil {
			continue
		}
		want, _ := decodeImage(bytes.NewReader(frame))
		if g, w := img.(*image.YCbCr), want.(*image.YCbCr); !bytes.Equal(g.Y, w.Y) || !bytes.Equal(g.Cb, w.Cb) || !bytes.Equal(g.Cr, w.Cr) {
			t.Fatalf("a frame cut to %d of %d bytes was taken, with part of the picture missing", n, len(frame))
		}
	}
}
