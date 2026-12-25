package web

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/darrenhuai/watchglass/internal/demo"
	"github.com/darrenhuai/watchglass/internal/notify"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// Error text for people. The Go error chains watchglass produces are exact
// but long ("no reading for 2 consecutive polls: grab: snapshot http://…:
// Get "http://…": dial tcp …: connectex: No connection could be made…"),
// and they used to be printed whole in a table cell, three times on the
// detail page and as the body of the error page. The UI now leads with a
// short sentence and keeps the full chain one click away; nothing here
// changes what is logged or what notifications carry.

var (
	errURLRe = regexp.MustCompile(`(?i)\b(?:https?|rtsps?)://[^\s"'<>]+`)
	// The http source's "snapshot <url>: status 404". Not ffmpeg's "exit
	// status 254": on Linux, macOS and in Docker ffmpeg exits with its
	// error code mod 256, nearly always three digits.
	errStatusRe = regexp.MustCompile(`(?:^|: )status (\d{3})\b`)
	// ffmpeg prefixes its log lines with the emitting context's address,
	// e.g. "[tcp @ 000001a887cf3200] ", which is noise to a reader.
	ffmpegCtxRe  = regexp.MustCompile(`\[[^\]@\s]+ @ (?:0x)?[0-9A-Fa-f]+\]\s*`)
	watchPrefix  = regexp.MustCompile(`^watch (?:\d+|"(?:[^"\\]|\\.)*"):? `)
	notifyWrapRe = regexp.MustCompile(`^creating sender for URLs \[[^\]]*\]: `)
	notifyLineRe = regexp.MustCompile(`^line (\d+) \(([^)]*)\): (.*)$`)
)

const summaryMaxRunes = 90

// summarizeErr turns a source/OCR health message or a grab error into one
// short sentence for the dashboard cell, the detail header, the snapshot
// placeholder and the Test result. The host is taken from the first URL
// in the message with any user:password stripped, so a summary never
// shows credentials even where the raw chain would.
func summarizeErr(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	// A panic the runner contained in a poll: a bug in watchglass,
	// whatever the rest of the message says. The sentence names where it
	// crashed (the source, the reader, after the reading).
	for _, st := range runner.Steps {
		if strings.Contains(msg, st.Sentence()) {
			return upperFirst(st.Sentence())
		}
	}
	low := strings.ToLower(msg)
	host := errHost(msg)
	by := func(withHost, without string) string {
		if host != "" {
			return strings.ReplaceAll(withHost, "HOST", host)
		}
		return without
	}

	// The runner wraps a failed OCR pass in "ocr: " and a failed grab in
	// "grab: "; an OCR failure is not a camera problem.
	if strings.Contains(low, "ocr: ") && !strings.Contains(low, "grab: ") {
		switch {
		case strings.Contains(msg, ocr.ErrNoTesseract.Error()):
			return "OCR failed: tesseract isn't installed"
		case strings.Contains(msg, ocr.ErrNoRapidOCR.Error()):
			return "OCR failed: rapidocr isn't available"
		}
		return "OCR failed: " + lowerFirst(clip(innermost(msg[strings.Index(low, "ocr: ")+len("ocr: "):])))
	}

	// Before the transport cases: the wrapped x509 text can say anything.
	if strings.Contains(msg, source.ErrCertNotTrusted.Error()) {
		return by("HOST's certificate isn't trusted", "The camera's certificate isn't trusted")
	}
	if strings.Contains(msg, source.ErrOldHTTPS.Error()) {
		return by("Couldn't agree on https encryption with HOST", "Couldn't agree on https encryption with the camera")
	}
	switch {
	case strings.Contains(low, "refused"), strings.Contains(low, "no connection could be made"):
		return by("Connection refused by HOST", "Connection refused")
	case strings.Contains(low, "error number -138 occurred"):
		// ffmpeg on Windows can't connect: a refused port and a host
		// that doesn't answer both end this way, after 5 s.
		return by("Couldn't connect to HOST: refused, or no answer", "Couldn't connect: refused, or no answer")
	case strings.Contains(low, "no such host"), strings.Contains(low, "name or service not known"),
		strings.Contains(low, "name resolution"):
		return by("Host HOST not found", "Host not found")
	case undecodable(msg):
		if m := frameLimitRe.FindStringSubmatch(msg); m != nil {
			return by("HOST sent video ffmpeg couldn't decode within "+m[1], "The camera sent video ffmpeg couldn't decode within "+m[1])
		}
		return by("HOST sent video ffmpeg couldn't decode in time", "The camera sent video ffmpeg couldn't decode in time")
	case strings.Contains(low, "i/o timeout"), strings.Contains(low, "deadline exceeded"),
		strings.Contains(low, "client.timeout"), strings.Contains(low, "timed out"), strings.Contains(low, "timeout"):
		return by("Timed out reaching HOST", "Timed out")
	case strings.Contains(low, "no route to host"), strings.Contains(low, "network is unreachable"),
		strings.Contains(low, "unreachable network"), strings.Contains(low, "host is unreachable"):
		return by("No route to HOST", "Network unreachable")
	case strings.Contains(low, "connection reset"), strings.Contains(low, "forcibly closed"):
		return by("Connection reset by HOST", "Connection reset")
	}
	if loginRefused(msg) {
		if next, ok := loginRetry(msg); ok {
			return by("HOST turned down the login. "+next, "The camera turned down the login. "+next)
		}
		return by("HOST turned down the login", "The camera turned down the login")
	}
	if m := errStatusRe.FindStringSubmatch(msg); m != nil {
		return by("HOST answered HTTP "+m[1], "Camera answered HTTP "+m[1])
	}
	switch {
	case noFFmpeg(low):
		return "ffmpeg isn't installed"
	// Both come wrapped in "decode: ", so they go before the case for it.
	case strings.Contains(low, " byte cap"), strings.Contains(low, " pixel cap"):
		return by("HOST sent an image that is too large", "Image too large")
	case strings.Contains(low, "decode image header: no data"):
		return by("HOST sent an empty answer", "ffmpeg ended without a picture")
	case strings.Contains(low, webPage):
		return by("HOST sent a web page, not a picture", "Got a web page, not a picture")
	case otherImageRe.MatchString(low):
		kind := otherImages[otherImageRe.FindStringSubmatch(low)[1]]
		return by("HOST sent a "+kind+" image; watchglass reads JPEG and PNG", "Got a "+kind+" image; watchglass reads JPEG and PNG")
	case strings.Contains(low, "decode") || strings.Contains(low, "image header") || strings.Contains(low, "unknown format"):
		return by("HOST didn't send a readable image", "Not a readable image")
	case strings.HasPrefix(low, "ffmpeg: ") || strings.Contains(low, " ffmpeg: "):
		return "ffmpeg couldn't read the stream: " + lowerFirst(clip(firstLine(innermost(msg))))
	}
	return upperFirst(clip(firstLine(innermost(msg))))
}

