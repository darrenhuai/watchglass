package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The passwords below are made up. Each is two words no error has, with
// something between them, so any piece that is shown is seen.
var (
	pwWords = []string{"kestrel", "magpie"}

	// testPasswords are passwords as people type them into a URL. The
	// camera has to be named whatever is in them.
	testPasswords = []string{
		"kestrelmagpie",
		"kestrel&magpie", "kestrel_magpie", "kestrel/magpie", "kestrel#magpie",
		"kestrel?magpie", "kestrel=magpie", "kestrel%magpie", "kestrel magpie",
		"kestrel&b=magpie", "kestrel_b=magpie", "kestrel?b=magpie", "kestrel/b=magpie",
		"kestrel&a_b/c#d?e=f%magpie", "kestrel a&b_c/d#e?f=g%magpie",
		// Percent-encoded, whole or in part.
		"kestrel%26magpie", "kestrel%26channel=magpie", "%6Bestrel%2Fmagpie", "kestrel%20magpie", "kestrel%3Dmagpie",
		// Like a port, and like a parameter.
		"2024#kestrelmagpie", "12/kestrelmagpie", "pass=kestrelmagpie", "kestrel:magpie",
		"kestrel'magpie", `kestrel"magpie`, "kestrel<magpie>",
	}

	// testForms are the places a camera's URL has its login in; PW is the
	// password. shown is what must still be there.
	testForms = []struct {
		name, url string
		shown     []string
	}{
		{"user:password@, rtsp", "rtsp://admin:PW@192.0.2.7:554/live/ch1", []string{"rtsp://admin:", "@192.0.2.7:554/live/ch1"}},
		{"user:password@, http", "http://admin:PW@192.0.2.7/snap.jpg?channel=1", []string{"http://admin:", "@192.0.2.7/snap.jpg?channel=1"}},
		{"user:password@, a user and a host by name", "rtsp://cam1user:PW@camera.local/live", []string{"rtsp://cam1user:", "@camera.local/live"}},
		{"?password=", "http://192.0.2.7/cgi-bin/api.cgi?cmd=Snap&user=admin&password=PW&channel=1", []string{"192.0.2.7/cgi-bin/api.cgi?cmd=Snap&user=admin&password=", "&channel=1"}},
		{"&password= in the path", "rtsp://192.0.2.7:554/user=admin&password=PW&channel=1&stream=0.sdp?real_stream", []string{"rtsp://192.0.2.7:554/user=admin&password=", "&channel=1&stream=0.sdp?real_stream"}},
		{"_password= in the path", "rtsp://192.0.2.7:554/user=admin_password=PW_channel=1_stream=0.sdp?real_stream", []string{"rtsp://192.0.2.7:554/user=admin_password=", "_channel=1_stream=0.sdp?real_stream"}},
		{"loginpas", "http://192.0.2.7:81/snapshot.cgi?channel=1&loginuse=admin&loginpas=PW", []string{"http://192.0.2.7:81/snapshot.cgi?channel=1&loginuse=admin&loginpas="}},
		{"upper case", "http://192.0.2.7/CGI?USER=admin&PASSWORD=PW&CHANNEL=1", []string{"192.0.2.7/CGI?USER=admin&PASSWORD=", "&CHANNEL=1"}},
		{"upper case in the path", "rtsp://192.0.2.7/User=admin_PassWord=PW_Channel=1", []string{"rtsp://192.0.2.7/User=admin_PassWord=", "_Channel=1"}},
		{"token", "http://192.0.2.7/snap.jpg?channel=1&access_token=PW", []string{"192.0.2.7/snap.jpg?channel=1&access_token="}},
	}
)

// eachSource calls f with every form holding every password, as an rtsp or
// http source and inside an ffmpeg: source with other arguments around it.
func eachSource(f func(src string, shown []string)) {
	for _, form := range testForms {
		for _, pw := range testPasswords {
			u := strings.ReplaceAll(form.url, "PW", pw)
			f(u, form.shown)
			f("ffmpeg:-rtsp_transport udp -i "+u+" -vf scale=640:-1", append([]string{"ffmpeg:-rtsp_transport udp -i ", " -vf scale=640:-1"}, form.shown...))
		}
	}
}

