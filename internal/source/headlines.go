package source

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
)

// Some cameras send a line among their headers that isn't one. An Eminent
// EM6220 sends its date without the name, a Foscam G2 the delimiter of its
// stream twice. Go's http and multipart readers refuse the whole answer
// over it, where browsers skip the line. So the lines Go would refuse are
// taken out before Go reads them.

// maxHeadBytes is how much of an answer may be headers. In a longer one
// nothing is taken out.
const maxHeadBytes = 64 << 10

// cameraTransport is Go's default transport, with answers over http://
// read the tolerant way. (On https the lines are inside the encryption.)
var cameraTransport = sync.OnceValue(newCameraTransport)

func newCameraTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	dial := t.DialContext
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return tolerant(c), nil
	}
	return t
}

// tolerantConn takes bad header lines out of the answer to each GET.
// Whatever else goes over it, https for one, stays as it is.
type tolerantConn struct {
	net.Conn
	asked atomic.Bool // a GET went out and nothing of its answer is in yet
	held  []byte      // read from Conn, not handed on yet
}

func tolerant(c net.Conn) net.Conn { return &tolerantConn{Conn: c} }

func (c *tolerantConn) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("GET ")) {
		c.asked.Store(true)
	}
	return c.Conn.Write(p)
}

func (c *tolerantConn) Read(p []byte) (int, error) {
	if len(c.held) == 0 {
		n, err := c.Conn.Read(p)
		if n == 0 || !c.asked.Swap(false) {
			return n, err
		}
		c.held = c.readHead(p[:n])
	}
	n := copy(p, c.held)
	c.held = c.held[n:]
	return n, nil
}

// readHead reads on from start to the end of the headers and returns all of
// it without the bad lines. An answer that isn't HTTP, stops early or has no
// end to its headers comes back as it is. An error isn't lost: the next Read
// meets it again.
func (c *tolerantConn) readHead(start []byte) []byte {
	got, more := bytes.Clone(start), make([]byte, 4096)
	const http = "HTTP/"
	for {
		if n := min(len(got), len(http)); string(got[:n]) != http[:n] {
			return got
		}
		if end := headEnd(got); end > 0 {
			return append(dropBadLines(got[:end]), got[end:]...)
		}
		if len(got) >= maxHeadBytes {
			return got
		}
		n, err := c.Conn.Read(more)
		got = append(got, more[:n]...)
		if err != nil {
			return got
		}
	}
}

// headEnd is where the blank line after b's headers ends, or 0 when it
// isn't in b.
func headEnd(b []byte) int {
	at := 0
	for {
		i := bytes.IndexByte(b[at:], '\n')
		if i < 0 {
			return 0
		}
		line := b[at : at+i+1]
		at += i + 1
		if len(lineText(line)) == 0 {
			return at
		}
	}
}

// tolerantPart is br, which starts at a delimiter, without the bad lines
// among the headers under it.
func tolerantPart(br *bufio.Reader) io.Reader {
	var head []byte
	for len(head) < maxHeadBytes {
		line, err := br.ReadSlice('\n')
		head = append(head, line...)
		if err != nil {
			break
		}
		if len(lineText(line)) == 0 {
			head = dropBadLines(head)
			break
		}
	}
	return io.MultiReader(bytes.NewReader(head), br)
}

// dropBadLines is head, which starts with a status line or a delimiter,
// without the header lines Go would refuse and the lines that carry them on.
func dropBadLines(head []byte) []byte {
	out, keep := make([]byte, 0, len(head)), true
	for i, line := range bytes.SplitAfter(head, []byte("\n")) {
		switch text := lineText(line); {
		case i == 0 || len(text) == 0:
			keep = true
		case text[0] == ' ' || text[0] == '\t':
			keep = keep && i > 1 && !hasControl(text)
		default:
			name, value, colon := bytes.Cut(text, []byte(":"))
			keep = colon && isHeaderName(name) && !hasControl(value)
		}
		if keep {
			out = append(out, line...)
		}
	}
	return out
}

// lineText is a header line without its end.
func lineText(line []byte) []byte {
	return bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
}

// isHeaderName reports whether Go takes name as a header's. That includes
// one with spaces in it, which cameras send too.
func isHeaderName(name []byte) bool {
	for _, c := range name {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case bytes.IndexByte([]byte("!#$%&'*+-.^_`|~ "), c) >= 0:
		default:
			return false
		}
	}
	return len(name) > 0
}

func hasControl(b []byte) bool {
	return bytes.ContainsFunc(b, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f })
}
