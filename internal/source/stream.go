package source

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"mime/multipart"
	"regexp"
	"strconv"
	"strings"
)

// isStream reports whether a Content-Type header is a multipart stream's.
// It goes by the start of the header only: mime.ParseMediaType refuses the
// whole header over a boundary it doesn't like, such as the D-Link
// DCS-900's "--video boundary--".
func isStream(contentType string) bool {
	const multi = "multipart/"
	ct := strings.TrimSpace(contentType)
	return len(ct) >= len(multi) && strings.EqualFold(ct[:len(multi)], multi)
}

// firstPart decodes the first frame of a multipart stream. A part that
// states its Content-Length is read to exactly that length, so the frame is
// decoded without waiting for the next one.
func firstPart(body io.Reader, contentType string) (image.Image, error) {
	declared := ""
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		declared = params["boundary"]
	}
	br := bufio.NewReader(body)
	boundary, read, err := findDelimiter(br, declared)
	if err != nil {
		return nil, fmt.Errorf("read first frame of the stream: %w", err)
	}
	part, err := multipart.NewReader(io.MultiReader(bytes.NewReader(read), br), boundary).NextPart()
	if err != nil {
		return nil, fmt.Errorf("read first frame of the stream: %w", err)
	}
	var r io.Reader = part
	if n, err := strconv.ParseInt(part.Header.Get("Content-Length"), 10, 64); err == nil && n > 0 && n <= maxImageBytes {
		buf := make([]byte, n)
		if _, err := io.ReadFull(part, buf); err != nil {
			return nil, fmt.Errorf("read first frame of the stream: %w", err)
		}
		r = bytes.NewReader(buf)
	}
	return decodeImage(r)
}

// partHeader matches the first line of a part's headers.
var partHeader = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*[ \t]*:`)

// findDelimiter reads br up to the first line that separates two frames and
// returns the boundary it names (the line without its first "--") and what
// was read from that line on. The line in the stream decides, not the
// header: cameras declare a boundary with or without the dashes the line
// has, one that isn't the line's, or none. It is the declared one, or a
// line that starts with "--" and has a part header under it; a frame sent
// before the first delimiter can hold a line that starts with "--" too, but
// not that.
func findDelimiter(br *bufio.Reader, declared string) (boundary string, read []byte, err error) {
	var prev []byte // the line before, when it may be the delimiter
	whole := true   // the last read ended a line
	for n := 0; n <= maxImageBytes; {
		line, err := br.ReadSlice('\n')
		n += len(line)
		starts := whole
		whole = err == nil
		if prev != nil && starts && partHeader.Match(line) {
			return delimiterText(prev)[2:], append(prev, line...), nil
		}
		prev = nil
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				err = errors.New("it ended before one")
			}
			return "", nil, err
		}
		if !starts || !whole {
			continue
		}
		text := delimiterText(line)
		if len(text) <= 2 || !strings.HasPrefix(text, "--") {
			continue
		}
		if declared != "" && (text == "--"+declared || text == "--"+strings.TrimPrefix(declared, "--")) {
			return text[2:], bytes.Clone(line), nil
		}
		prev = bytes.Clone(line)
	}
	return "", nil, fmt.Errorf("none in its first %d bytes", maxImageBytes)
}

// delimiterText is a line without its end and the spaces before it.
func delimiterText(line []byte) string { return strings.TrimRight(string(line), " \t\r\n") }
