package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// deviceSlots serializes grabs per capture device. A webcam or capture card
// (dshow, v4l2, avfoundation via ffmpeg:) can be opened by one process at a
// time: when the poll loop, the detail page's snapshot and a Test each spawn
// ffmpeg against the same device, all but one fail with "Could not run
// graph" or "Device or resource busy", and the watch goes down for no
// reason. Grabs of the same watch source share one ffmpeg anyway (cameras);
// this is for the ones that don't.
var deviceSlots sync.Map // input string -> chan struct{} (capacity 1)

func deviceSlot(input string) chan struct{} {
	slot, _ := deviceSlots.LoadOrStore(input, make(chan struct{}, 1))
	return slot.(chan struct{})
}

// defaultFFmpegTimeout bounds one frame grab. A hung ffmpeg against a dead
// camera is the most likely reliability failure in this design, so every
// spawn is both context-bound and force-killed after WaitDelay.
const defaultFFmpegTimeout = 20 * time.Second

// ffmpegRunFunc runs the binary and returns its stdout. Injectable so unit
// tests never spawn a real process.
type ffmpegRunFunc func(ctx context.Context, bin string, args ...string) ([]byte, error)

// FFmpeg grabs a single frame by spawning ffmpeg once per poll and letting
// it exit. There is no persistent decoder: between polls this source costs
// nothing, which is the project's headline resource claim.
//
// ffmpeg is invoked as a SUBPROCESS and is never linked or redistributed,
// which keeps watchglass clear of ffmpeg's (L)GPL linking obligations.
type FFmpeg struct {
	Bin     string
	Timeout time.Duration

	inputArgs []string // format/transport flags plus -i <input>
	run       ffmpegRunFunc
	slot      chan struct{} // nil for network streams; see deviceSlots

	// camera is the network URL ffmpeg reads (see cameraURL), whose
	// refused logins go through the login wait (logingate.go) and which a
	// grab that runs out of time names; nil for a device.
	camera *url.URL
	// secrets are the arguments with a password in them: ffmpeg prints its
	// input URL in full in its errors. values are the ones that are a
	// secret whole, such as an API key after -headers.
	secrets, values []string
	// unreadable says what is wrong with a source whose login ffmpeg can't
	// read the way it is typed; "" for any other (unreadableLogin).
	unreadable string
	// key, when set, is what grabs of the same source share (cameras).
	key string
}

// NewFFmpeg builds a frame source for an rtsp://, rtsps://, v4l2:, dshow:,
// or ffmpeg: source string. Other schemes are rejected — use the HTTP
// snapshot source for plain image URLs.
func NewFFmpeg(input string) (*FFmpeg, error) {
	args, err := ffmpegInputArgs(input)
	if err != nil {
		return nil, err
	}
	f := &FFmpeg{
		Bin:       "ffmpeg",
		Timeout:   defaultFFmpegTimeout,
		inputArgs: args,
		run:       runFFmpeg,
	}
	if !strings.HasPrefix(input, "rtsp://") && !strings.HasPrefix(input, "rtsps://") {
		f.slot = deviceSlot(input)
	}
	f.camera = cameraURL(args)
	f.unreadable = unreadableLogin(input)
	for i, a := range args {
		switch {
		case i > 0 && secretOptionRe.MatchString(args[i-1]):
			f.values = append(f.values, a)
		case len(secretsIn(a, true)) > 0:
			f.secrets = append(f.secrets, a)
		}
	}
	return f, nil
}

// cameraURL is the camera among ffmpeg's arguments: the URL after the last
// -i that has one. An earlier URL can be a proxy (-http_proxy) or a
// referer, which isn't the camera a timeout should name or a refused login
// belongs to. With no URL after any -i it is the first one that isn't
// before the first -i, and nil when there is none (a device).
func cameraURL(args []string) *url.URL {
	first := -1
	var camera *url.URL
	for i, a := range args {
		if a != "-i" {
			continue
		}
		if first < 0 {
			first = i
		}
		if i+1 < len(args) {
			if u := networkURL(args[i+1]); u != nil {
				camera = u
			}
		}
	}
	if camera != nil {
		return camera
	}
	for _, a := range args[max(first, 0):] {
		if u := networkURL(a); u != nil {
			return u
		}
	}
	return nil
}

// networkURL is arg as a URL with a host, or nil when it isn't one.
func networkURL(arg string) *url.URL {
	u, err := url.Parse(arg)
	if err != nil || u.Scheme == "" || u.Host == "" || !strings.Contains(arg, "://") {
		return nil
	}
	return u
}

