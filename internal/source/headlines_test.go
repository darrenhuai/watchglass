package source

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// rawCam is a camera that takes one connection, answers each request on it
// with the next of answers, byte for byte, and closes it. The parts of an
// answer around a pause are written one by one.
func rawCam(t *testing.T, answers ...string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for _, a := range answers {
			for line := ""; line != "\r\n"; {
				if line, err = r.ReadString('\n'); err != nil {
					return
				}
			}
			for _, part := range strings.Split(a, pause) {
				io.WriteString(c, part)
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()
	return "http://" + l.Addr().String()
}

const pause = "<pause>"

func grabRaw(t *testing.T, answers ...string) error {
	t.Helper()
	// tls_insecure has a transport of its own, for http:// cameras as well.
	for _, insecure := range []bool{false, true} {
		if err := grabWith(t, config.Watch{Name: "a", Source: rawCam(t, answers...) + "/snapshot.cgi", TLSInsecure: insecure}, len(answers)); err != nil {
			return fmt.Errorf("tls_insecure %t: %w", insecure, err)
		}
	}
	return nil
}

func grabWith(t *testing.T, w config.Watch, polls int) error {
	t.Helper()
	src, err := For(w)
	if err != nil {
		t.Fatal(err)
	}
	for range polls {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		img, err := src.Grab(ctx)
		cancel()
		if err != nil {
			return err
		}
		if img.Bounds().Dx() != 64 {
			return fmt.Errorf("the picture is %v", img.Bounds())
		}
	}
	return nil
}

// Cameras that send a header line which isn't one still get read, the way
// browsers read them: without that line.
func TestCamerasWithBrokenHeaderLines(t *testing.T) {
	pic := string(testJPEG(t))
	length := fmt.Sprintf("Content-Length:%d\r\n", len(pic))
	// An Eminent EM6220 (GoaHead), as its owner posted it: the date has
	// lost its name.
	em6220 := "HTTP/1.1 200 OK\r\nServer: GoaHead\r\nTue, 12 Jun 2012 01:56:34 GMT\r\nContent-Type:image/jpeg\r\n" + length + "Connection: close\r\n\r\n" + pic
	head := "HTTP/1.1 200 OK\r\n"
	for name, answers := range map[string][]string{
		"EM6220":                   {em6220},
		"in small pieces":          {strings.NewReplacer("GoaHead", "Goa"+pause+"Head", "Tue,", pause+"Tue,"+pause, "close\r\n\r\n", "close\r\n"+pause+"\r"+pause+"\n").Replace(em6220)},
		"no colon":                 {head + "Server camera\r\n" + length + "\r\n" + pic},
		"no name":                  {head + ": x\r\n" + length + "\r\n" + pic},
		"starts with a space":      {head + " Server: x\r\n" + length + "\r\n" + pic},
		"control character":        {head + "Server: a\x01b\r\n" + length + "\r\n" + pic},
		"line ends without return": {"HTTP/1.0 200 OK\nServer camera\nContent-Type: image/jpeg\n\n" + pic},
		"every poll on one connection": {
			strings.Replace(em6220, "Connection: close\r\n", "", 1), strings.Replace(em6220, "Connection: close\r\n", "", 1), em6220},
		"nothing wrong": {head + "Server: x\r\n" + length + "\r\n" + pic},
	} {
		t.Run(name, func(t *testing.T) {
			if err := grabRaw(t, answers...); err != nil {
				t.Error(err)
			}
		})
	}
}

// The same in a stream, where every picture has header lines of its own.
func TestStreamsWithBrokenHeaderLines(t *testing.T) {
	pic := string(testJPEG(t))
	length := fmt.Sprintf("Content-Length:%d\r\n", len(pic))
	for name, answer := range map[string]string{
		// A Foscam G2, as its owner posted it: each delimiter comes twice.
		"Foscam G2": "HTTP/1.1 200 OK\r\nContent-type:multipart/x-mixed-replace;boundary=ThisString\r\n\r\n" +
			"--ThisString\r\n--ThisString\r\nContent-type:image/jpeg\r\n" + length + "\r\n" + pic +
			"\r\n--ThisString\r\n--ThisString\r\nContent-type:image/jpeg\r\n",
		"doubled and not declared": "HTTP/1.1 200 OK\r\nContent-type:multipart/x-mixed-replace\r\n\r\n" +
			"--frame\r\n--frame\r\nContent-type:image/jpeg\r\n" + length + "\r\n" + pic + "\r\n--frame\r\n",
		"date without a name": "HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace;boundary=b\r\n\r\n" +
			"--b\r\nTue, 12 Jun 2012 01:56:34 GMT\r\nContent-Type: image/jpeg\r\n" + length + "\r\n" + pic + "\r\n--b\r\n",
		"no headers": "HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace;boundary=b\r\n\r\n" +
			"--b\r\n\r\n" + pic + "\r\n--b\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := grabRaw(t, answer); err != nil {
				t.Error(err)
			}
		})
	}
}