var (
	// otherImageRe is an image of a kind watchglass doesn't read, as
	// internal/source names it.
	otherImageRe = regexp.MustCompile(`unknown format \((image/(?:webp|gif|bmp))\)`)
	// decoderRe is ffmpeg's decoder complaining about the video it got: no
	// keyframe yet, or the stream settings (SPS, PPS) missing or wrong.
	decoderRe = regexp.MustCompile(`(?i)no frame!|non-existing [sp]ps|pps_?id \d+ out of range|pps id out of range|could not find ref|error constructing the frame`)
	// frameLimitRe is the time a frame had, in the ffmpeg source's
	// "no frame from URL in 20s: context deadline exceeded".
	frameLimitRe = regexp.MustCompile(` in (\d[\dhms.]*): context deadline exceeded`)
)

// otherImages are the names of the kinds otherImageRe matches.
var otherImages = map[string]string{"image/webp": "WebP", "image/gif": "GIF", "image/bmp": "BMP"}

// webPage is how internal/source ends the error for a web page where a
// picture should be.
const webPage = "unknown format (text/html)"

// undecodable is a grab that ran out of time while ffmpeg was getting
// video it couldn't decode: the camera answered, so "Timed out reaching"
// would send people to check the network. internal/source keeps what
// ffmpeg printed in brackets after the deadline.
func undecodable(msg string) bool {
	i := strings.Index(msg, "context deadline exceeded (")
	return i >= 0 && decoderRe.MatchString(msg[i:])
}

// errHint is a second sentence for an error whose summary alone would send
// people the wrong way, or "" when there is nothing to add: an HTTPS camera
// whose certificate didn't verify or whose encryption is too old (the fix
// is the watch's Certificate checkbox), a camera that turned the login down
// (say where the user and password go), the address of a web page rather than a picture (say how
// to find the picture's), and a camera at 127.0.0.1 (or ::1, or localhost)
// that refused the connection. Inside Docker, and in WSL's default NAT
// mode, 127.0.0.1 is the container or VM watchglass runs in, not the
// computer the camera (or the demo's fakecam.py) is on, and "Connection
// refused" says nothing about that. WATCHGLASS_IN_CONTAINER (set by the
// image) makes it certain. And a USB camera ffmpeg wasn't allowed to open
// (v4l2DeniedHint) or couldn't find (v4l2MissingHint), and a Windows
// camera (dshow:) by a name ffmpeg couldn't find. And ffmpeg itself, when
// it isn't installed.
func errHint(msg string) string {
	if strings.Contains(msg, source.ErrCertNotTrusted.Error()) {
		return "If the camera has a self-signed certificate, tick Certificate: Don't check it (under Polling) and save."
	}
	if strings.Contains(msg, source.ErrOldHTTPS.Error()) {
		return "An old camera may only have encryption that no longer counts as safe. Tick Certificate: Don't check it (under Polling) and save to allow it, or use the camera's http:// address."
	}
	if loginRefused(msg) {
		// The URL in a grab error keeps the user and masks the password
		// ("user:xxxxx@", "password=xxxxx"), so a login there means
		// credentials were sent.
		scheme := "http"
		if raw := errURLRe.FindString(msg); raw != "" {
			if u, err := url.Parse(strings.TrimRight(raw, `.,;:)"`)); err == nil {
				scheme = strings.ToLower(u.Scheme)
				if source.LoginInURL(u) {
					if _, waiting := loginRetry(msg); waiting {
						return "watchglass waits between tries so that repeated wrong tries don't lock the account. Check the user and password in the source URL. Pressing Test this region asks the camera even during the wait, at most once every " + waitText(source.ForcedTryGap) + ", and a refused try starts the wait again."
					}
					return "Check the user and password in the source URL. Some cameras lock the account for a while after a few wrong tries."
				}
			}
		}
		return "Put the camera's user and password in the source URL: " + scheme + "://user:password@camera/…"
	}
	low := strings.ToLower(msg)
	if noFFmpeg(low) {
		return "Install it (" + source.FFmpegInstall() + "). If this is still here a minute later, restart watchglass."
	}
	if strings.Contains(low, webPage) {
		return "Open that page in a browser, right-click the live picture and copy its image address. The camera URL list in the docs has the addresses common brands use."
	}
	if strings.Contains(low, "video4linux2") && strings.Contains(low, "permission denied") {
		return v4l2DeniedHint(msg)
	}
	if strings.Contains(low, "video4linux2") && strings.Contains(low, "no such file or directory") {
		return v4l2MissingHint(msg)
	}
	if m := dshowMissingRe.FindStringSubmatch(msg); m != nil {
		return "There is no camera called " + m[1] + " on this computer. ffmpeg -list_devices true -f dshow -i dummy lists the names it has."
	}
	if !strings.Contains(low, "refused") && !strings.Contains(low, "no connection could be made") {
		return ""
	}
	if !loopbackHost(errHost(msg)) {
		return ""
	}
	if inContainer() {
		return "watchglass runs in a container here, and 127.0.0.1 is the container itself. Use the camera host's LAN IP, or host.docker.internal for a camera on the Docker host."
	}
	return "If watchglass runs in Docker or WSL, 127.0.0.1 is that container, not your computer. Use the host's LAN IP or host.docker.internal."
}

