package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/darrenhuai/watchglass/internal/demo"
)

// redirectTo sends every request to base plus the path and query asked
// for, with prefix before the path, as a camera or a proxy that forces
// https does.
func redirectTo(base, prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", base+prefix+r.URL.RequestURI())
		w.WriteHeader(http.StatusFound)
	})
}

// basicFrame serves a frame to user and pass over Basic auth, and notes
// every Authorization header it is sent.
func basicFrame(user, pass string, seen *[]string) http.Handler {
	var mu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*seen = append(*seen, r.Header.Get("Authorization"))
		mu.Unlock()
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="cam"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		frame, _ := demo.FramePNG(demo.SevenSeg, 0)
		w.Header().Set("Content-Type", "image/png")
		w.Write(frame)
	})
}

// The login in the URL answers the camera it was typed for, also where
// that camera redirects to its https port.
func TestGrabKeepsTheLoginOverARedirectToHTTPS(t *testing.T) {
	t.Run("Basic", func(t *testing.T) {
		var seen []string
		cam := httptest.NewTLSServer(basicFrame("admin", "campw", &seen))
		defer cam.Close()
		front := httptest.NewServer(redirectTo(cam.URL, ""))
		defer front.Close()
		s := NewHTTPSource(withCreds(front.URL, "admin", "campw")+"/snap.jpg", HTTPOptions{TLSInsecure: true})
		for i := 0; i < 2; i++ {
			if _, err := s.Grab(context.Background()); err != nil {
				t.Fatalf("grab %d: %v", i+1, err)
			}
		}
	})
	t.Run("Digest", func(t *testing.T) {
		cam, ok := digestServer(t, "MD5", "admin", "campw", true)
		front := httptest.NewServer(redirectTo(cam.URL, ""))
		defer front.Close()
		s := NewHTTPSource(withCreds(front.URL, "admin", "campw")+"/snap.jpg?channel=1", HTTPOptions{TLSInsecure: true})
		for i := 0; i < 3; i++ {
			if _, err := s.Grab(context.Background()); err != nil {
				t.Fatalf("grab %d: %v", i+1, err)
			}
		}
		if n := atomic.LoadInt32(ok); n != 3 {
			t.Errorf("the camera accepted %d grabs, want 3", n)
		}
	})
}

// A redirect to another path on the same camera: a Digest answer is for
// one path, so the second path needs one of its own, on the first grab and
// on every later one.
func TestGrabAnswersDigestAfterARedirectToAnotherPath(t *testing.T) {
	for _, c := range []struct {
		name     string
		absolute bool // the Location header names the host too
		gated    bool // the redirect itself asks for the login first
	}{{"relative", false, false}, {"absolute", true, false}, {"relative, login before it", false, true}, {"absolute, login before it", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			cam, ok := digestServer(t, "MD5", "admin", "campw", false)
			inner := cam.Config.Handler
			cam.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/old.jpg" {
					inner.ServeHTTP(w, r)
					return
				}
				if c.gated {
					rec := httptest.NewRecorder()
					if inner.ServeHTTP(rec, r); rec.Code != http.StatusOK {
						for _, v := range rec.Header().Values("WWW-Authenticate") {
							w.Header().Add("WWW-Authenticate", v)
						}
						w.WriteHeader(rec.Code)
						return
					}
				}
				base := ""
				if c.absolute {
					base = "http://" + r.Host
				}
				w.Header().Set("Location", base+"/new.jpg?size=full")
				w.WriteHeader(http.StatusFound)
			})
			s := NewHTTPSnapshot(withCreds(cam.URL, "admin", "campw") + "/old.jpg")
			before := int32(0)
			for i := 0; i < 3; i++ {
				if _, err := s.Grab(context.Background()); err != nil {
					t.Fatalf("grab %d: %v", i+1, err)
				}
				if n := atomic.LoadInt32(ok); n <= before {
					t.Fatalf("grab %d: the camera accepted no login", i+1)
				} else {
					before = n
				}
			}
		})
	}
}