// freshLogins starts the login gate again with no refused logins and a
// clock that stands still, until the test ends. Grabs of two passwords on
// one camera can share a key (a password in the path isn't in it), so
// without this the second is held back by the first one's refusal.
func freshLogins(t *testing.T) {
	t.Helper()
	old, now := logins, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	logins = &gate{now: func() time.Time { return now }, byID: map[string]*refusal{}}
	t.Cleanup(func() { logins = old })
}

// noPassword fails the test when text shows any of a test password.
func noPassword(t *testing.T, what, src, text string) {
	t.Helper()
	low := strings.ToLower(text)
	for _, w := range append(pwWords, "%6bestrel", "estrel", "agpie") {
		if strings.Contains(low, w) {
			t.Errorf("%s shows part of the password:\n  source: %s\n  text:   %s", what, src, text)
			return
		}
	}
}

// The text of a source, on a page or in an error, has none of the password
// and still says which camera and channel it is.
func TestSourceTextHidesThePassword(t *testing.T) {
	n := 0
	eachSource(func(src string, shown []string) {
		n++
		texts := map[string]string{"RedactText": RedactText(src)}
		if !strings.HasPrefix(src, "ffmpeg:") {
			texts["RedactURL"] = RedactURL(src)
		}
		for what, text := range texts {
			noPassword(t, what, src, text)
			for _, s := range shown {
				if !strings.Contains(text, s) {
					t.Errorf("%s no longer shows %q:\n  source: %s\n  text:   %s", what, s, src, text)
				}
			}
			if again := RedactText(text); again != text {
				t.Errorf("masking %q again gives %q", text, again)
			}
		}
	})
	t.Logf("%d sources", n)
}

// ffmpegSays is what ffmpeg 9 prints when it can't open the arguments it
// was given: the input in full, and a later argument that is no option as
// an output file. For a login it misreads it names the host it took from
// it (checked against ffmpeg 9.0.1 with a local server).
func ffmpegSays(args []string, why string) string {
	var b strings.Builder
	b.WriteString("exit status 1")
	sep := ": "
	line := func(format string, a ...any) {
		fmt.Fprintf(&b, sep+"[in#0 @ 000001f693b494c0] "+format+"\n", a...)
		sep = ""
	}
	for i, a := range args {
		switch {
		case i > 0 && args[i-1] == "-i":
			if _, rest, ok := strings.Cut(a, "://"); ok {
				host := rest
				if i := strings.IndexAny(rest, "/?#"); i >= 0 {
					host = rest[:i]
				}
				line("Failed to resolve hostname %s: Name or service not known", host[strings.LastIndex(host, "@")+1:])
			}
			line("Error opening input: %s", why)
			line("Error opening input file %s.", a)
			line("Unable to open '%s'", a)
		case i > 0 && !strings.HasPrefix(a, "-") && !strings.HasPrefix(args[i-1], "-"):
			line("Unable to choose an output format for '%s'; use a standard extension for the filename", a)
			line("Error opening output file %s.", a)
		}
	}
	return strings.TrimSpace(b.String())
}

// Every error an ffmpeg grab gives: out of time with and without output,
// an ordinary failure, a refused login and the grabs held back after it.
func TestFFmpegErrorsHideThePassword(t *testing.T) {
	eachSource(func(src string, _ []string) {
		if strings.HasPrefix(src, "http://") {
			return // read without ffmpeg
		}
		f, err := NewFFmpeg(src)
		if err != nil {
			t.Fatal(err)
		}
		grab := func(what string, run ffmpegRunFunc) {
			f.run = run
			for range 2 { // the second one is held back after a refused login
				_, err := f.Grab(context.Background())
				if err == nil {
					t.Fatalf("%s: no error for %s", what, src)
				}
				noPassword(t, what, src, err.Error())
				if strings.Count(err.Error(), "://") == 0 && what == "refused" {
					t.Errorf("%s: the error no longer names the camera:\n  source: %s\n  text:   %s", what, src, err)
				}
			}
		}
		freshLogins(t)
		f.Timeout = time.Nanosecond
		grab("out of time, nothing printed", hangUntilKilled)
		grab("out of time", func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			<-ctx.Done()
			return nil, errors.New(ffmpegSays(args, "Connection timed out"))
		})
		f.Timeout = time.Minute
		grab("an ordinary failure", func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			return nil, errors.New(ffmpegSays(args, "Connection refused"))
		})
		grab("refused", func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			return nil, errors.New(ffmpegSays(args, "Server returned 401 Unauthorized (authorization failed)"))
		})
	})
	if _, err := NewFFmpeg("http://admin:kestrel@192.0.2.7/"); err == nil || strings.Contains(err.Error(), "kestrel") {
		t.Errorf("a source ffmpeg doesn't read: %v", err)
	}
}