// noFFmpeg reports a grab error, in lower case, that says ffmpeg isn't
// installed. An ffmpeg that exited ran: its "No such file or directory" is
// about what it was asked to open, such as a /dev/video0 that isn't there.
func noFFmpeg(low string) bool {
	return strings.Contains(low, "ffmpeg") && !strings.Contains(low, "exit status") && (strings.Contains(low, "executable file not found") ||
		strings.Contains(low, "no such file or directory") && !strings.Contains(low, "://"))
}

// v4l2DeniedHint is errHint's advice for a USB camera (a v4l2: source)
// that ffmpeg wasn't allowed to open: the device belongs to the video
// group. The Home Assistant add-on (SUPERVISOR_TOKEN) maps no video devices,
// so neither hint would help there, and it says nothing. In a container the
// same words come back after --group-add video when the host's video group
// has another number than the image's (44; Fedora and RHEL use 39), so the
// hint says the next step too, as docs/install.md does.
func v4l2DeniedHint(msg string) string {
	if os.Getenv("SUPERVISOR_TOKEN") != "" {
		return ""
	}
	if inContainer() {
		return "Give the container the video group: --group-add video for docker run, or group_add: [video] in Compose. If you already did, the host's video group has another number: put the number that stat -c %g " + v4l2Device(msg) + " prints in place of video."
	}
	return "Add the user watchglass runs as to the video group (sudo usermod -aG video <user>). It takes effect when that user logs in again or the service restarts."
}

// v4l2DeviceRe finds the device ffmpeg's v4l2 input couldn't open.
var v4l2DeviceRe = regexp.MustCompile(`Cannot open video device (/[^\s:]+)`)

// v4l2Device is the device msg names, or /dev/video0 when it names none.
func v4l2Device(msg string) string {
	if m := v4l2DeviceRe.FindStringSubmatch(msg); m != nil {
		return m[1]
	}
	return "/dev/video0"
}

// dshowMissingRe finds the name of a Windows camera (a dshow: source) that
// ffmpeg didn't find. Its own summary is only "I/O error".
var dshowMissingRe = regexp.MustCompile(`Could not find video device with name \[([^\]\n]+)\]`)

// v4l2MissingHint is errHint's advice for a USB camera (a v4l2: source)
// whose device isn't there. In a container that is nearly always a
// container started without the device; outside one, a wrong path or a
// camera that isn't plugged in. The add-on maps no video devices, so it
// says nothing there.
func v4l2MissingHint(msg string) string {
	if os.Getenv("SUPERVISOR_TOKEN") != "" {
		return ""
	}
	dev := v4l2Device(msg)
	if inContainer() {
		return "Pass the camera into the container: --device " + dev + " for docker run, or devices: [\"" + dev + ":" + dev + "\"] in Compose."
	}
	return "There is no " + dev + " on this computer. Check the path and that the camera is plugged in: ls /dev/video* lists the ones it has."
}

