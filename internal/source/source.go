// Package source provides frame sources. Tier A: plain HTTP snapshot URLs
// and MJPEG streams, read in pure Go.
package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/png" // register the decoder; image/jpeg is imported in jpeg.go
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Source produces one frame per call. Implementations must respect ctx.
type Source interface {
	Grab(ctx context.Context) (image.Image, error)
}

const (
	// maxImageBytes caps the encoded image body read from any source
	// before decoding — a hard limit against a misbehaving/spoofed camera
	// streaming an unbounded response.
	maxImageBytes = 32 << 20 // 32 MiB

	// maxImagePixels caps width*height before the real pixel buffer is
	// allocated. image.Decode allocates its full pixel buffer up front
	// from the header-declared dimensions, so a tiny, well-formed file
	// that just declares an enormous width/height (a "decompression/decode
	// bomb") forces a multi-gigabyte allocation before any real pixel data
	// is read — fatal OOM on Pi-class targets, and recover() cannot catch
	// a runtime OOM. Checking image.DecodeConfig's cheap header-only parse
	// against this cap before calling image.Decode closes that hole.
	maxImagePixels = 16 << 20 // 16 megapixels
)

// decodeImage decodes r as an image, guarding against both a too-large body
// and a dimension bomb. Every Source that decodes attacker-reachable bytes
// (an HTTP snapshot response, ffmpeg's stdout) must go through this instead
// of calling image.Decode directly.
func decodeImage(r io.Reader) (image.Image, error) {
	limited := io.LimitReader(r, maxImageBytes+1)
	buf, readErr := readPicture(limited)
	img, err := decodeBytes(buf)
	if err != nil && readErr != nil {
		return nil, fmt.Errorf("read image body: %w", readErr)
	}
	// A whole picture is a frame even when the answer went wrong after it:
	// some cameras say it is longer than it is, or never end it.
	return img, err
}

func decodeBytes(buf []byte) (image.Image, error) {
	if len(buf) > maxImageBytes {
		return nil, fmt.Errorf("image body exceeds %d byte cap", maxImageBytes)
	}
	// Some cameras send a blank line before the picture. No image format
	// starts with one.
	buf = bytes.TrimLeft(buf, "\r\n")

	cfg, _, err := image.DecodeConfig(bytes.NewReader(buf))
	if err != nil {
		if len(buf) == 0 {
			return nil, errors.New("decode image header: no data")
		}
		if big := pngTooLarge(buf, err); big != nil {
			return nil, big
		}
		if errors.Is(err, image.ErrFormat) {
			// What came instead, for the page's words (internal/web). Read
			// off the bytes: cameras send their login page as image/jpeg.
			kind, _, _ := strings.Cut(http.DetectContentType(buf), ";")
			return nil, fmt.Errorf("decode image header: %w (%s)", err, kind)
		}
		return nil, fmt.Errorf("decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("image has non-positive dimensions %dx%d", cfg.Width, cfg.Height)
	}
	// int64 multiplication: cfg.Width/Height come straight from an
	// attacker-controlled header, and a 32-bit int (Pi-class ARM builds)
	// would silently overflow computing width*height directly.
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, fmt.Errorf("image dimensions %dx%d exceed %d pixel cap", cfg.Width, cfg.Height, maxImagePixels)
	}

	img, err := decodeFrame(buf)
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}

// HTTPOptions are the per-watch settings of an http(s) source
// (config.Watch.TLSInsecure and Headers).
type HTTPOptions struct {
	// TLSInsecure accepts any certificate, for a camera with a
	// self-signed one, and the encryption of a camera too old for
	// today's. Only the sources built with it use the transport
	// that skips verification; every other source keeps the default.
	TLSInsecure bool
	// Headers go with every request, e.g. an API key a camera wants.
	Headers http.Header
}

// httpTimeout bounds one grab from request to decoded frame. It is a
// deadline on the request's context rather than http.Client.Timeout, so
// the same budget covers a snapshot and the first frame of an MJPEG
// stream, which never ends on its own.
const httpTimeout = 10 * time.Second