// Only lines Go would refuse go, with the lines that carry them on; an
// answer without any is handed over as it came.
func TestDropBadLines(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"good", "HTTP/1.1 200 OK\r\nA: 1\r\nB-c:2\r\n\r\n", "HTTP/1.1 200 OK\r\nA: 1\r\nB-c:2\r\n\r\n"},
		{"spaces Go takes", "HTTP/1.1 200 OK\r\nSID : 0\r\nAudio Mode : None\r\n\r\n", "HTTP/1.1 200 OK\r\nSID : 0\r\nAudio Mode : None\r\n\r\n"},
		{"carried on", "HTTP/1.1 200 OK\r\nA: 1\r\n more\r\nbad\r\n more\r\nB: 2\r\n\r\n", "HTTP/1.1 200 OK\r\nA: 1\r\n more\r\nB: 2\r\n\r\n"},
		{"latin-1", "HTTP/1.1 200 OK\nServer: Kam\xe9ra\n\n", "HTTP/1.1 200 OK\nServer: Kam\xe9ra\n\n"},
		{"tab in a value", "HTTP/1.1 200 OK\r\nA:\t1\t2\r\n\r\n", "HTTP/1.1 200 OK\r\nA:\t1\t2\r\n\r\n"},
		{"all bad", "HTTP/1.1 200 OK\r\nbad\r\n: 1\r\nT\xe9l: 1\r\nA: \x7f\r\n\r\n", "HTTP/1.1 200 OK\r\n\r\n"},
	} {
		if got := string(dropBadLines([]byte(c.in))); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// What isn't the head of an answer to a GET passes through untouched, https
// for one: its bytes can hold anything.
func TestTolerantLeavesTheRestAlone(t *testing.T) {
	bad := "HTTP/1.1 200 OK\r\nbad line\r\n\r\n"
	long := "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("x", 2*maxHeadBytes) + "\r\nbad line\r\n\r\n"
	for _, c := range []struct{ name, asks, in, want string }{
		{"a GET", "GET / HTTP/1.1\r\n\r\n", bad, "HTTP/1.1 200 OK\r\n\r\n"},
		{"https", "\x16\x03\x01", bad, bad},
		{"the body", "GET / HTTP/1.1\r\n\r\n", "HTTP/1.1 200 OK\r\n\r\n" + bad, "HTTP/1.1 200 OK\r\n\r\n" + bad},
		{"the body by itself", "GET / HTTP/1.1\r\n\r\n", "HTTP/1.1 200 OK\r\n\r\n" + pause + bad, "HTTP/1.1 200 OK\r\n\r\n" + bad},
		{"not an answer", "GET / HTTP/1.1\r\n\r\n", "bad line\r\n\r\n", "bad line\r\n\r\n"},
		{"cut short", "GET / HTTP/1.1\r\n\r\n", "HTTP/1.1 200 OK\r\nbad", "HTTP/1.1 200 OK\r\nbad"},
		{"endless head", "GET / HTTP/1.1\r\n\r\n", long, long},
	} {
		t.Run(c.name, func(t *testing.T) {
			near, far := net.Pipe()
			defer near.Close()
			go func() {
				io.ReadFull(far, make([]byte, len(c.asks)))
				for _, part := range strings.Split(c.in, pause) {
					io.WriteString(far, part)
				}
				far.Close()
			}()
			conn := tolerant(near)
			io.WriteString(conn, c.asks)
			got, err := io.ReadAll(conn)
			if err != nil || string(got) != c.want {
				t.Errorf("err %v\n got %.80q (%d bytes)\nwant %.80q (%d bytes)", err, got, len(got), c.want, len(c.want))
			}
		})
	}
}