// inContainer reports WATCHGLASS_IN_CONTAINER, which the image sets.
func inContainer() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("WATCHGLASS_IN_CONTAINER")))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// testGrabText is the summary line /test answers with when its grab
// failed (grabError's first line). A login the camera turned down gets
// words about the press that was just made rather than errHint's, which
// is written for the snapshot and the watch's page and says what pressing
// Test does: this Test asked the camera just now, or, inside
// source.ForcedTryGap of the last Test, didn't ask it at all.
func testGrabText(err error) string {
	msg := err.Error()
	var lre *source.LoginRefusedError
	if errors.As(err, &lre) {
		sum := strings.TrimSuffix(summarizeErr(msg), ".") + "."
		switch {
		case lre.Throttled:
			// Only the Test's own clock: the poll loop's "Trying again
			// in" is a different wait that often shows the same number.
			ago := "a moment ago"
			if lre.TriedAgo >= time.Second {
				ago = waitText(lre.TriedAgo-lre.TriedAgo%time.Second) + " ago"
			}
			who := "The camera"
			if host := errHost(msg); host != "" {
				who = host
			}
			return who + " turned down the login. This Test didn't ask the camera: a Test asked it " + ago +
				", and Test waits " + waitText(source.ForcedTryGap) +
				" between tries so it can't lock the account. Press it again in " + waitText(lre.RetryIn) + "."
		case loginInMsgURL(msg):
			return sum + " This Test asked the camera just now. Check the user and password in the source URL; between its own tries the watch waits, so that wrong tries don't lock the account."
		}
	}
	return withHint(summarizeErr(msg), msg)
}

// waitText words a short wait the way loginRetry does: "7s", "2m", "1m 40s".
// A part of a second counts as a whole one.
func waitText(d time.Duration) string {
	secs := int((d + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	switch m, s := secs/60, secs%60; {
	case m == 0:
		return fmt.Sprintf("%ds", s)
	case s == 0:
		return fmt.Sprintf("%dm", m)
	default:
		return fmt.Sprintf("%dm %ds", m, s)
	}
}

// loginInMsgURL reports whether the first URL in msg carries a login
// (masked or not): credentials were sent, so the camera refused them.
func loginInMsgURL(msg string) bool {
	raw := errURLRe.FindString(msg)
	if raw == "" {
		return false
	}
	u, err := url.Parse(strings.TrimRight(raw, `.,;:)"`))
	return err == nil && source.LoginInURL(u)
}

// loginRefused reports a camera that answered 401 or 403: an http source's
// "status 401", or ffmpeg's "401 Unauthorized" from an RTSP DESCRIBE.
func loginRefused(msg string) bool {
	low := strings.ToLower(msg)
	if strings.Contains(low, "401 unauthorized") || strings.Contains(low, "403 forbidden") {
		return true
	}
	m := errStatusRe.FindStringSubmatch(msg)
	return m != nil && (m[1] == "401" || m[1] == "403")
}

// loginRetry says when watchglass asks the camera in msg again after it
// turned the login down (source.LoginRetryIn), as a sentence: "Trying
// again in 1m 40s". ok is false when no wait is running for that camera
// and user. It is worked out each time the page asks, so the wait counts
// down even in a message recorded when the watch went down.
func loginRetry(msg string) (string, bool) {
	raw := errURLRe.FindString(msg)
	if raw == "" {
		return "", false
	}
	wait, ok := source.LoginRetryIn(strings.TrimRight(raw, `.,;:)"`))
	if !ok {
		return "", false
	}
	secs := int((wait + time.Second - 1) / time.Second)
	switch m, s := secs/60, secs%60; {
	case secs <= 0:
		return "Trying again now", true
	case m == 0:
		return fmt.Sprintf("Trying again in %ds", s), true
	case s == 0:
		return fmt.Sprintf("Trying again in %dm", m), true
	default:
		return fmt.Sprintf("Trying again in %dm %ds", m, s), true
	}
}

// loopbackHost reports whether hostport (from errHost) names this machine.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// withHint is summary followed by errHint's sentence, when there is one.
func withHint(summary, msg string) string {
	if h := errHint(msg); h != "" {
		if !strings.HasSuffix(summary, "?") && !strings.HasSuffix(summary, "!") {
			summary = strings.TrimSuffix(summary, ".") + "."
		}
		return summary + " " + h
	}
	return summary
}

// errHost returns host[:port] of the first URL in msg, without userinfo.
func errHost(msg string) string {
	raw := errURLRe.FindString(msg)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(strings.TrimRight(raw, `.,;:)"`))
	if err != nil {
		return ""
	}
	return u.Host
}

// innermost is the last ": "-separated segment of an error chain — the
// actual cause — with ffmpeg context addresses stripped. A segment that is
// only a quoted value (`unknown service: "nope"`) keeps its label.
func innermost(msg string) string {
	msg = strings.TrimSpace(ffmpegCtxRe.ReplaceAllString(msg, ""))
	parts := strings.Split(msg, ": ")
	i := len(parts) - 1
	for i > 0 && (len(strings.TrimSpace(parts[i])) < 4 || strings.HasPrefix(strings.TrimSpace(parts[i]), `"`)) {
		i--
	}
	return strings.TrimSpace(strings.Join(parts[i:], ": "))
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= summaryMaxRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:summaryMaxRunes-1])) + "…"
}

