package web

import (
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/source"
)

// On Linux, macOS and in Docker ffmpeg exits with its negative error code
// mod 256, nearly always three digits ("exit status 254"). That is not an
// HTTP answer, and an ffmpeg that exited ran, so it is installed. The
// messages are the ones a USB camera gave inside the image (no --device,
// --device without the video group) and an RTSP stream ffmpeg can't parse.
func TestSummarizeErrFFmpegExitStatus(t *testing.T) {
	cases := []struct{ name, msg, want string }{
		{"no device",
			"grab: ffmpeg: exit status 254: [video4linux2,v4l2 @ 0x628271da9a00] Cannot open video device /dev/video0: No such file or directory\n[in#0 @ 0x628271dfb0c0] Error opening input: No such file or directory\nError opening input file /dev/video0.\nError opening input files: No such file or directory",
			"ffmpeg couldn't read the stream: no such file or directory"},
		{"permission denied",
			"grab: ffmpeg: exit status 243: [video4linux2,v4l2 @ 0x5a63b5035a00] Cannot open video device /dev/video0: Permission denied\n[in#0 @ 0x5a63b50870c0] Error opening input: Permission denied\nError opening input file /dev/video0.\nError opening input files: Permission denied",
			"ffmpeg couldn't read the stream: permission denied"},
		{"invalid data",
			"grab: ffmpeg: exit status 183: [rtsp @ 0x55d0c0a1b2c0] Invalid data found when processing input",
			"ffmpeg couldn't read the stream: invalid data found when processing input"},
		{"not a camera",
			"grab: ffmpeg: exit status 231: [video4linux2,v4l2 @ 0x5d7242454a00] ioctl(VIDIOC_QUERYCAP): Inappropriate ioctl for device",
			"ffmpeg couldn't read the stream: inappropriate ioctl for device"},
		// Not installed: exec never ran it, so there is no exit status.
		{"not on PATH", `grab: ffmpeg: exec: "ffmpeg": executable file not found in $PATH`, "ffmpeg isn't installed"},
		{"no binary at that path", "grab: ffmpeg: fork/exec /usr/bin/ffmpeg: no such file or directory", "ffmpeg isn't installed"},
	}
	install := "Install it (" + source.FFmpegInstall() + "). If this is still here a minute later, restart watchglass."
	for _, c := range cases {
		got := summarizeErr(c.msg)
		if got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
		if missing := c.want == "ffmpeg isn't installed"; missing != (errHint(c.msg) == install) {
			t.Errorf("%s: hint = %q", c.name, errHint(c.msg))
		}
		if strings.Contains(got, "HTTP") {
			t.Errorf("%s: %q calls ffmpeg's exit status an HTTP answer", c.name, got)
		}
	}
}