func ffmpegInputArgs(input string) ([]string, error) {
	switch {
	case strings.HasPrefix(input, "rtsp://"), strings.HasPrefix(input, "rtsps://"):
		// TCP transport: UDP silently drops frames on congested networks.
		return []string{"-rtsp_transport", "tcp", "-i", input}, nil
	case strings.HasPrefix(input, "v4l2:"):
		return []string{"-f", "v4l2", "-i", strings.TrimPrefix(input, "v4l2:")}, nil
	case strings.HasPrefix(input, "dshow:"):
		return []string{"-f", "dshow", "-i", strings.TrimPrefix(input, "dshow:")}, nil
	case strings.HasPrefix(input, "ffmpeg:"):
		// Duplicated in config.SourceKind (config cannot import source
		// without an import cycle) — keep both checks in sync.
		raw := strings.TrimSpace(strings.TrimPrefix(input, "ffmpeg:"))
		if raw == "" {
			return nil, fmt.Errorf("ffmpeg: source has no arguments")
		}
		return strings.Fields(raw), nil
	}
	return nil, fmt.Errorf("source %q is not an ffmpeg input "+
		"(expected rtsp:// rtsps:// v4l2: dshow: or ffmpeg:)", RedactURL(input))
}

func (f *FFmpeg) Grab(ctx context.Context) (image.Image, error) {
	if f.key == "" {
		return f.fetch(ctx)
	}
	name := "ffmpeg"
	if f.camera != nil {
		name += ": " + RedactURL(f.camera.String())
	}
	return cameras.grab(ctx, f.key, name, f.fetch)
}

func (f *FFmpeg) fetch(ctx context.Context) (image.Image, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = defaultFFmpegTimeout
	}
	// The time this grab has: the timeout, or less when the caller's own
	// deadline comes first (a snapshot or a Test gives up sooner). Taken
	// from the caller's deadline, not from the one set below, so a grab
	// that has its whole timeout says exactly that, however long the
	// goroutine is held up between the two.
	allowed := timeout
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d < timeout {
			allowed = d
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Waiting for the device counts against the grab's timeout, so a
	// queue behind a hung ffmpeg still fails in bounded time.
	if f.slot != nil {
		select {
		case f.slot <- struct{}{}:
			defer func() { <-f.slot }()
		case <-ctx.Done():
			return nil, fmt.Errorf("ffmpeg: waiting for the device: %w", ctx.Err())
		}
	}

	args := make([]string, 0, len(f.inputArgs)+9)
	args = append(args, "-nostdin", "-loglevel", "error")
	args = append(args, f.inputArgs...)
	args = append(args, "-frames:v", "1", "-f", "image2", "-c:v", "png", "-")

	var tk *ticket
	if f.camera != nil {
		// A camera that turned this login down recently isn't asked again
		// until its wait is over (logingate.go).
		label := RedactURL(f.camera.String())
		var err error
		tk, err = logins.admit(ctx, f.camera, nil, func(status int) string {
			return fmt.Sprintf("ffmpeg: %s: %d %s", label, status, http.StatusText(status))
		})
		if err != nil {
			return nil, err
		}
	}
	out, err := f.run(ctx, f.Bin, args...)
	if err != nil {
		// The password is masked, and a refused login looked for, in all
		// of the text before any of it is left out.
		msg := "ffmpeg: " + f.redact(err.Error())
		status := refusedStatus(msg)
		if f.unreadable != "" {
			msg = unreadableOutput(msg, status, f.unreadable)
		}
		msg = shortOutput(msg)
		if status != 0 && f.camera != nil {
			return nil, tk.refused(status, msg)
		}
		tk.done()
		// Only the grab's deadline: a cancel (a stop, a Save, a browser
		// that left a Test) is not a camera that didn't answer.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg, err = noFrameInTime(f.camera, allowed, ctx.Err(), msg, err)
		}
		return nil, &redactedError{msg: msg, err: err}
	}
	tk.accepted()
	img, err := decodeImage(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: decode frame: %w", err)
	}
	return img, nil
}

// redact masks what text, ffmpeg's error, shows of this source's secrets.
func (f *FFmpeg) redact(text string) string {
	for _, v := range f.values {
		// Shorter ones would also match inside ordinary words.
		if len(v) >= 4 {
			text = strings.ReplaceAll(text, v, masked)
		}
	}
	return RedactText(text, f.secrets...)
}

// exitRe matches the start of an error from a process that failed, as
// os/exec words it: "exit status 1", "signal: killed", and, for one the
// deadline ended, the deadline itself or the wait for its pipes. What
// ffmpeg printed comes after it; when nothing does, it printed nothing.
var exitRe = regexp.MustCompile(`^ffmpeg: (?:exit status [0-9A-Za-z]+|signal: [^:\n]+|` +
	`context deadline exceeded|exec: WaitDelay expired before I/O complete)(?:$|: )`)

// unreadableOutput is msg with ffmpeg's output replaced by why, which says
// what is wrong with the source: the output can name a piece of the
// password (unreadableLogin). A refused login (status) stays in it, for
// the page. An error from before ffmpeg ran (it isn't installed) is left
// as it is, and so is one without output.
func unreadableOutput(msg string, status int, why string) string {
	exit := exitRe.FindString(msg)
	if exit == "" || exit == msg {
		return msg
	}
	if status != 0 {
		exit += fmt.Sprintf("%d %s: ", status, http.StatusText(status))
	}
	return exit + why
}

// maxOutput is the length above which shortOutput shortens ffmpeg's
// output. The error is logged and goes into the down alert, and Telegram
// refuses one over 4096 bytes.
const maxOutput = 800