// HTTPSnapshot reads one frame from an http(s) URL: a still image (JPEG or
// PNG), or the first frame of an MJPEG stream (multipart/x-mixed-replace:
// ESP32-CAM's :81/stream, OctoPrint's ?action=stream, IP Webcam's /video).
// Credentials in the URL (http://user:pass@host/...) go out as Basic auth
// until the camera answers 401 asking for Digest. From then on every grab
// answers the remembered challenge up front, so the password never goes
// out as Basic again and a poll is one request, not two. A camera that
// turns the login down isn't asked again until a wait is over
// (logingate.go).
type HTTPSnapshot struct {
	URL     string
	Client  *http.Client
	Headers http.Header
	// tlsInsecure is HTTPOptions.TLSInsecure, which Client has in its
	// transport: an error doesn't tell people to set what is set.
	tlsInsecure bool
	// Timeout overrides httpTimeout (tests).
	Timeout time.Duration
	// key, when set, is what grabs of the same source share (cameras).
	key string
}

// digestState is what a camera's last Digest challenge taught us. It is
// shared by every source for the same scheme, host, user and password
// (digestFor), because the web UI builds a new source for each snapshot
// refresh and Test: a per-source memory would still send Basic on every
// one of them. The password is part of the key so a watch with a wrong
// one can't reset the nonce count a working watch on the same account is
// using (a camera that checks for replayed counts would refuse it).
type digestState struct {
	mu sync.Mutex
	ch *digestChallenge
	nc uint32 // requests made with ch's nonce
}

var digestStates sync.Map // "scheme://user@host#hash(password)" -> *digestState

// digestFor is the shared Digest memory for u's camera and user, or nil
// when u carries no credentials.
func digestFor(u *url.URL) *digestState {
	if u.User == nil {
		return nil
	}
	pass, _ := u.User.Password()
	sum := sha256.Sum256([]byte(pass))
	key := strings.ToLower(u.Scheme) + "://" + u.User.Username() + "@" + strings.ToLower(u.Host) + "#" + hex.EncodeToString(sum[:8])
	st, _ := digestStates.LoadOrStore(key, &digestState{})
	return st.(*digestState)
}

func NewHTTPSnapshot(url string) *HTTPSnapshot {
	return NewHTTPSource(url, HTTPOptions{})
}

// NewHTTPSource is NewHTTPSnapshot with the watch's options.
func NewHTTPSource(url string, opt HTTPOptions) *HTTPSnapshot {
	c := &http.Client{CheckRedirect: keepLogin, Transport: cameraTransport()}
	if opt.TLSInsecure {
		c.Transport = insecureTransport()
	}
	return &HTTPSnapshot{URL: url, Client: c, Headers: opt.Headers, tlsInsecure: opt.TLSInsecure}
}

var (
	insecureOnce sync.Once
	insecureRT   *http.Transport
)

// insecureTransport is shared by every tls_insecure source, so a snapshot
// polled every few seconds reuses its connections instead of leaving a new
// pool behind each time. It is never the default transport: a watch
// without tls_insecure can't end up on it.
//
// It also takes TLS 1.0 and 1.1 and the ciphers Go leaves out by default,
// which is all that some old cameras have. A newer camera still gets the
// best both sides know. That gives nothing away here: whoever could force a
// connection down to those could as well show a certificate of their own,
// and without this the camera is left with http://, which has no encryption.
func insecureTransport() *http.Transport {
	insecureOnce.Do(func() {
		t := newCameraTransport()
		var ciphers []uint16
		for _, c := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
			ciphers = append(ciphers, c.ID)
		}
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, CipherSuites: ciphers} // #nosec G402 -- opted in per watch: tls_insecure
		insecureRT = t
	})
	return insecureRT
}

// ErrCertNotTrusted marks a grab that failed because the camera's HTTPS
// certificate didn't verify.
var ErrCertNotTrusted = errors.New("certificate not trusted: set tls_insecure: true for this camera")

// ErrOldHTTPS marks a grab that failed because the camera and watchglass
// have no TLS version or cipher in common, which tls_insecure may change.
var ErrOldHTTPS = errors.New("no encryption in common with the camera: set tls_insecure: true to allow the kind old cameras have")

// noCommonTLSRe is how Go words a handshake that ended that way, from its
// own side or from the camera's.
var noCommonTLSRe = regexp.MustCompile(`tls: (?:protocol version not supported|server selected unsupported protocol version|server chose an unconfigured cipher suite|handshake failure|insufficient security level)`)

func (h *HTTPSnapshot) Grab(ctx context.Context) (image.Image, error) {
	if h.key == "" {
		return h.fetch(ctx)
	}
	return cameras.grab(ctx, h.key, "snapshot "+RedactURL(h.URL), h.fetch)
}

