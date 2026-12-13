package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/source"
)

// hugePNG is the start of a PNG that says it is w by h pixels, which is
// all a size check reads.
func hugePNG(w, h uint32) []byte {
	var ihdr bytes.Buffer
	ihdr.WriteString("IHDR")
	_ = binary.Write(&ihdr, binary.BigEndian, []uint32{w, h})
	ihdr.Write([]byte{8, 2, 0, 0, 0})
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	_ = binary.Write(&b, binary.BigEndian, uint32(ihdr.Len()-4))
	b.Write(ihdr.Bytes())
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(ihdr.Bytes()))
	return b.Bytes()
}

// What the page says when an address answers with something that isn't a
// picture watchglass can use, from the source's own errors.
func TestSummarizeErrSaysWhatCameInsteadOfAPicture(t *testing.T) {
	const pageHint = "Open that page in a browser, right-click the live picture and copy its image address. The camera URL list in the docs has the addresses common brands use."
	cases := []struct{ name, body, want, hint string }{
		{"a web page", "<!DOCTYPE html>\n<html><head><title>Login</title></head></html>", "HOST sent a web page, not a picture", pageHint},
		{"a web page after blank lines", "\r\n\r\n<html><body>IP CAMERA</body></html>", "HOST sent a web page, not a picture", pageHint},
		{"WebP", "RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00", "HOST sent a WebP image; watchglass reads JPEG and PNG", ""},
		{"GIF", "GIF89a\x01\x00\x01\x00", "HOST sent a GIF image; watchglass reads JPEG and PNG", ""},
		{"BMP", "BM\x46\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00", "HOST sent a BMP image; watchglass reads JPEG and PNG", ""},
		{"nothing", "", "HOST sent an empty answer", ""},
		{"other text", `{"error":"busy"}`, "HOST didn't send a readable image", ""},
		{"too many pixels", string(hugePNG(9000, 6000)), "HOST sent an image that is too large", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Cameras label anything image/jpeg: what counts is the body.
				w.Header().Set("Content-Type", "image/jpeg")
				_, _ = w.Write([]byte(c.body))
			}))
			defer ts.Close()
			_, err := source.NewHTTPSnapshot(ts.URL + "/snap").Grab(context.Background())
			if err == nil {
				t.Fatal("Grab took it as a frame")
			}
			msg := "no reading for 3 consecutive polls: grab: " + err.Error()
			want := strings.ReplaceAll(c.want, "HOST", strings.TrimPrefix(ts.URL, "http://"))
			if got := summarizeErr(msg); got != want {
				t.Errorf("summary of %q\n got  %q\n want %q", msg, got, want)
			}
			if got := errHint(msg); got != c.hint {
				t.Errorf("hint for %q\n got  %q\n want %q", msg, got, c.hint)
			}
		})
	}
	// ffmpeg's output isn't an answer from a web server.
	if got := summarizeErr("grab: ffmpeg: decode frame: decode image header: no data"); got != "ffmpeg ended without a picture" {
		t.Errorf("ffmpeg with no output: %q", got)
	}
}
