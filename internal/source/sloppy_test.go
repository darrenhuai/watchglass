package source

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

// rawCamera answers the first request on each connection with exactly the
// bytes in answer, over TLS with cfg if it is set. hold keeps the
// connection open afterwards, as a camera that never ends its answer does.
// It returns the URL and a channel of the TLS versions agreed on.
func rawCamera(t *testing.T, answer []byte, hold bool, cfg *tls.Config) (string, <-chan uint16) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	versions := make(chan uint16, 16)
	t.Cleanup(func() { close(done); ln.Close() })
	serve := func(c net.Conn) {
		defer c.Close()
		if cfg != nil {
			tc := tls.Server(c, cfg)
			if tc.Handshake() != nil {
				return
			}
			versions <- tc.ConnectionState().Version
			c = tc
		}
		for br := bufio.NewReader(c); ; {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		if _, err := c.Write(answer); err == nil && hold {
			<-done
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	scheme := "http"
	if cfg != nil {
		scheme = "https"
	}
	return scheme + "://" + ln.Addr().String() + "/snap.jpg", versions
}

// A camera that gets the length of its answer wrong, or never ends it,
// still sent the picture, and a browser shows it.
func TestGrabTakesAWholePictureFromAnAnswerThatEndsWrong(t *testing.T) {
	frame := testJPEG(t)
	bare, _ := withoutTables(t, frame)
	answer := func(headers string, body []byte) []byte {
		return append([]byte("HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\n"+headers+"\r\n"), body...)
	}
	long := fmt.Sprintf("Content-Length: %d\r\n", len(frame)+100)
	for _, c := range []struct {
		name   string
		answer []byte
		hold   bool
	}{
		{"a length that is too long, then closed", answer(long, frame), false},
		{"a length that is too long, left open", answer(long, frame), true},
		{"no length, left open", answer("", frame), true},
		{"too long, without tables or end marker", answer(long, bare[:len(bare)-2]), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			url, _ := rawCamera(t, c.answer, c.hold, nil)
			s := NewHTTPSnapshot(url)
			s.Timeout = time.Second
			img, err := s.Grab(context.Background())
			if err != nil {
				t.Fatalf("Grab: %v", err)
			}
			want, _ := decodeImage(bytes.NewReader(frame))
			samePicture(t, img, want)
		})
	}
}

// Part of a picture isn't one, and the error is about the answer that
// stopped, not about a bad picture.
func TestGrabRefusesPartOfAPicture(t *testing.T) {
	frame := testJPEG(t)
	head := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(frame))
	half := append([]byte(head), frame[:len(frame)/2]...)
	for _, c := range []struct {
		hold bool
		want error
	}{{true, context.DeadlineExceeded}, {false, nil}} {
		url, _ := rawCamera(t, half, c.hold, nil)
		s := NewHTTPSnapshot(url)
		s.Timeout = time.Second
		_, err := s.Grab(context.Background())
		if err == nil {
			t.Fatal("half a picture was taken as a frame")
		}
		if !strings.Contains(err.Error(), "read image body") || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("hold %v: err = %v, want one about reading the answer", c.hold, err)
		}
	}
}

// The same inside a stream: a part that says it is longer than it is ends
// at the next delimiter.
func TestGrabTakesAStreamPartWithALengthThatIsTooLong(t *testing.T) {
	frame := testJPEG(t)
	ts := streamOf(t, "multipart/x-mixed-replace;boundary=cam", "", "--cam",
		fmt.Sprintf("Content-Type: image/jpeg\r\nContent-Length: %d\r\n", len(frame)+40), frame)
	if _, err := grabQuick(ts.URL); err != nil {
		t.Fatalf("Grab: %v", err)
	}
}