func (h *HTTPSnapshot) fetch(ctx context.Context) (image.Image, error) {
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = httpTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	// Returning cancels the request, which also closes an MJPEG stream's
	// connection after its first frame.
	defer cancel()
	label := RedactURL(h.URL)
	// A camera that turned this login down recently isn't asked again
	// until its wait is over (logingate.go).
	refusedText := func(status int) string { return fmt.Sprintf("snapshot %s: status %d", label, status) }
	var tk *ticket
	if u, err := url.Parse(h.URL); err == nil {
		if tk, err = logins.admit(ctx, u, h.Headers, refusedText); err != nil {
			return nil, err
		}
	}
	auth := ""
	if u, err := url.Parse(h.URL); err == nil {
		auth = cachedDigest(u)
	}
	resp, err := h.get(ctx, h.URL, auth)
	if err != nil {
		tk.done()
		return nil, h.fail(label, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if retry, ok := h.digestRetry(ctx, resp); ok {
			resp.Body.Close()
			if resp, err = retry(); err != nil {
				tk.done()
				return nil, h.fail(label, err)
			}
		}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, tk.refused(resp.StatusCode, refusedText(resp.StatusCode))
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		// The camera took the login, whatever the body turns out to be.
		tk.accepted()
	default:
		tk.done()
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("snapshot %s: status %d", label, resp.StatusCode)
	}
	var img image.Image
	if ct := resp.Header.Get("Content-Type"); isStream(ct) {
		img, err = firstPart(resp.Body, ct)
	} else {
		img, err = decodeImage(resp.Body)
	}
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: decode: %w", label, err)
	}
	return img, nil
}

func (h *HTTPSnapshot) get(ctx context.Context, target, authorization string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range h.Headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return h.Client.Do(req)
}

// keepLogin is the client's CheckRedirect. Go drops the login in the URL
// when the Location header names the host, as one that forces https does,
// and the camera then turns down a request without one. It is put back
// where the redirect stays on the same camera (sameCamera), and only
// there. A Digest answer is for one path, so each hop gets its own.
func keepLogin(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		// Go's own limit and words, which setting CheckRedirect turns off.
		return errors.New("stopped after 10 redirects")
	}
	first := via[0].URL
	if first.User == nil {
		return nil
	}
	if strings.HasPrefix(req.Header.Get("Authorization"), "Digest ") {
		req.Header.Del("Authorization")
	}
	if !sameCamera(first, req.URL) {
		return nil
	}
	if req.URL.User == nil {
		req.URL.User = first.User
	}
	if auth := cachedDigest(req.URL); auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return nil
}