func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// lowerFirst lowercases a leading capital that starts an ordinary word
// ("Error" reads "error", "A device" reads "a device"). A capital followed
// by anything else is left alone: an acronym or a name ("HTTP", "RTSP",
// "I/O", "A1"), and "I".
func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 || !unicode.IsUpper(r) {
		return s
	}
	r2, _ := utf8.DecodeRuneInString(s[n:])
	if !unicode.IsLower(r2) && (r2 != ' ' || r == 'I') {
		return s
	}
	return string(unicode.ToLower(r)) + s[n:]
}

// fieldError is one rejected form field: which input it belongs to (the
// form field name, "" for a problem with no single field) and what to say.
type fieldError struct {
	Field string
	Msg   string
}

// configFieldErrors maps config.Validate's wording (internal/config keeps
// it, because the CLI and the YAML loader report the same errors against
// the file) to the form field it concerns and a sentence for the form.
// Matched by substring after the "watch N:" / "watch "name":" prefix.
var configFieldErrors = []struct {
	needle, field, msg string
}{
	{"interval must be >= 1s", "interval", "Interval must be at least 1s, for example 5s or 1m30s."},
	{"max_interval must be >= interval", "max_interval", "Max interval can't be shorter than Interval. Leave it empty to turn it off."},
	{"health_after must be >= 0", "health_after", "Down after can't be negative."},
	{"region must be finite", "region", "The region isn't a valid rectangle. Drag on the snapshot to draw it again."},
	{"region must be normalized", "region", "The region must fit inside the frame. Drag on the snapshot to draw it again."},
	{"unknown trigger type", "ttype", "Choose a trigger type."},
	{"unknown engine", "engine", "Choose an engine."},
	{"trigger threshold must be finite", "tthreshold", "Threshold must be a number."},
	{"pixel_change threshold must be > 0", "tthreshold", "Threshold must be above 0: the percent of the region that has to change."},
	{"ocr_match requires a pattern", "pattern", "ocr_match needs a pattern to look for, for example (?i)print complete."},
	{"numeric needs Compare set to", "op", "Under Compare, choose whether the reading must go above or below Threshold."},
	{"numeric op must be gt or lt", "op", "Under Compare, choose whether the reading must go above or below Threshold."},
	{"preprocess threshold must be 0-255", "pp_threshold", "Binarize must be between 0 and 255."},
	{"preprocess upscale must be 0-4", "pp_upscale", "Upscale must be off, 2x, 3x or 4x."},
	{"preprocess rotate must be 0, 90, 180 or 270", "pp_rotate", "Rotate must be 0, 90, 180 or 270 degrees clockwise."},
	{"notify: empty URL", "notify", "Remove the empty notify line."},
	{"source is required", "source", "Enter the camera's source URL."},
	{"source has no arguments", "source", "An ffmpeg: source needs its input arguments after the colon, for example ffmpeg:-i rtsp://cam/stream."},
	{"expected " + demo.Names(), "source", "A demo source is " + demo.Names() + "."},
	{"has nothing after", "source", "The source needs an address after the scheme, for example http://camera/snapshot.jpg or rtsp://camera/stream."},
	{"name is required", "name", "Enter a name for the watch."},
	{"leading or trailing whitespace", "name", "The name can't start or end with a space."},
	{"must not contain '/', '?', '#', or control characters", "name", "Names can't contain /, ?, # or control characters."},
	{"is reserved: it can't be used in a URL path", "name", "A name can't be just \".\" or \"..\": a link to it would lead somewhere else."},
}

var (
	dupNameRe    = regexp.MustCompile(`^duplicate watch name ("(?:[^"\\]|\\.)*")$`)
	badSourceRe  = regexp.MustCompile(`^unsupported source ("(?:[^"\\]|\\.)*"): expected one of (.+)$`)
	badPatternRe = regexp.MustCompile(`trigger: pattern: (?:error parsing regexp: )?(.+)$`)
	badNotifyURL = regexp.MustCompile(`notify: invalid URL ("(?:[^"\\]|\\.)*")`)
	// A regexp/syntax.Error prints as "code: `fragment`".
	regexpCodeRe  = regexp.MustCompile("^(.+?): `(.*)`$")
	repeatCountRe = regexp.MustCompile(`^\{(\d+)(?:,(\d*))?\}$`)
)

// repeatCountProblem says why the repeat count frag ("{2,1}", "{1001}")
// was refused. Go reports three different problems with the one code
// "invalid repeat count": a minimum above the maximum, a count above 1000,
// and nested repeats whose counts multiply past 1000 (where frag, the
// outer count, can be small on its own).
func repeatCountProblem(frag string) string {
	m := repeatCountRe.FindStringSubmatch(frag)
	if m == nil {
		return `"` + frag + `" isn't a valid repeat count (the most is 1000).`
	}
	lo, _ := strconv.Atoi(m[1])
	hi := -1
	if m[2] != "" {
		hi, _ = strconv.Atoi(m[2])
	}
	switch {
	case hi >= 0 && lo > hi:
		return `"` + frag + `" isn't a valid repeat count: the minimum is larger than the maximum.`
	case lo > 1000 || hi > 1000:
		return `"` + frag + `" asks for too many repeats (the most is 1000).`
	default:
		return `"` + frag + `" repeats a group that already repeats, and together they come to more than 1000 repeats.`
	}
}