// Every error an http grab gives: no connection, out of time, a status, a
// refused login and the grab held back after it, a redirect that quotes
// the URL, and a URL Go can't read.
func TestHTTPErrorsHideThePassword(t *testing.T) {
	status := http.StatusNotFound
	cam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			// The client's error quotes the URL it was sent to.
			w.Header().Set("Location", "gopher://192.0.2.8/login.htm?from="+url.QueryEscape(r.RequestURI)+"&"+r.URL.RawQuery)
		}
		w.WriteHeader(status)
	}))
	defer cam.Close()
	host := strings.TrimPrefix(cam.URL, "http://")
	// A dial error names the host Go took from the URL. Nothing here may
	// look one up for real: a misread login's is part of the password.
	lookup := func(host string) error {
		return fmt.Errorf("dial tcp: lookup %s on 192.0.2.53:53: no such host", host)
	}
	noHost := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, lookup(r.URL.Host)
	})}
	toCam := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != host && r.URL.Scheme == "http" {
			return nil, lookup(r.URL.Host)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	for _, form := range testForms {
		if !strings.HasPrefix(form.url, "http://") {
			continue
		}
		for _, pw := range testPasswords {
			for what, st := range map[string]int{"404": 404, "401": 401, "403": 403, "redirected": http.StatusFound} {
				freshLogins(t)
				status = st
				for range 2 {
					u, _ := url.Parse(form.url)
					src := strings.ReplaceAll(strings.Replace(form.url, u.Host, host, 1), "PW", pw)
					h := NewHTTPSnapshot(src)
					h.Client = toCam
					if _, err := h.Grab(context.Background()); err == nil {
						t.Fatalf("%s: no error for %s", what, src)
					} else {
						noPassword(t, what, src, err.Error())
					}
				}
			}
			freshLogins(t)
			src := strings.ReplaceAll(form.url, "PW", pw)
			h := NewHTTPSnapshot(src)
			h.Client = noHost
			_, err := h.Grab(context.Background())
			if err == nil {
				t.Fatalf("no error for %s", src)
			}
			noPassword(t, "no connection", src, err.Error())
			late := NewHTTPSnapshot(src)
			late.Client = toCam
			late.Timeout = time.Nanosecond
			if _, err = late.Grab(context.Background()); err == nil {
				t.Fatalf("no error for %s", src)
			}
			noPassword(t, "out of time", src, err.Error())
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// What is shown of a URL, exactly, on its own and in an error.
func TestRedactedForms(t *testing.T) {
	for in, want := range map[string]string{
		// K22.2.
		"rtsp://cam/user=admin_password=word_channel=1_stream=0.sdp":    "rtsp://cam/user=admin_password=xxxxx_channel=1_stream=0.sdp",
		"rtsp://cam/user=admin_password=_channel=1_stream=0.sdp":        "rtsp://cam/user=admin_password=xxxxx_channel=1_stream=0.sdp",
		"http://cam/snapshot.cgi?loginuse=admin&loginpas=word":          "http://cam/snapshot.cgi?loginuse=admin&loginpas=xxxxx",
		"http://cam/snapshot.cgi?loginpas=word&loginuse=admin&res=0":    "http://cam/snapshot.cgi?loginpas=xxxxx&loginuse=admin&res=0",
		"http://cam/videostream.cgi?user=admin&pwd=word&resolution=32":  "http://cam/videostream.cgi?user=admin&pwd=xxxxx&resolution=32",
		"http://bi/image/cam1?user=me&pw=word&q=80":                     "http://bi/image/cam1?user=me&pw=xxxxx",
		"http://cam/a?next=1&x-api-key=word&w=640":                      "http://cam/a?next=1&x-api-key=xxxxx&w=640",
		"http://cam/a?pass%77ord=word&channel=1":                        "http://cam/a?pass%77ord=xxxxx&channel=1",
		"rtsp://cam/user%3Dadmin%26password%3Dword%26channel%3D1":       "rtsp://cam/user%3Dadmin%26password%3Dxxxxx%26channel%3D1",
		"rtsp://admin%3Aword@cam/stream1":                               "rtsp://admin%3Axxxxx@cam/stream1",
		"rtsp://admin:word%40cam/stream1":                               "rtsp://admin:xxxxx%40cam/stream1",
		"rtsp://me@mail.example:word@192.0.2.7/stream1":                 "rtsp://me@mail.example:xxxxx@192.0.2.7/stream1",
		"rtsp://me@mail.example:wo/rd@192.0.2.7/stream1":                "rtsp://me@mail.example:xxxxx@192.0.2.7/stream1",
		"rtsp://admin:P@ss#1@192.0.2.7/stream1":                         "rtsp://admin:xxxxx@192.0.2.7/stream1",
		"rtsp://admin:P@ss/1@192.0.2.7/stream1":                         "rtsp://admin:xxxxx@192.0.2.7/stream1",
		"rtsp://admin:12/34@cam/stream1":                                "rtsp://admin:xxxxx@cam/stream1",
		"rtsp://:word@cam/stream1":                                      "rtsp://:xxxxx@cam/stream1",
		"rtsp://admin:@cam/stream1":                                     "rtsp://admin:xxxxx@cam/stream1",
		"http://go2rtc:1984/api/frame.jpeg?src=rtsp://a:word@cam/s1":    "http://go2rtc:1984/api/frame.jpeg?src=rtsp://a:xxxxx@cam/s1",
		"http://go2rtc:1984/f?src=rtsp%3A%2F%2Fa%3Aword%40cam%2Fs1&w=9": "http://go2rtc:1984/f?src=rtsp%3A%2F%2Fa%3Axxxxx%40cam%2Fs1&w=9",
		// A password that starts like a port, then a "/", and a host by name.
		"rtsp://cam1user:12/word@camera.local/live":      "rtsp://cam1user:xxxxx@camera.local/live",
		"rtsp://me.x:12/word@camera.local/live":          "rtsp://me.x:xxxxx@camera.local/live",
		"rtsp://john.smith:12/05/1990@camera.local/live": "rtsp://john.smith:xxxxx@camera.local/live",
		"http://cam1user:12/word@camera.local/snap.jpg":  "http://cam1user:xxxxx@camera.local/snap.jpg",
		"rtsp://john:12/05/1990@camera.local/live":       "rtsp://john:xxxxx@camera.local/live",
		"rtsp://john:12/05/1990@camera.local:554/live":   "rtsp://john:xxxxx@camera.local:554/live",
		"rtsp://john:12/05/1990@camera.local?channel=1":  "rtsp://john:xxxxx@camera.local?channel=1",
		// More names a password or a key goes by.
		"http://cam/snap.jpg?key=word&channel=1":         "http://cam/snap.jpg?key=xxxxx&channel=1",
		"http://cam/snap.jpg?sig=word&channel=1":         "http://cam/snap.jpg?sig=xxxxx&channel=1",
		"http://cam/snap.jpg?pin=word&channel=1":         "http://cam/snap.jpg?pin=xxxxx&channel=1",
		"http://cam/snap.jpg?passcode=word&channel=1":    "http://cam/snap.jpg?passcode=xxxxx&channel=1",
		"http://cam/snap.jpg?psd=word&channel=1":         "http://cam/snap.jpg?psd=xxxxx&channel=1",
		"http://cam/snap.jpg?credentials=word&channel=1": "http://cam/snap.jpg?credentials=xxxxx&channel=1",
		"http://cam/snap.jpg?Pass_Word=word&channel=1":   "http://cam/snap.jpg?Pass_Word=xxxxx&channel=1",
		"http://cam/snap.jpg?user_pwd=word&channel=1":    "http://cam/snap.jpg?user_pwd=xxxxx&channel=1",
		// Nothing secret in these.
		"http://cam:8080/snap@2x.jpg":              "http://cam:8080/snap@2x.jpg",
		"http://192.0.2.7:8080/@garage/snap.jpg":   "http://192.0.2.7:8080/@garage/snap.jpg",
		"http://cam:8080/users/@me/photo.jpg":      "http://cam:8080/users/@me/photo.jpg",
		"http://cdn.local:8080/npm/pkg@1.2.3/x.js": "http://cdn.local:8080/npm/pkg@1.2.3/x.js",
		// A host and its port, then an "@" and a host by name in the path.
		"http://192.0.2.7:8080/users/me@example.com/photo.jpg":   "http://192.0.2.7:8080/users/me@example.com/photo.jpg",
		"rtsp://192.0.2.7:554/live/user@site.example/stream":     "rtsp://192.0.2.7:554/live/user@site.example/stream",
		"http://camera.local:8080/share/me@example.com/snap.jpg": "http://camera.local:8080/share/me@example.com/snap.jpg",
		"http://nvr.home.arpa:8080/u/me@example.com/snap.jpg":    "http://nvr.home.arpa:8080/u/me@example.com/snap.jpg",
		"http://cam:8080/img/front@2x.jpg":                       "http://cam:8080/img/front@2x.jpg",
		"http://cam/snap.jpg?keyint=25&spin=1&pinned=1":          "http://cam/snap.jpg?keyint=25&spin=1&pinned=1",
		"http://go2rtc:1984/api/frame.jpeg?src=cam@home":         "http://go2rtc:1984/api/frame.jpeg?src=cam@home",
		"http://[fe80::1]:8080/snap@2x.jpg":                      "http://[fe80::1]:8080/snap@2x.jpg",
		"rtsp://viewer@cam:554/stream1":                          "rtsp://viewer@cam:554/stream1",
		"rtsp://viewer@cam:554/stream@1":                         "rtsp://viewer@cam:554/stream@1",
		"http://cam/snap.jpg?bypass=1&compass=n&ch=1":            "http://cam/snap.jpg?bypass=1&compass=n&ch=1",
		"http://cam/snap.jpg?channel=1&password":                 "http://cam/snap.jpg?channel=1&password",
		"rtsp://cam:554/Streaming/Channels/101":                  "rtsp://cam:554/Streaming/Channels/101",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q)\n  = %q\nwant %q", in, got, want)
		}
		if got := RedactText("Error opening input file " + in + " (x)"); got != "Error opening input file "+want+" (x)" {
			t.Errorf("RedactText of an error with %q\n  = %q", in, got)
		}
	}
	// An ffmpeg: source's arguments.
	for in, want := range map[string]string{
		"ffmpeg:-f gdigrab -offset_x 0 -i desktop":                      "ffmpeg:-f gdigrab -offset_x 0 -i desktop",
		"ffmpeg:-f dshow -video_size 1280x720 -i video=Cam":             "ffmpeg:-f dshow -video_size 1280x720 -i video=Cam",
		"ffmpeg:-headers X-Api-Key:word -i http://cam/video":            "ffmpeg:-headers xxxxx -i http://cam/video",
		"ffmpeg:-headers Authorization: Basic d29yZA== -i http://cam/v": "ffmpeg:-headers xxxxx -i http://cam/v",
		"ffmpeg:-passphrase wordword12 -i srt://cam:9000":               "ffmpeg:-passphrase xxxxx -i srt://cam:9000",
		"ffmpeg:-i srt://cam:9000?passphrase=wordword12&mode=caller":    "ffmpeg:-i srt://cam:9000?passphrase=xxxxx&mode=caller",
		"ffmpeg:-http_proxy http://u:word@p:3128 -i http://cam/v":       "ffmpeg:-http_proxy http://u:xxxxx@p:3128 -i http://cam/v",
		"ffmpeg:-i rtsp://admin:my -word@cam/s1 -an":                    "ffmpeg:-i rtsp://admin:xxxxx@cam/s1 -an",
		"ffmpeg: -i rtsp://admin:my word@cam/s1":                        "ffmpeg: -i rtsp://admin:xxxxx@cam/s1",
		"ffmpeg:rtsp://admin:my word@cam/s1":                            "ffmpeg:rtsp://admin:xxxxx@cam/s1",
		`ffmpeg:-f lavfi -i movie=rtsp\://admin:word@cam/s1`:            `ffmpeg:-f lavfi -i movie=rtsp\://admin:xxxxx@cam/s1`,
		"v4l2:/dev/video0": "v4l2:/dev/video0",
	} {
		if got := RedactText(in); got != want {
			t.Errorf("RedactText(%q)\n  = %q\nwant %q", in, got, want)
		}
	}
	// Errors: only what is secret goes.
	for in, want := range map[string]string{
		`Get "http://cam/?password=my word&channel=1": dial tcp: connection refused`: `Get "http://cam/?password=xxxxx&channel=1": dial tcp: connection refused`,
		"Unable to open 'rtsp://a:my word@cam/s1': no":                               "Unable to open 'rtsp://a:xxxxx@cam/s1': no",
		"Connection to tcp://cam:554?timeout=0 failed: Connection refused":           "Connection to tcp://cam:554?timeout=0 failed: Connection refused",
		"snapshot http://cam:8080: status 404, see me@example":                       "snapshot http://cam:8080: status 404, see me@example",
		"ffmpeg: rtsp://a:word@cam/s1: 401 Unauthorized (not asked)":                 "ffmpeg: rtsp://a:xxxxx@cam/s1: 401 Unauthorized (not asked)",
	} {
		if got := RedactText(in); got != want {
			t.Errorf("RedactText(%q)\n  = %q\nwant %q", in, got, want)
		}
	}
}

// Text that breaks off inside the password, as ffmpeg's own log lines do
// at 1024 bytes, shows none of it when the source is known.
func TestRedactTextOfAQuoteThatBreaksOff(t *testing.T) {
	eachSource(func(src string, _ []string) {
		if strings.HasPrefix(src, "ffmpeg:") {
			return
		}
		for n := len("rtsp://"); n <= len(src); n++ {
			if !utf8.ValidString(src[:n]) {
				continue
			}
			got := RedactText("Error opening input file "+src[:n]+"\nnext line", src)
			for _, part := range []string{"kes", "mag", "%6B", "pie"} {
				if strings.Contains(got, part) {
					t.Errorf("cut to %q: %q", src[:n], got)
				}
			}
			if !strings.HasSuffix(got, "\nnext line") && !strings.ContainsAny(src, " ") {
				t.Errorf("cut to %q: the line after it is gone: %q", src[:n], got)
			}
		}
	})
}

// What a source with an unreadable login says instead of ffmpeg's or Go's
// words. The last part is the summary on the page, which is cut at 90
// characters.
func TestUnreadableLoginSaysWhatToChange(t *testing.T) {
	for src, want := range map[string]string{
		"rtsp://admin:P@magpie#1@192.0.2.7/s1":                  "rtsp://admin:xxxxx@192.0.2.7/s1" + encodeLogin,
		"rtsp://admin:kestrel/1@192.0.2.7/s1":                   "rtsp://admin:xxxxx@192.0.2.7/s1" + encodeLogin,
		"rtsp://john:12/05/magpie@camera.local/s1":              "rtsp://john:xxxxx@camera.local/s1" + encodeLogin,
		"ffmpeg:-i rtsp://admin:my magpie@192.0.2.7/s1":         "ffmpeg:-i rtsp://admin:xxxxx@192.0.2.7/s1" + splitLogin,
		"ffmpeg:-headers X-Api-Key: magpie -i http://192.0.2.7": "ffmpeg:-headers xxxxx -i http://192.0.2.7" + splitLogin,
		// These work, so ffmpeg's own words stay.
		"rtsp://admin:my magpie@192.0.2.7/s1":                         "",
		"rtsp://admin:50%magpie@192.0.2.7/s1":                         "",
		"rtsp://192.0.2.7/user=admin&password=a#b/c?magpie&channel=1": "",
		"rtsp://admin:magpie@192.0.2.7/s1":                            "",
		"http://cam:8080/snap@2x.jpg":                                 "",
		"http://cdn.local:8080/npm/pkg@1.2.3/x.js":                    "",
		"http://cam:8080/users/@me/photo.jpg":                         "",
		"http://192.0.2.7:8080/users/me@example.com/photo.jpg":        "",
		"http://camera.local:8080/share/me@example.com/snap.jpg":      "",
		"ffmpeg:-f gdigrab -i desktop":                                "",
	} {
		if got := unreadableLogin(src); got != want {
			t.Errorf("unreadableLogin(%q)\n  = %q\nwant %q", src, got, want)
		}
	}
	for _, s := range []string{encodeLogin, splitLogin} {
		last := s[strings.LastIndex(s, ": ")+2:]
		if n := utf8.RuneCountInString(last); n > 90 {
			t.Errorf("%q is %d characters, and the page cuts it at 90", last, n)
		}
	}

	freshLogins(t)
	f, _ := NewFFmpeg("rtsp://admin:P@magpie#1@192.0.2.7/s1")
	said := "exit status 1: [tcp @ 0x1] Failed to resolve hostname magpie: Name or service not known"
	f.run = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New(said) }
	_, err := f.Grab(context.Background())
	if want := "ffmpeg: exit status 1: rtsp://admin:xxxxx@192.0.2.7/s1" + encodeLogin; err == nil || err.Error() != want {
		t.Errorf("error = %v\nwant    %s", err, want)
	}
	// ffmpeg that isn't there, and one that printed nothing, say so.
	for _, e := range []string{`exec: "ffmpeg": executable file not found in $PATH`, "exit status 1"} {
		f.run = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New(e) }
		if _, err := f.Grab(context.Background()); err == nil || err.Error() != "ffmpeg: "+e {
			t.Errorf("error = %v, want ffmpeg: %s", err, e)
		}
	}
	// A refused login is still one, and still starts the wait.
	f, _ = NewFFmpeg("ffmpeg:-i rtsp://192.0.2.7/s1?password=my magpie&channel=1")
	f.run = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("exit status 1: Server returned 401 Unauthorized\nError opening output file magpie&channel=1.")
	}
	_, err = f.Grab(context.Background())
	if !errors.Is(err, ErrLoginRefused) || !strings.HasPrefix(err.Error(), "ffmpeg: exit status 1: 401 Unauthorized: ffmpeg:-i rtsp://192.0.2.7/s1?password=xxxxx&channel=1 can't be read: ") {
		t.Errorf("a refused login that was split: %v", err)
	}

	// Go's words for a URL it can't read quote the password too.
	for src, shown := range map[string]string{
		"http://admin:50%magpie@192.0.2.7/s.jpg": "snapshot http://admin:xxxxx@192.0.2.7/s.jpg" + encodeLogin,
		"http://admin:my magpie@192.0.2.7/s.jpg": "snapshot http://admin:xxxxx@192.0.2.7/s.jpg" + encodeLogin,
		"http://admin:magpie/1@192.0.2.7/s.jpg":  "snapshot http://admin:xxxxx@192.0.2.7/s.jpg" + encodeLogin,
		// Another mistake reads as before.
		"http://admin:magpie@192.0.2.7/100%/s.jpg": `snapshot http://admin:xxxxx@192.0.2.7/100%/s.jpg: parse "http://admin:xxxxx@192.0.2.7/100%/s.jpg": invalid URL escape "%/s"`,
	} {
		if _, err := NewHTTPSnapshot(src).Grab(context.Background()); err == nil || err.Error() != shown {
			t.Errorf("%s:\n  %v\nwant\n  %s", src, err, shown)
		}
	}
}