// progressiveJPEG has its picture in several passes, each sharper.
const progressiveJPEG = `
	/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAA0JCgsKCA0LCgsODg0PEyAVExISEyccHhcgLikxMC4pLSwzOko+MzZGNywtQFdBRkxO
	UlNSMj5aYVpQYEpRUk//wgALCAAgADABAREA/8QAGgAAAgMBAQAAAAAAAAAAAAAAAwQAAQUCBv/aAAgBAQAAAAHy5TrsJ6BOyEwN
	C7ZJgSR7lP8A/8QAHBAAAgIDAQEAAAAAAAAAAAAAAAIDBAUQEwEg/9oACAEBAAEFAhI2cgh7CozEFd59VSmUDHGL1VKjeKVJEjMc
	Yv5r2OBBYeDX/8QAIRAAAQMDBAMAAAAAAAAAAAAAAQACEQMigRASIVEgYXH/2gAIAQEABj8CVolG6IVrSfgR2Ecd6OT0/CqYVTGj
	k6SAnbzEqphVMeLrZn2jsA570//EACAQAAECBwADAAAAAAAAAAAAAAARIRAxUXGBwfABIEH/2gAIAQEAAT8hFOUm5bX8UU2ubg0y
	1VVhp2atnLJ0ycsw07JlxJ+UqUSiNc6ZOWfW0ehB5lqopD//2gAIAQEAAAAQxt15/8QAIRAAAgEEAQUBAAAAAAAAAAAAAREAITFR
	YYEQIDBB0eH/2gAIAQEAAT8QmL7YCdrnU+vE3sYnqS6hHZqbScg6kkDg+GqR3rDfVtynP4haqsNjvd/y2D0czaTkVUkiMnp//9k=`

// Cut off between two passes, a progressive JPEG is a whole picture that is
// blurred, and blurred digits read wrong. It is refused like any cut one.
func TestDecodeImageRefusesAProgressiveJPEGCutOffBetweenPasses(t *testing.T) {
	frame, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(progressiveJPEG), ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeImage(bytes.NewReader(frame)); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(frame); n++ {
		if _, err := decodeImage(bytes.NewReader(frame[:n])); err == nil {
			t.Errorf("a progressive frame cut to %d of %d bytes was taken", n, len(frame))
		}
	}
}

// A sequential JPEG can have several scans too, one for each component.
func TestOnePass(t *testing.T) {
	sof := func(marker, components byte) []byte {
		b := []byte{0xFF, marker, 0, 8 + 3*components, 8, 0, 16, 0, 16, components}
		return append(b, make([]byte, 3*components)...)
	}
	sos := func(components byte) []byte {
		b := []byte{0xFF, 0xDA, 0, 6 + 2*components, components}
		return append(b, make([]byte, 2*components+3+8)...)
	}
	join := func(parts ...[]byte) []byte {
		return append([]byte{0xFF, 0xD8}, bytes.Join(parts, nil)...)
	}
	comment := []byte{0xFF, 0xFE, 0, 6, 0xFF, 0xC2, 0xFF, 0xDA}
	for name, c := range map[string]struct {
		jpeg []byte
		want bool
	}{
		"colour":                        {join(sof(0xC0, 3), sos(3)), true},
		"grey":                          {join(sof(0xC0, 1), sos(1)), true},
		"extended":                      {join(sof(0xC1, 3), sos(3)), true},
		"markers inside a comment":      {join(comment, sof(0xC0, 3), sos(3)), true},
		"padding before a marker":       {join([]byte{0xFF, 0xFF}, sof(0xC0, 3), []byte{0xFF}, sos(3)), true},
		"progressive":                   {join(sof(0xC2, 3), sos(3)), false},
		"a scan for each component":     {join(sof(0xC0, 3), sos(1), sos(1), sos(1)), false},
		"no frame header":               {join(sos(3)), false},
		"cut before the scan":           {join(sof(0xC0, 3)), false},
		"nothing":                       {nil, false},
		"something between the markers": {join(sof(0xC0, 3), []byte{0, 0}, sos(3)), false},
	} {
		if got := onePass(c.jpeg); got != c.want {
			t.Errorf("%s: onePass = %v, want %v", name, got, c.want)
		}
	}
}