var (
	outputAddrRe   = regexp.MustCompile(`(\[[^\]@\s]+ @ )((?:0x)?[0-9A-Fa-f]+)\]`)
	outputNumberRe = regexp.MustCompile(`-?[0-9]+`)
	repeatedRe     = regexp.MustCompile(`^Last message repeated [0-9]+ times$`)
	// uncutRe is what a line is never cut inside: an ffmpeg address (half
	// of one is something the runner's errKey can't leave out), a masked
	// password, and a URL up to its host (half a host is the wrong one).
	uncutRe = regexp.MustCompile(`\[[^\]@\s]+ @ (?:0x)?[0-9A-Fa-f]+\]|(?i:[a-z][a-z0-9+.-]*)://[^\s/?#"'<>]*|` + masked)
)

// shortOutput is msg, or when it is over maxOutput bytes, its first two
// and last two different lines, up to 200 bytes of each. A stream ffmpeg
// can't decode prints the same lines for every video frame, often with
// only a frame number changed, and over a thousand of them in one grab.
// Lines that differ only in their numbers and addresses count as one. A
// refused login (401 or 403) stays in the text even when its line is left
// out: it is how the page knows, and knows when the camera is asked again.
func shortOutput(msg string) string {
	if len(msg) <= maxOutput {
		return msg
	}
	var keep []string
	seen := map[string]bool{}
	for i, l := range strings.Split(msg, "\n") {
		l = strings.TrimSpace(l)
		key := l
		if i == 0 {
			// "ffmpeg: exit status 1: " comes before the first line.
			key = key[len(exitRe.FindString(key)):]
		}
		key = outputNumberRe.ReplaceAllString(outputAddrRe.ReplaceAllString(key, "${1}]"), "0")
		if l == "" || seen[key] || repeatedRe.MatchString(l) {
			continue
		}
		seen[key] = true
		keep = append(keep, cutLine(l))
	}
	if n := len(keep); n > 4 {
		keep = []string{keep[0], keep[1], "...", keep[n-2], keep[n-1]}
	}
	short := strings.Join(keep, "\n")
	if status := refusedStatus(msg); status != refusedStatus(short) {
		short += fmt.Sprintf("\n%d %s", status, http.StatusText(status))
	}
	return short
}

// cutLine is l up to 200 bytes, and "..." when it goes on. Addresses don't
// count, so a line whose addresses are longer on the next poll is cut at
// the same word.
func cutLine(l string) string {
	end := maxOutput / 4
	for _, m := range outputAddrRe.FindAllStringSubmatchIndex(l, -1) {
		if m[0] < end {
			end += m[5] - m[4]
		}
	}
	if len(l) <= end {
		return l
	}
	for _, m := range uncutRe.FindAllStringIndex(l, -1) {
		if m[0] < end && end < m[1] {
			end = m[0]
		}
	}
	return strings.ToValidUTF8(l[:end], "") + "..."
}

// noFrameInTime words a grab the deadline ended. Killing ffmpeg leaves
// only "signal: killed", or "exit status 1" on Windows, which reads as a
// crash; a camera that never answered (a wrong address, a camera that is
// off, and on Windows a port nothing listens on) should read as a timeout
// that names the camera, as the http source's does. The camera is shown
// with its password masked, or as "the device" for a local input. The
// time is what the grab was allowed, which a snapshot's or a Test's
// shorter deadline makes less than the grab's own timeout. It is not how
// long ffmpeg ran: that varies with the wait for a device, and a text that
// changes from poll to poll would be logged again every poll (failLog in
// the runner). What ffmpeg printed follows in brackets; when it printed
// nothing, the text ends with the deadline, since how the killed process
// exited says nothing about the camera ("signal: killed" can look like the
// system ran out of memory). The error returned still unwraps to both the
// deadline and the process's error.
func noFrameInTime(camera *url.URL, allowed time.Duration, ctxErr error, msg string, err error) (string, error) {
	from := "the device"
	if camera != nil {
		from = RedactURL(camera.String())
	}
	if allowed >= time.Second {
		allowed = allowed.Round(time.Second)
	} else {
		allowed = allowed.Round(10 * time.Millisecond)
	}
	text := fmt.Sprintf("ffmpeg: no frame from %s in %s: %v", from, allowed, ctxErr)
	if exitRe.FindString(msg) != msg {
		text += " (" + strings.TrimPrefix(msg, "ffmpeg: ") + ")"
	}
	return text, errors.Join(ctxErr, err)
}

func runFFmpeg(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, ffmpegPath(bin), args...)
	// On Windows, a console of its own, so closing watchglass's window
	// doesn't kill a grab in flight (console_windows.go).
	ownConsole(cmd)
	// WaitDelay force-kills an ffmpeg that ignores context cancellation
	// instead of leaking the process and blocking the poll goroutine.
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out, nil
}

// redactedError is a grab error (ffmpeg's output, or the http client's)
// with every password in it masked. It still unwraps to the original, so
// errors.Is sees a context deadline or ErrCertNotTrusted.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }
