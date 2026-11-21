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
	"strings"
	"sync"
	"time"
)

// deviceSlots serializes grabs per capture device. A webcam or capture card
// (dshow, v4l2, avfoundation via ffmpeg:) can be opened by one process at a
// time: when the poll loop, the detail page's snapshot and a Test each spawn
// ffmpeg against the same device, all but one fail with "Could not run
// graph" or "Device or resource busy", and the watch goes down for no
// reason. Network streams have no such limit and are never queued.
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

	// camera is the network URL ffmpeg reads (an rtsp:// source, or the
	// first URL among an ffmpeg: source's arguments), whose refused logins
	// go through the login wait (logingate.go); nil for a device.
	camera *url.URL
	// secrets are the URLs among the arguments that carry a password:
	// ffmpeg prints its input URL in full in its errors.
	secrets []string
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
	for _, a := range args {
		u, err := url.Parse(a)
		if err != nil || u.Scheme == "" || u.Host == "" || !strings.Contains(a, "://") {
			continue
		}
		if f.camera == nil {
			f.camera = u
		}
		if RedactURL(a) != a {
			f.secrets = append(f.secrets, a)
		}
	}
	return f, nil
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
		"(expected rtsp:// rtsps:// v4l2: dshow: or ffmpeg:)", input)
}

func (f *FFmpeg) Grab(ctx context.Context) (image.Image, error) {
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
		msg := "ffmpeg: " + RedactText(err.Error(), f.secrets...)
		if status := refusedStatus(msg); status != 0 && f.camera != nil {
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
// the runner). The error returned still unwraps to both the deadline and
// the process's error.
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
	msg = fmt.Sprintf("ffmpeg: no frame from %s in %s: %v (%s)", from, allowed, ctxErr, strings.TrimPrefix(msg, "ffmpeg: "))
	return msg, errors.Join(ctxErr, err)
}

func runFFmpeg(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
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