func selfSigned(t *testing.T, key any, public any) []byte {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(0x5A), Subject: pkix.Name{CommonName: "camera"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, public, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// oldHTTPS are the ways an old camera's https differs from today's. All
// three have an RSA certificate.
func oldHTTPS(t *testing.T) map[string]*tls.Config {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	certs := []tls.Certificate{{Certificate: [][]byte{selfSigned(t, key, key.Public())}, PrivateKey: key}}
	noForwardSecrecy := []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA, tls.TLS_RSA_WITH_AES_256_CBC_SHA}
	return map[string]*tls.Config{
		"TLS 1.0":                        {Certificates: certs, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10},
		"TLS 1.1":                        {Certificates: certs, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11},
		"TLS 1.2, RSA key exchange":      {Certificates: certs, MaxVersion: tls.VersionTLS12, CipherSuites: noForwardSecrecy},
		"TLS 1.0, RSA key exchange":      {Certificates: certs, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10, CipherSuites: noForwardSecrecy},
		"TLS 1.0, 3DES and nothing else": {Certificates: certs, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10, CipherSuites: []uint16{tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA}},
	}
}

func okAnswer(frame []byte) []byte {
	return append([]byte(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(frame))), frame...)
}

// tls_insecure reaches a camera whose https is from before today's, and
// still uses the best a newer one has.
func TestGrabReachesAnOldHTTPSCameraWithTLSInsecure(t *testing.T) {
	cams := oldHTTPS(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cams["today's"] = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{selfSigned(t, key, key.Public())}, PrivateKey: key}}}
	for name, cfg := range cams {
		t.Run(name, func(t *testing.T) {
			url, versions := rawCamera(t, okAnswer(testJPEG(t)), false, cfg)
			if _, err := NewHTTPSource(url, HTTPOptions{TLSInsecure: true}).Grab(context.Background()); err != nil {
				t.Fatalf("Grab: %v", err)
			}
			want := cfg.MaxVersion
			if want == 0 {
				want = tls.VersionTLS13
			}
			if got := <-versions; got != want {
				t.Errorf("agreed on %s, want %s", tls.VersionName(got), tls.VersionName(want))
			}
		})
	}
}

// Without tls_insecure the old encryption stays refused, with an error that
// says what allows it. With it set, an error no longer tells people to set
// it.
func TestGrabRefusesOldHTTPSWithoutTLSInsecure(t *testing.T) {
	for name, cfg := range oldHTTPS(t) {
		t.Run(name, func(t *testing.T) {
			url, versions := rawCamera(t, okAnswer(testJPEG(t)), false, cfg)
			_, err := NewHTTPSource(url, HTTPOptions{}).Grab(context.Background())
			if !errors.Is(err, ErrOldHTTPS) {
				t.Fatalf("err = %v, want ErrOldHTTPS", err)
			}
			if !strings.Contains(err.Error(), "tls_insecure: true") || !strings.Contains(err.Error(), "tls: ") {
				t.Errorf("err = %v, want what to set and Go's own words", err)
			}
			if len(versions) != 0 {
				t.Errorf("a connection was made over %s", tls.VersionName(<-versions))
			}
		})
	}
	// A camera that wants something watchglass has in neither mode.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	url, _ := rawCamera(t, nil, false, &tls.Config{
		Certificates:       []tls.Certificate{{Certificate: [][]byte{selfSigned(t, key, key.Public())}, PrivateKey: key}},
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return nil, errors.New("no") },
	})
	if _, err := NewHTTPSource(url, HTTPOptions{TLSInsecure: true}).Grab(context.Background()); err == nil || errors.Is(err, ErrOldHTTPS) {
		t.Errorf("err = %v, want a plain one", err)
	}
}

// Some devices make themselves a certificate with a negative serial number,
// which Go stopped reading in 1.23. go.mod turns that back (godebug
// x509negativeserial), since the number means nothing to watchglass.
func TestGrabTakesACertificateWithANegativeSerialNumber(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := selfSigned(t, key, key.Public())
	// Version 3, then the serial number: one byte, 0x5A.
	serial := []byte{0xA0, 0x03, 0x02, 0x01, 0x02, 0x02, 0x01, 0x5A}
	if bytes.Count(der, serial) != 1 {
		t.Fatal("the certificate's serial number isn't where it should be")
	}
	der[bytes.Index(der, serial)+len(serial)-1] = 0xDA
	url, _ := rawCamera(t, okAnswer(testJPEG(t)), false, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if _, err := NewHTTPSource(url, HTTPOptions{TLSInsecure: true}).Grab(context.Background()); err != nil {
		t.Fatalf("Grab: %v", err)
	}
}