// The http source words every answer it turns down as "snapshot <url>:
// status N": a snapshot, the first frame of an MJPEG stream, and a login
// the camera refused, also while the login back-off holds the next try
// (logingate.go adds "(not asked: ...)"). Each still reads as an HTTP
// answer once the pattern stops matching ffmpeg's "exit status".
func TestSummarizeErrHTTPStatusStillRead(t *testing.T) {
	cases := []struct{ name, msg, want string }{
		{"snapshot 404", "no reading for 3 consecutive polls: grab: snapshot http://cam.local:8080/snap: status 404", "cam.local:8080 answered HTTP 404"},
		{"mjpeg 503", "grab: snapshot http://cam.local/video.mjpg: status 503", "cam.local answered HTTP 503"},
		{"bare status", "status 500", "Camera answered HTTP 500"},
		{"login 401", "grab: snapshot http://admin:xxxxx@192.168.1.64/cgi-bin/snapshot.cgi: status 401", "192.168.1.64 turned down the login"},
		{"login held back", "grab: snapshot http://viewer:xxxxx@192.0.2.7/b.jpg: status 401 (not asked: the camera turned this login down 3 times in a row)", "192.0.2.7 turned down the login"},
		{"login 403", "snapshot http://cam.lan/ISAPI/Streaming/channels/101/picture: status 403", "cam.lan turned down the login"},
	}
	for _, c := range cases {
		if got := summarizeErr(c.msg); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
	// ffmpeg's exit status 401 or 403 is not a login the camera turned
	// down (ffmpeg says "401 Unauthorized" for that).
	if loginRefused("grab: ffmpeg: exit status 147: Error opening input files: Permission denied") ||
		loginRefused("ffmpeg: exit status 401: something else") {
		t.Error("loginRefused took ffmpeg's exit status for a refused login")
	}
}

// A USB camera ffmpeg isn't allowed to open: the user watchglass runs as
// isn't in the video group, or the container wasn't given it. The add-on
// maps no video devices, so it gets no hint.
func TestErrHintV4L2PermissionDenied(t *testing.T) {
	const denied = "grab: ffmpeg: exit status 243: [video4linux2,v4l2 @ 0x5a63b5035a00] Cannot open video device /dev/video0: Permission denied\nError opening input files: Permission denied"
	t.Setenv("SUPERVISOR_TOKEN", "")
	t.Setenv("WATCHGLASS_IN_CONTAINER", "")
	if got, want := errHint(denied), "Add the user watchglass runs as to the video group (sudo usermod -aG video <user>). It takes effect when that user logs in again or the service restarts."; got != want {
		t.Errorf("outside a container:\n got  %q\n want %q", got, want)
	}
	t.Setenv("WATCHGLASS_IN_CONTAINER", "1")
	// After --group-add video the same words come back when the host's
	// video group has another number than the image's, so the hint says
	// the next step too, with the device the message names.
	if got, want := errHint(denied), "Give the container the video group: --group-add video for docker run, or group_add: [video] in Compose. If you already did, the host's video group has another number: put the number that stat -c %g /dev/video0 prints in place of video."; got != want {
		t.Errorf("in a container:\n got  %q\n want %q", got, want)
	}
	const denied2 = "grab: ffmpeg: exit status 243: [video4linux2,v4l2 @ 0x5a63b5035a00] Cannot open video device /dev/video2: Permission denied"
	if got := errHint(denied2); !strings.HasSuffix(got, "put the number that stat -c %g /dev/video2 prints in place of video.") {
		t.Errorf("in a container, /dev/video2: %q", got)
	}
	t.Setenv("SUPERVISOR_TOKEN", "x")
	if got := errHint(denied); got != "" {
		t.Errorf("in the add-on: %q, want no hint", got)
	}
	t.Setenv("SUPERVISOR_TOKEN", "")
	for _, msg := range []string{
		// Another source, or another failure of a USB camera.
		"grab: ffmpeg: exit status 1: [rtsp @ 0x55] rtsp://cam/stream: Permission denied",
		"ocr: tesseract: open /tmp/x.png: permission denied",
	} {
		if got := errHint(msg); got != "" {
			t.Errorf("errHint(%q) = %q, want none", firstLine(msg), got)
		}
	}
	// The summary and the hint together, as the snapshot and Test show them.
	if got := withHint(summarizeErr(denied), denied); !strings.HasPrefix(got, "ffmpeg couldn't read the stream: permission denied. Give the container") {
		t.Errorf("withHint = %q", got)
	}
}

// A USB camera whose device isn't there: in a container, nearly always one
// started without --device; outside one, a wrong path or an unplugged
// camera. The hint names the device the message names. The add-on maps no
// video devices, so it gets no hint.
func TestErrHintV4L2MissingDevice(t *testing.T) {
	const missing = "grab: ffmpeg: exit status 254: [video4linux2,v4l2 @ 0x628271da9a00] Cannot open video device /dev/video2: No such file or directory\n[in#0 @ 0x628271dfb0c0] Error opening input: No such file or directory\nError opening input file /dev/video2.\nError opening input files: No such file or directory"
	t.Setenv("SUPERVISOR_TOKEN", "")
	t.Setenv("WATCHGLASS_IN_CONTAINER", "")
	if got, want := errHint(missing), "There is no /dev/video2 on this computer. Check the path and that the camera is plugged in: ls /dev/video* lists the ones it has."; got != want {
		t.Errorf("outside a container:\n got  %q\n want %q", got, want)
	}
	t.Setenv("WATCHGLASS_IN_CONTAINER", "1")
	if got, want := errHint(missing), `Pass the camera into the container: --device /dev/video2 for docker run, or devices: ["/dev/video2:/dev/video2"] in Compose.`; got != want {
		t.Errorf("in a container:\n got  %q\n want %q", got, want)
	}
	// Without the device line, the usual device.
	if got := errHint("grab: ffmpeg: exit status 254: [video4linux2,v4l2 @ 0x1] No such file or directory"); !strings.Contains(got, "--device /dev/video0 ") {
		t.Errorf("no device named: %q", got)
	}
	t.Setenv("SUPERVISOR_TOKEN", "x")
	if got := errHint(missing); got != "" {
		t.Errorf("in the add-on: %q, want no hint", got)
	}
	t.Setenv("SUPERVISOR_TOKEN", "")
	// Not a USB camera: no hint.
	other := "grab: ffmpeg: exit status 254: [file @ 0x1] /srv/frames/a.png: No such file or directory"
	if got := errHint(other); got != "" {
		t.Errorf("errHint(%q) = %q, want none", other, got)
	}
	if got := withHint(summarizeErr(missing), missing); !strings.HasPrefix(got, "ffmpeg couldn't read the stream: no such file or directory. Pass the camera into the container") {
		t.Errorf("withHint = %q", got)
	}
}

// An RTSP camera that never answers: the grab's deadline kills ffmpeg,
// and source.FFmpeg says no frame came in time (ffmpeg.go noFrameInTime).
// That reads as a timeout naming the camera, like an http camera's, not
// as "exit status 1" (Windows) or "killed" (Linux).
func TestSummarizeErrFFmpegNoFrameInTime(t *testing.T) {
	cases := []struct{ name, msg, want string }{
		{"windows", "no reading for 3 consecutive polls: grab: ffmpeg: no frame from rtsp://admin:xxxxx@192.0.2.1:554/stream in 20s: context deadline exceeded (exit status 1)",
			"Timed out reaching 192.0.2.1:554"},
		{"linux", "grab: ffmpeg: no frame from rtsp://192.0.2.1:554/stream in 10s: context deadline exceeded (signal: killed)",
			"Timed out reaching 192.0.2.1:554"},
		{"nothing listens (windows)", "grab: ffmpeg: no frame from rtsp://127.0.0.1:9852/stream in 20s: context deadline exceeded (exit status 1)",
			"Timed out reaching 127.0.0.1:9852"},
		{"a local device", "grab: ffmpeg: no frame from the device in 20s: context deadline exceeded (signal: killed)",
			"Timed out"},
		// The camera answered, but sent video ffmpeg couldn't decode: no
		// keyframe, or stream settings missing. The outputs are
		// internal/source's, as it shortens them (K22's fixtures).
		{"no keyframe", "no reading for 3 consecutive polls: grab: ffmpeg: no frame from rtsp://admin:xxxxx@127.0.0.1:9911/nokey in 20s: context deadline exceeded (exit status 1: [h264 @ 000001885468be80] non-existing PPS 0 referenced\n[h264 @ 000001885468be80] no frame!)",
			"127.0.0.1:9911 sent video ffmpeg couldn't decode within 20s"},
		{"pps out of range", "grab: ffmpeg: no frame from rtsp://192.0.2.7:554/stream in 20s: context deadline exceeded (exit status 1: [h264 @ 0000029232b3ca40] non-existing PPS 1 referenced\n...\n[h264 @ 0000029232b3ca40] pps_id 477 out of range)",
			"192.0.2.7:554 sent video ffmpeg couldn't decode within 20s"},
		{"hevc refs", "grab: ffmpeg: no frame from rtsp://192.0.2.7:554/stream in 15s: context deadline exceeded (exit status 1: [hevc @ 000001a5ca2828c0] Could not find ref with POC -5\n[hevc @ 000001a5ca2828c0] Error constructing the frame RPS.)",
			"192.0.2.7:554 sent video ffmpeg couldn't decode within 15s"},
		{"linux, killed", "grab: ffmpeg: no frame from rtsp://192.0.2.7:554/stream in 10s: context deadline exceeded (signal: killed: [h264 @ 0x55d0c0a1b2c0] non-existing PPS 0 referenced)",
			"192.0.2.7:554 sent video ffmpeg couldn't decode within 10s"},
		// What ffmpeg printed before the deadline doesn't count.
		{"decoder words before the deadline", "grab: ffmpeg: no frame from rtsp://192.0.2.7:554/no-frame!/stream in 20s: context deadline exceeded (exit status 1)",
			"Timed out reaching 192.0.2.7:554"},
		// ffmpeg on Windows that couldn't connect, refused or not answered.
		{"windows -138", "no reading for 3 consecutive polls: grab: ffmpeg: exit status 0xffffff76: [tcp @ 000001b5c30f5600] Connection to tcp://127.0.0.1:9919 failed: Error number -138 occurred\r\n[in#0 @ 000001b5c30f4e80] Error opening input: Error number -138 occurred\r\nError opening input file http://admin:xxxxx@127.0.0.1:9919/snap.jpg.\r\nError opening input files: Error number -138 occurred",
			"Couldn't connect to 127.0.0.1:9919: refused, or no answer"},
		{"windows -138 through a proxy", "grab: ffmpeg: exit status 0xffffff76: [tcp @ 0000] Connection to tcp://10.0.0.5:3128 failed: Error number -138 occurred\r\nError opening input file http://cam.local/snap.jpg.\r\nError opening input files: Error number -138 occurred",
			"Couldn't connect to cam.local: refused, or no answer"},
	}
	for _, c := range cases {
		if got := withHint(summarizeErr(c.msg), c.msg); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}

// A Windows camera (dshow:) that isn't there: ffmpeg's last line is "I/O
// error", which read "i/O error", and the line that says what is wrong
// was only in Technical detail.
func TestDShowCameraThatIsNotThere(t *testing.T) {
	const msg = "grab: ffmpeg: exit status 0xfffffffb: [in#0 @ 00000239796e8600] Could not find video device with name [Kitchen Cam] among source devices of type video.\n[in#0 @ 00000239796e83c0] Error opening input: I/O error\nError opening input file video=Kitchen Cam.\nError opening input files: I/O error"
	want := "ffmpeg couldn't read the stream: I/O error. There is no camera called Kitchen Cam on this computer. ffmpeg -list_devices true -f dshow -i dummy lists the names it has."
	if got := withHint(summarizeErr(msg), msg); got != want {
		t.Errorf("\n got  %q\n want %q", got, want)
	}
}

// lowerFirst lowers the capital of an ordinary word and leaves an acronym,
// a name with a digit and "I" alone.
func TestLowerFirst(t *testing.T) {
	cases := map[string]string{
		"I/O error":                   "I/O error",
		"Error opening input":         "error opening input",
		"HTTP 500":                    "HTTP 500",
		"RTSP":                        "RTSP",
		"A1 is off":                   "A1 is off",
		"A device is not functioning": "a device is not functioning",
		"I can't":                     "I can't",
		"Ünknown":                     "ünknown",
		"already lower":               "already lower",
		"":                            "",
		"X":                           "X",
		"Invalid data found when processing input": "invalid data found when processing input",
	}
	for in, want := range cases {
		if got := lowerFirst(in); got != want {
			t.Errorf("lowerFirst(%q) = %q, want %q", in, got, want)
		}
	}
}
