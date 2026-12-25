package main

import (
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/source"
)

// A watch on an RTSP camera with no ffmpeg on the machine has no picture,
// and its page says what to install. watchglass itself starts, with every
// other watch. It used to refuse to start at all, so a camera added in the
// web UI stopped every watch at the next restart.
func TestBootGoesOnWithoutFFmpeg(t *testing.T) {
	hideFFmpeg(t)
	b := boot(t, `watches:
  - name: good
    source: demo:sevenseg
    interval: 1s
    engine: sevenseg
    region: {x: 0.14, y: 0.14, w: 0.72, h: 0.72}
    trigger: {type: value, confirm: 1}
  - name: driveway
    source: rtsp://127.0.0.1:9/stream1
    interval: 1s
    region: {x: 0.1, y: 0.1, w: 0.8, h: 0.3}
    trigger: {type: pixel_change, threshold: 25}
`)
	b.waitFor(t, "/watch/driveway", "Install it ("+source.FFmpegInstall()+")")
	if page := b.get(t, "/watch/driveway"); !strings.Contains(page, "ffmpeg isn&#39;t installed") {
		t.Error("the watch's page doesn't say ffmpeg isn't installed")
	}
	if page := b.get(t, "/watch/good"); strings.Contains(page, "isn&#39;t installed") {
		t.Error("the good watch's page says something isn't installed")
	}
	b.stop(t)
	want := `ffmpeg isn't installed, and watch "driveway" gets no picture without it. Install it (` + source.FFmpegInstall() + ")"
	if n := strings.Count(b.logs.String(), want); n != 1 {
		t.Errorf("%d log lines say %q, want 1:\n%s", n, want, b.logs)
	}
}

// hideFFmpeg takes ffmpeg off PATH and out of the places watchglass looks
// after it. Homebrew's directories can't be hidden, so on a Mac that has
// ffmpeg from there the test is skipped.
func hideFFmpeg(t *testing.T) {
	t.Helper()
	for _, k := range []string{"PATH", "LOCALAPPDATA", "ProgramFiles", "ProgramData"} {
		t.Setenv(k, t.TempDir())
	}
	if p, err := source.FindFFmpeg(); err == nil {
		t.Skipf("ffmpeg is at %s, which this test can't hide", p)
	}
}

func TestNoFFmpegNote(t *testing.T) {
	http := config.Watch{Name: "snap", Source: "http://cam/s.jpg"}
	demo := config.Watch{Name: "demo", Source: "demo:printer"}
	rtsp := config.Watch{Name: "a", Source: "rtsp://admin:hunter2@cam/1"}
	usb := config.Watch{Name: "b", Source: "v4l2:/dev/video0"}
	screen := config.Watch{Name: "c", Source: "ffmpeg:-f gdigrab -i desktop"}
	for _, c := range []struct {
		name    string
		watches []config.Watch
		want    string
	}{
		{"none", nil, ""},
		{"none needs it", []config.Watch{http, demo}, ""},
		{"one", []config.Watch{http, rtsp}, `ffmpeg isn't installed, and watch "a" gets no picture without it. Install it (` + source.FFmpegInstall() + ")"},
		{"three", []config.Watch{rtsp, http, usb, screen}, `ffmpeg isn't installed, and 3 watches get no picture without it ("a", "b", "c"). Install it (` + source.FFmpegInstall() + ")"},
	} {
		if got := noFFmpegNote(c.watches); got != c.want {
			t.Errorf("%s: got  %q\nwant %q", c.name, got, c.want)
		}
	}
}