// sameCamera is whether a login typed for from may go to to: the same
// scheme, host and port, or the same host's https port from its http one.
func sameCamera(from, to *url.URL) bool {
	if !strings.EqualFold(from.Hostname(), to.Hostname()) {
		return false
	}
	if from.Scheme == "http" && to.Scheme == "https" {
		return true
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return from.Scheme == to.Scheme && port(from) == port(to)
}

// cachedDigest answers the challenge u's camera sent last time, with the
// next nonce count, or is "" before the camera has asked for Digest (the
// request then carries the URL's credentials as Basic, as Go sends them).
func cachedDigest(u *url.URL) string {
	st := digestFor(u)
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.ch == nil {
		return ""
	}
	st.nc++
	pass, _ := u.User.Password()
	return st.ch.authorization(u.User.Username(), pass, http.MethodGet, u.RequestURI(), "", st.nc)
}

// answeredNonce is the nonce req's Digest answer was for, or "" when it
// had none.
func answeredNonce(req *http.Request) string {
	params, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Digest ")
	if !ok {
		return ""
	}
	return parseAuthParams(params)["nonce"]
}

// digestRetry is the second request for a 401 that asks for Digest auth,
// when the URL carries credentials to answer it with: a first contact, or
// a remembered nonce the camera has since retired. The challenge is kept
// for the next grabs. One retry only: a second 401 is the camera turning
// the login down. sentNonce is the nonce the refused request answered
// ("" for a Basic first contact). When the camera refuses an answer to
// the nonce it is still offering and doesn't call it stale, the password
// is wrong: no retry, so a wrong password costs the account one failed
// login per poll, not two (some cameras lock it after a few). After a
// redirect the retry goes to the address that asked, which the answer is
// for.
func (h *HTTPSnapshot) digestRetry(ctx context.Context, resp *http.Response) (func() (*http.Response, error), bool) {
	u, sentNonce := resp.Request.URL, answeredNonce(resp.Request)
	if typed, err := url.Parse(h.URL); err != nil || !sameCamera(typed, u) {
		return nil, false
	}
	st := digestFor(u)
	if st == nil {
		return nil, false
	}
	ch, ok := pickDigest(resp.Header.Values("WWW-Authenticate"))
	st.mu.Lock()
	defer st.mu.Unlock()
	if !ok {
		// The camera doesn't offer Digest (any more): back to Basic.
		st.ch, st.nc = nil, 0
		return nil, false
	}
	if sentNonce != "" && ch.nonce == sentNonce && !ch.stale {
		return nil, false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	st.ch, st.nc = &ch, 1
	pass, _ := u.User.Password()
	auth := ch.authorization(u.User.Username(), pass, http.MethodGet, u.RequestURI(), "", st.nc)
	return func() (*http.Response, error) { return h.get(ctx, u.String(), auth) }, true
}

// fail is the error of a request that got no usable answer: the camera is
// off, timed out, or its https isn't one watchglass takes. The http client's
// error quotes the request URL with only a user:password@ masked, so a
// login in the query string (?user=&password=) would be printed in clear.
// The text is masked here and the original kept underneath, so errors.Is
// still sees a context deadline, ErrCertNotTrusted or ErrOldHTTPS. A login Go can't
// read gets words about that instead (unreadableLogin): the error's own
// would name part of the password.
func (h *HTTPSnapshot) fail(label string, err error) error {
	if unreadableLogin(h.URL) != "" || unparsedLogin(h.URL, err) {
		return &redactedError{msg: "snapshot " + label + encodeLogin, err: err}
	}
	text := RedactText(err.Error(), h.URL)
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var he x509.HostnameError
	var ci x509.CertificateInvalidError
	if errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &he) || errors.As(err, &ci) {
		return &redactedError{msg: fmt.Sprintf("snapshot %s: %v (%s)", label, ErrCertNotTrusted, text), err: ErrCertNotTrusted}
	}
	if !h.tlsInsecure && noCommonTLSRe.MatchString(text) {
		return &redactedError{msg: fmt.Sprintf("snapshot %s: %v (%s)", label, ErrOldHTTPS, text), err: ErrOldHTTPS}
	}
	return &redactedError{msg: fmt.Sprintf("snapshot %s: %s", label, text), err: err}
}

// loginParams are the query parameters some cameras take the login in
// instead of user:password@ (Reolink's ?user=&password=, Foscam's
// usr/pwd), plus the token-style ones. StripLogin takes them all out, so
// the runner's Fingerprint sees the same camera whatever the login.
//
// Don't add to this list. A name added here changes the Fingerprint of
// every watch whose URL has it, and that watch then forgets on the upgrade
// that it already alerted. Passwords are masked by their own, longer list
// (secretNameRe in redact.go), which can grow.
var loginParams = map[string]bool{
	"user": true, "username": true, "usr": true, "login": true,
	"password": true, "pass": true, "passwd": true, "pwd": true,
	"token": true, "apikey": true, "api_key": true,
}

// LoginInURL reports whether u carries a login: a user in its userinfo
// (http://user:password@camera/), a login query parameter
// (http://camera/cgi?user=admin&password=...), or a password anywhere
// else RedactURL masks one (rtsp://camera/user=admin&password=...). The
// web UI's advice on a refused login goes by it; nothing that is saved
// does.
func LoginInURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	if u.User != nil || hasSecretParam(u.String()) {
		return true
	}
	for k := range u.Query() {
		if loginParams[strings.ToLower(k)] {
			return true
		}
	}
	return false
}

// StripLogin removes the login from u: its userinfo and every query
// parameter in loginParams. It reports whether anything was removed. The
// rest of the query keeps its order and spelling.
func StripLogin(u *url.URL) bool {
	if u == nil {
		return false
	}
	changed := u.User != nil
	u.User = nil
	if u.RawQuery == "" {
		return changed
	}
	parts := strings.Split(u.RawQuery, "&")
	kept := parts[:0]
	for _, p := range parts {
		k, _, _ := strings.Cut(p, "=")
		name, err := url.QueryUnescape(k)
		if err != nil {
			name = k
		}
		if loginParams[strings.ToLower(name)] {
			changed = true
			continue
		}
		kept = append(kept, p)
	}
	u.RawQuery = strings.Join(kept, "&")
	return changed
}