// The login never goes to another host, another port of the same one, or
// from https back to http.
func TestGrabKeepsTheLoginFromOtherServers(t *testing.T) {
	const basic = "Basic YWRtaW46Y2FtcHc=" // admin:campw
	var seen []string
	other := httptest.NewServer(basicFrame("admin", "campw", &seen))
	defer other.Close()
	localhost := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)

	plain := httptest.NewServer(redirectTo(other.URL, ""))
	defer plain.Close()
	toName := httptest.NewServer(redirectTo(localhost, ""))
	defer toName.Close()
	tls := httptest.NewTLSServer(redirectTo(other.URL, ""))
	defer tls.Close()

	for name, from := range map[string]string{"another port": plain.URL, "another host": toName.URL, "https to http": tls.URL} {
		t.Run(name, func(t *testing.T) {
			seen = nil
			_, err := NewHTTPSource(withCreds(from, "admin", "campw")+"/snap", HTTPOptions{TLSInsecure: true}).Grab(context.Background())
			if err == nil || !strings.Contains(err.Error(), "status 401") {
				t.Errorf("err = %v, want status 401", err)
			}
			if len(seen) == 0 {
				t.Fatal("the redirect wasn't followed")
			}
			for _, a := range seen {
				if a == basic || strings.HasPrefix(a, "Digest") {
					t.Errorf("the other server was sent the login: %q", a)
				}
			}
		})
	}
}

// A redirect that leads back to itself ends with an error, as Go's own
// client has it.
func TestGrabStopsFollowingARedirectLoop(t *testing.T) {
	var n int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer ts.Close()
	_, err := NewHTTPSnapshot(ts.URL + "/x").Grab(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Errorf("err = %v, want it to say it stopped after 10 redirects", err)
	}
	if got := atomic.LoadInt32(&n); got != 10 {
		t.Errorf("%d requests, want 10", got)
	}
}

// One WWW-Authenticate line can hold several challenges (RFC 9110,
// section 11.6.1), which a proxy in front of a camera makes of two lines.
func TestPickDigestReadsChallengesThatShareALine(t *testing.T) {
	const digest = `Digest realm="a, b", qop="auth,auth-int", nonce="n1", opaque="o1", algorithm=MD5`
	cases := []struct{ name, header, nonce, realm, algorithm string }{
		{"Digest alone", digest, "n1", "a, b", "MD5"},
		{"Basic first", `Basic realm="cam", ` + digest, "n1", "a, b", "MD5"},
		{"Basic last", digest + `, Basic realm="cam"`, "n1", "a, b", "MD5"},
		{"Basic without a realm", "Basic, " + digest, "n1", "a, b", "MD5"},
		{"the stronger of two", digest + `, Digest realm="c", qop="auth", nonce="n2", algorithm=SHA-256`, "n2", "c", "SHA-256"},
		{"a token68 scheme first", "Negotiate YIIabc==, " + digest, "n1", "a, b", "MD5"},
		{"spaces around =", `Basic realm = "cam", Digest realm = "a, b", qop = "auth", nonce = "n1"`, "n1", "a, b", "MD5"},
		{"a scheme's name in a quoted value", `Digest realm="x, Basic realm=y", nonce="n1", qop="auth"`, "n1", "x, Basic realm=y", "MD5"},
		{"an escaped quote", `Digest realm="say \"hi\", Digest", nonce="n1", qop="auth"`, "n1", `say "hi", Digest`, "MD5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch, ok := pickDigest([]string{c.header})
			if !ok {
				t.Fatal("no Digest challenge found")
			}
			if ch.nonce != c.nonce || ch.realm != c.realm || ch.algorithm != c.algorithm || !ch.qopAuth {
				t.Errorf("got %+v, want nonce %q, realm %q, %s with qop auth", ch, c.nonce, c.realm, c.algorithm)
			}
		})
	}
	if ch, ok := pickDigest([]string{`Basic realm="Digest, nonce=\"x\""`}); ok {
		t.Errorf("a Basic challenge was read as Digest: %+v", ch)
	}
}