// An option's value that is a secret is masked in ffmpeg's words too.
func TestFFmpegSecretOptionValues(t *testing.T) {
	f, err := NewFFmpeg("ffmpeg:-decryption_key kestrelmagpie -headers X-Api-Key:kestrel -i http://192.0.2.7/video")
	if err != nil {
		t.Fatal(err)
	}
	f.run = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("exit status 1: Unable to parse option value \"kestrelmagpie\" as binary\nheader X-Api-Key:kestrel refused by http://192.0.2.7/video")
	}
	_, err = f.Grab(context.Background())
	want := "ffmpeg: exit status 1: Unable to parse option value \"xxxxx\" as binary\nheader xxxxx refused by http://192.0.2.7/video"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v\nwant    %s", err, want)
	}
}

// K22.2: masking more must not change what a watch is. The values are
// v0.1.12's, so a watch from then keeps its login wait key (and, in
// internal/runner's test, its saved state) after the upgrade.
func TestGateKeysAreV0112s(t *testing.T) {
	old := gateSecret
	gateSecret = []byte("a fixed key for this test only!!")
	defer func() { gateSecret = old }()
	for _, c := range []struct{ src, login, path, label string }{
		{"http://cam/snap.jpg", "http://@cam#1a54c38e3c08ca07", " /snap.jpg", "http://@cam"},
		{"http://admin:pw@cam/snap.jpg", "http://admin@cam#9efc8f17a6b4217d", " /snap.jpg", "http://admin@cam"},
		{"rtsp://admin:pw@192.0.2.7:554/stream1", "rtsp://admin@192.0.2.7:554#9efc8f17a6b4217d", " /stream1", "rtsp://admin@192.0.2.7:554"},
		{"http://cam/cgi?cmd=Snap&user=admin&password=x&ch=1", "http://@cam#95af0d3829cd201e", " /cgi", "http://@cam"},
		{"http://cam/snap.jpg?token=abc", "http://@cam#f468fbcf9157fd7d", " /snap.jpg", "http://@cam"},
		{"rtsp://192.0.2.7:554/user=admin&password=word&channel=1&stream=0.sdp?real_stream", "rtsp://@192.0.2.7:554#7c441eeaf2ffe4e5", " /user=admin&password=word&channel=1&stream=0.sdp", "rtsp://@192.0.2.7:554"},
		{"rtsp://192.0.2.7:554/user=admin_password=word_channel=1_stream=0.sdp?real_stream", "rtsp://@192.0.2.7:554#7c441eeaf2ffe4e5", " /user=admin_password=word_channel=1_stream=0.sdp", "rtsp://@192.0.2.7:554"},
		{"http://192.0.2.7:81/snapshot.cgi?loginuse=admin&loginpas=word", "http://@192.0.2.7:81#8ff43c0ab2c7ae94", " /snapshot.cgi", "http://@192.0.2.7:81"},
		{"http://192.0.2.7/image/cam1?user=bi&pw=word", "http://@192.0.2.7#a74c29f232458702", " /image/cam1", "http://@192.0.2.7"},
		{"ffmpeg:-rtsp_transport udp -i rtsp://admin:pw@192.0.2.7:554/stream1", "rtsp://admin@192.0.2.7:554#9efc8f17a6b4217d", " /stream1", "rtsp://admin@192.0.2.7:554"},
		{"ffmpeg:-headers X-Api-Key:word -i http://192.0.2.7/video", "http://@192.0.2.7#1a54c38e3c08ca07", " /video", "http://@192.0.2.7"},
	} {
		var u *url.URL
		if strings.HasPrefix(c.src, "http") {
			u = mustURL(t, c.src)
		} else {
			f, err := NewFFmpeg(c.src)
			if err != nil {
				t.Fatal(err)
			}
			u = f.camera
		}
		login, path, label, ok := gateKeys(u, nil)
		if !ok || login != c.login || path != c.login+c.path || label != c.label {
			t.Errorf("%s: keys %q %q %q, want %q %q %q", c.src, login, path, label, c.login, c.login+c.path, c.label)
		}
	}
}

// The advice on a refused login goes by LoginInURL: a camera with its
// login in the path has one. StripLogin, which the saved state goes by,
// doesn't know the new forms.
func TestLoginInURLKnowsTheMaskedForms(t *testing.T) {
	for _, raw := range []string{
		"rtsp://cam/user=admin&password=xxxxx&channel=1",
		"rtsp://cam/user=admin_password=xxxxx_channel=1",
		"http://cam/snapshot.cgi?loginuse=admin&loginpas=xxxxx",
	} {
		u := mustURL(t, raw)
		if !LoginInURL(u) {
			t.Errorf("LoginInURL(%q) = false", raw)
		}
		if StripLogin(u) || u.String() != raw {
			t.Errorf("StripLogin(%q) left %q; its result is part of every saved state's fingerprint", raw, u)
		}
	}
	if LoginInURL(mustURL(t, "rtsp://cam/stream=0.sdp?real_stream")) {
		t.Error("a URL without a login has one")
	}
}