// regexpProblems says each regexp/syntax error code in words; %s is the
// offending fragment where showing it helps. Go's own text ("missing
// closing ): `(`") reads as a pile of punctuation inside a sentence.
var regexpProblems = map[string]string{
	"missing closing )":                       `A "(" is never closed.`,
	"unexpected )":                            `There's a ")" with no "(" before it.`,
	"missing closing ]":                       `A "[" is never closed.`,
	"missing argument to repetition operator": `"%s" has nothing before it to repeat. Put \ in front of it to match it literally.`,
	"invalid nested repetition operator":      `"%s" repeats a repeat.`,
	"invalid escape sequence":                 `"%s" isn't an escape Go understands.`,
	"trailing backslash at end of expression": `It ends in a lone \.`,
	"invalid character class range":           `"%s" isn't a valid character range.`,
	"invalid character class":                 `"%s" isn't a valid character class.`,
	"invalid or unsupported Perl syntax":      `"%s" isn't supported: Go regular expressions have no lookarounds or backreferences.`,
	"invalid named capture":                   `"%s" isn't a valid named group.`,
	"invalid repetition operator":             `"%s" isn't a valid repeat.`,
	"invalid UTF-8":                           `It contains invalid UTF-8.`,
	"expression nests too deeply":             `It nests too deeply.`,
	"expression too large":                    `It's too large.`,
}

// regexpProblem is detail (a regexp/syntax error without its "error
// parsing regexp: " prefix) as one sentence.
func regexpProblem(detail string) string {
	if m := regexpCodeRe.FindStringSubmatch(detail); m != nil {
		if m[1] == "invalid repeat count" {
			return repeatCountProblem(m[2])
		}
		if f, ok := regexpProblems[m[1]]; ok {
			if strings.Contains(f, "%s") {
				return fmt.Sprintf(f, m[2])
			}
			return f
		}
		return upperFirst(m[1]) + ` near "` + m[2] + `".`
	}
	return upperFirst(strings.TrimSuffix(detail, ".")) + "."
}

// friendlyConfigError maps a config.Validate (or mutateConfig) error to the
// form field it concerns and a sentence for a person. An error it doesn't
// recognise keeps its own wording, minus the "watch N:" prefix, capitalised,
// with Field "".
func friendlyConfigError(err error) fieldError {
	msg := strings.TrimSpace(err.Error())
	bare := watchPrefix.ReplaceAllString(msg, "")
	if m := dupNameRe.FindStringSubmatch(bare); m != nil {
		return fieldError{"name", "A watch named " + m[1] + " already exists."}
	}
	if m := badSourceRe.FindStringSubmatch(bare); m != nil {
		list := strings.Fields(m[2])
		return fieldError{"source", "That source isn't supported. It must start with " + joinOr(list) + "."}
	}
	if m := badPatternRe.FindStringSubmatch(bare); m != nil {
		return fieldError{"pattern", "Pattern isn't a valid regular expression. " + regexpProblem(m[1])}
	}
	if m := badNotifyURL.FindStringSubmatch(bare); m != nil {
		return fieldError{"notify", "Notify URL " + m[1] + " needs a scheme, for example ntfy://ntfy.sh/topic."}
	}
	for _, c := range configFieldErrors {
		if strings.Contains(bare, c.needle) {
			return fieldError{c.field, c.msg}
		}
	}
	return fieldError{"", upperFirst(bare)}
}

// quotedInputRe finds the source or the camera header quoted in a source
// error: either can hold a password, and neither helps say what is wrong.
var quotedInputRe = regexp.MustCompile(`\b(source|header) "(?:[^"\\]|\\.)*"`)

// StartReason is why a watch's start failed, as Home Assistant's Problem
// says it after "not running: ": the reason the pages give
// (friendlyStartError), worded to follow on.
func StartReason(err error) string {
	return strings.TrimSuffix(lowerFirst(friendlyStartError(err)), ".")
}

// friendlyStartError is the reason a watch didn't start, without the
// "watch "name":" prefix and shoutrrr's URL-list wrapper. It goes on the
// pages and to Home Assistant, so it never holds a password or token:
// notify.NewShoutrrr names a line by its host only, and what is quoted
// from a source or header is left out.
func friendlyStartError(err error) string {
	msg := watchPrefix.ReplaceAllString(strings.TrimSpace(err.Error()), "")
	gate := strings.HasPrefix(msg, "gate: ")
	switch {
	case gate && errors.Is(err, ocr.ErrNoTesseract):
		return "The gate is read with tesseract, and tesseract isn't installed. Install it (" + ocr.TesseractInstall() + ") and restart watchglass, or switch Gate engine."
	case gate && errors.Is(err, ocr.ErrNoRapidOCR):
		return "The gate is read with rapidocr, and no Python with the rapidocr package was found. Run pip install rapidocr onnxruntime and restart watchglass, or switch Gate engine."
	case errors.Is(err, supervisor.ErrRapidOCRChecking):
		return rapidWho(gate) + ", and rapidocr didn't answer in time when watchglass started. watchglass is checking again and starts the watch if it answers."
	case errors.Is(err, supervisor.ErrRapidOCRSlow):
		return rapidWho(gate) + ", and rapidocr didn't answer in time, at start-up or when watchglass checked again. Check that python -c \"import rapidocr, onnxruntime\" works, then restart watchglass."
	case errors.Is(err, ocr.ErrNoTesseract):
		// The supervisor says whether the watch names tesseract and
		// whether rapidocr is there to switch to (supervisor.NoTesseract).
		who, others := "This trigger type reads text with tesseract", "sevenseg or rapidocr"
		var nt *supervisor.NoTesseract
		if errors.As(err, &nt) {
			if nt.Named {
				who = "This watch reads with tesseract"
			}
			if !nt.RapidOCR {
				others = "sevenseg"
			}
		}
		return who + ", and tesseract isn't installed. Install it (" + ocr.TesseractInstall() + ") and restart watchglass, or switch Engine to " + others + "."
	case errors.Is(err, ocr.ErrNoRapidOCR):
		return "This watch reads with rapidocr, and no Python with the rapidocr package was found. Run pip install rapidocr onnxruntime and restart watchglass, or switch Engine."
	case strings.HasPrefix(msg, "notify: "):
		// notify.NewShoutrrr names the line and its host, never the rest.
		if m := notifyLineRe.FindStringSubmatch(strings.TrimPrefix(msg, "notify: ")); m != nil {
			return "Notify line " + m[1] + " (" + m[2] + ") can't be used: " + lowerFirst(strings.TrimSuffix(m[3], ".")) + "."
		}
		return "A notify URL can't be used: " + innermost(notifyWrapRe.ReplaceAllString(strings.TrimPrefix(msg, "notify: "), "")) + "."
	case strings.HasPrefix(msg, "source: "):
		why := watchPrefix.ReplaceAllString(strings.TrimPrefix(msg, "source: "), "")
		why = source.RedactText(quotedInputRe.ReplaceAllString(why, "$1"))
		return "The source can't be used: " + strings.TrimSuffix(why, ".") + "."
	}
	return upperFirst(source.RedactText(msg))
}

// rapidWho is what reads with rapidocr: the gate or the watch.
func rapidWho(gate bool) string {
	if gate {
		return "The gate is read with rapidocr"
	}
	return "This watch reads with rapidocr"
}

// notRestarted words the page a save or a moved box shows when the watch
// didn't start again: how the title ends ("Saved, but the watch ...") and
// how the first sentence ends ("..., but NAME ..."). Mostly the watch
// stays stopped until the next save. One that waits for rapidocr's second
// check starts by itself when rapidocr answers (Server.RetryFailed), so
// the page says it isn't running yet and leaves the rest to the reason.
func notRestarted(name string, err error) (title, stays string) {
	if errors.Is(err, supervisor.ErrRapidOCRChecking) {
		return "waits for rapidocr", name + " isn't running yet."
	}
	return "didn't restart", name + " is stopped until you fix this and save again."
}

func joinOr(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}

// Delivery errors. The runner records notify.SendError's text, already
// scrubbed down to scheme://host per failed line ("line 2 of 3
// (ntfy://ntfy.sh): ntfy: status 404; ..."); these turn it into sentences
// that name the line only when the list has more than one.

var (
	deliveryPartRe  = regexp.MustCompile(`^line (\d+) of (\d+) \(([^)]*)\): (.*)$`)
	deliveryCodeRe  = regexp.MustCompile(`(?i)status(?: code)?:?\s+"?(\d{3})\b`)
	deliverySchemes = map[string]string{"generic": "generic+http://", "ntfy": "ntfy+http://", "ntfys": "ntfy+http://"}
)

// deliveryText is the whole failure as one or more sentences, e.g.
// "ntfy+http://10.0.0.2:81 answered HTTP 404: check the topic and the server address."
func deliveryText(raw string) string {
	var out []string
	for _, part := range strings.Split(strings.TrimSpace(raw), "; ") {
		m := deliveryPartRe.FindStringSubmatch(part)
		switch {
		case m == nil:
			out = append(out, upperFirst(deliveryCause(part, "")))
		case m[2] == "1":
			out = append(out, m[3]+" "+deliveryCause(m[4], m[3]))
		default:
			out = append(out, "Line "+m[1]+" ("+m[3]+") "+deliveryCause(m[4], m[3]))
		}
	}
	return strings.Join(out, " ")
}

// retryText says why an alert is still waiting at the URLs that will be
// tried again, short enough for a status line: "Couldn't reach
// ntfy+http://10.0.0.2:81 (connection refused)", or for several lines
// "Couldn't reach line 1 (ntfy+http://h) (connection refused), line 2
// (generic://h) answered HTTP 503". raw is the runner's record, in
// deliveryText's form (the cause in notify.ShortCause's words). A text
// that starts with the URL itself keeps its spelling.
func retryText(raw string) string {
	var out []string
	for _, part := range strings.Split(strings.TrimSpace(raw), "; ") {
		m := deliveryPartRe.FindStringSubmatch(part)
		switch {
		case m == nil:
			out = append(out, notify.Describe("", part))
		case m[2] == "1":
			out = append(out, notify.Describe(m[3], m[4]))
		default:
			out = append(out, notify.Describe("line "+m[1]+" ("+m[3]+")", m[4]))
		}
	}
	text := strings.Join(out, ", ")
	if strings.HasPrefix(text, "couldn't ") || strings.HasPrefix(text, "the service ") || strings.HasPrefix(text, "line ") {
		return upperFirst(text)
	}
	return text
}

// droppedText says why an alert was let go before some URLs took it, as
// the rest of "was not sent: ": "the condition cleared before
// generic+http://h (connection refused) took it, after 1 try." why is
// the runner's (Delivery.Dropped), raw the URLs that hadn't taken it, in
// retryText's form.
func droppedText(why, raw string, tries int) string {
	var who []string
	for _, part := range strings.Split(strings.TrimSpace(raw), "; ") {
		if part == "" {
			continue
		}
		if m := deliveryPartRe.FindStringSubmatch(part); m != nil {
			who = append(who, m[3]+" ("+m[4]+")")
		} else {
			who = append(who, "the notify URL ("+part+")")
		}
	}
	list := "every notify URL"
	switch n := len(who); {
	case n == 1:
		list = who[0]
	case n > 1:
		list = strings.Join(who[:n-1], ", ") + " and " + who[n-1]
	}
	count := "1 try"
	if tries != 1 {
		count = fmt.Sprintf("%d tries", tries)
	}
	return why + " before " + list + " took it, after " + count + "."
}

// deliveryCause says what went wrong sending to one notify URL, as the
// rest of a sentence whose subject is label (scheme://host): "answered
// HTTP 404: check the topic and the server address." It never adds more of the URL than
// label, and label may be "" (the phrase then stands alone).
func deliveryCause(msg, label string) string {
	low := strings.ToLower(msg)
	scheme, _, _ := strings.Cut(label, "://")
	scheme, _, _ = strings.Cut(scheme, "+")
	switch {
	case strings.Contains(low, "proxyconnect"):
		// Go's error when the proxy (HTTPS_PROXY, HTTP_PROXY) couldn't be
		// reached: the advice is about the proxy, not the service's port.
		return "couldn't be reached through the proxy set in HTTPS_PROXY or HTTP_PROXY (" + notify.ShortCause(msg) + "). Check that the proxy is running."
	case strings.Contains(low, "gave http response to https client"),
		strings.Contains(low, "first record does not look like a tls handshake"):
		if alt := deliverySchemes[scheme]; alt != "" {
			return "speaks plain http, not https: use " + alt + "… instead."
		}
		return "speaks plain http, not https."
	case strings.Contains(low, "refused"), strings.Contains(low, "no connection could be made"):
		return withHint("refused the connection. Is anything listening on that port?", label+" "+msg)
	case strings.Contains(low, "no such host"), strings.Contains(low, "name resolution"), strings.Contains(low, "name or service not known"):
		return "couldn't be found (no such host)."
	case strings.Contains(low, "timed out"), strings.Contains(low, "deadline exceeded"), strings.Contains(low, "timeout"):
		return "didn't answer in time."
	case strings.Contains(low, "certificate"), strings.Contains(low, "x509"):
		return "has a TLS certificate watchglass doesn't trust."
	}
	if m := deliveryCodeRe.FindStringSubmatch(msg); m != nil {
		switch code := m[1]; {
		case code == "401" || code == "403":
			return "turned the request down (HTTP " + code + "): check the token or password in the URL."
		case code == "404":
			return "answered HTTP 404: " + notFoundHint(scheme)
		case code == "429":
			return "is limiting how often it takes messages (HTTP 429)."
		case code[0] == '5':
			return "had a server error (HTTP " + code + ")."
		default:
			return "answered HTTP " + code + "."
		}
	}
	if strings.HasPrefix(low, "not sent: ") {
		return "wasn't sent: " + strings.TrimSuffix(msg[len("not sent: "):], ".") + "."
	}
	cause := clip(innermost(msg))
	if !strings.HasSuffix(cause, "…") {
		cause = strings.TrimSuffix(cause, ".") + "."
	}
	// "failed to send notification to …" already says it failed.
	if strings.HasPrefix(strings.ToLower(cause), "failed ") {
		return lowerFirst(cause)
	}
	return "failed: " + cause
}

// notFoundHint is what an HTTP 404 most likely means for a service: the
// part of the URL that names where the message goes is wrong.
func notFoundHint(scheme string) string {
	switch scheme {
	case "ntfy", "ntfys":
		return "check the topic and the server address."
	case "generic":
		return "check the path after the address."
	case "discord", "slack", "teams", "googlechat", "mattermost", "rocketchat", "zulip":
		return "check that the webhook still exists and the token in the URL is right."
	case "telegram":
		return "check the bot token."
	}
	return "check the URL."
}

// plainHTTPFix is the rewrite for a URL whose server answered https with
// plain http: the same URL on the service's +http:// form, or "".
func plainHTTPFix(u string) string {
	low := strings.ToLower(u)
	for _, pre := range []struct{ from, to string }{
		{"generic+https://", "generic+http://"}, {"generic://", "generic+http://"},
		{"ntfy+https://", "ntfy+http://"}, {"ntfys://", "ntfy+http://"}, {"ntfy://", "ntfy+http://"},
	} {
		if strings.HasPrefix(low, pre.from) {
			return pre.to + u[len(pre.from):]
		}
	}
	return ""
}
