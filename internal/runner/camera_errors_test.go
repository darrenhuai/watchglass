package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/health"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/source"
)

// fakeFFmpegFails, when set, makes this test binary a stand-in ffmpeg: it
// quotes its input in an error, as ffmpeg does, between 60 KB of the lines
// a stream it can't decode gives, and fails.
const fakeFFmpegFails = "WATCHGLASS_FAKE_FFMPEG_FAILS"

func init() {
	if os.Getenv(fakeFFmpegFails) == "" {
		return
	}
	flood := strings.Repeat("[h264 @ 000001b802afbd00] non-existing PPS 0 referenced\n", 550)
	for i, a := range os.Args {
		if i > 0 && os.Args[i-1] == "-i" {
			fmt.Fprintf(os.Stderr, "Error opening input file %s.\n%s[in#0 @ 0x1] %s: Invalid data found\n%sError opening input files: Invalid data found\n", a, flood, a, flood)
		}
	}
	os.Exit(1)
}

// A camera's password is in nothing a failing watch says: the log, the
// alert, the watch's status (the pages show it), what Home Assistant gets,
// and the verdict saved for the next start. The sources are the forms
// internal/source's tests have more passwords for.
func TestFailingWatchNeverShowsThePassword(t *testing.T) {
	t.Setenv(fakeFFmpegFails, "1")
	cam := httptest.NewServer(http.NotFoundHandler())
	defer cam.Close()
	host := strings.TrimPrefix(cam.URL, "http://")
	store, err := history.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for _, form := range []string{
		"http://admin:{pw}@{host}/snap.jpg",
		"http://{host}/cgi?user=admin&password={pw}&channel=1",
		"http://{host}/cgi?USER=admin&PWD={pw}&CHANNEL=1",
		"http://{host}/snapshot.cgi?loginuse=admin&loginpas={pw}",
		"rtsp://admin:{pw}@{host}/stream1",
		"rtsp://{host}/user=admin&password={pw}&channel=1&stream=0.sdp?real_stream",
		"rtsp://{host}/user=admin_password={pw}_channel=1_stream=0.sdp?real_stream",
		"ffmpeg:-rtsp_transport udp -i rtsp://{host}/user=admin&password={pw}&channel=1 -an",
		"ffmpeg:-headers X-Api-Key:{pw} -i http://{host}/video -an",
	} {
		for _, pw := range []string{"kestrelmagpie", "kestrel&b=magpie", "kestrel%2Fmagpie", "kestrel magpie"} {
			w := watchCfg(config.Trigger{Type: "pixel_change", Threshold: 10})
			w.Source = strings.NewReplacer("{host}", host, "{pw}", pw).Replace(form)
			w.HealthAfter = 2
			src, err := source.For(w)
			if err != nil {
				t.Fatal(err)
			}
			if f, ok := src.(*source.FFmpeg); ok {
				f.Bin = os.Args[0]
				f.Timeout = 5 * time.Minute
			}
			var said []string
			note := func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
			notifier := &fakeNotifier{}
			r, err := New(w, src, nil, notifier, store, note)
			if err != nil {
				t.Fatal(err)
			}
			down := false
			r.OnHealth = func(hev health.Event) { down = down || hev.State == "down"; note("status %+v", hev) }
			r.OnReport = func(rp Report) { note("report %+v", rp) }
			var log failLog
			for range w.HealthAfter {
				_, err := r.Tick(context.Background())
				if err == nil {
					t.Fatalf("a poll of %s read something", w.Source)
				}
				if line, ok := log.failed(err, time.Now()); ok {
					note("log: %s", line)
				}
			}
			saved, _, err := store.LoadHealth(w.Name)
			if err != nil || !down || len(notifier.sent) != 1 || !strings.Contains(strings.Join(said, "\n"), "log: grab: ") {
				t.Fatalf("%s: down %v, %d alerts, saved %+v (%v), said %q", w.Source, down, len(notifier.sent), saved, err, said)
			}
			said = append(said, "alert: "+notifier.sent[0], "saved: "+saved.Message)
			for _, s := range said {
				if strings.Contains(s, "kestrel") || strings.Contains(s, "magpie") {
					t.Errorf("the password of %s is in\n%s", w.Source, s)
				}
				if len(s) > 1200 {
					t.Errorf("%s: %d bytes in one text: %.300s", w.Source, len(s), s)
				}
			}
			if err := store.SaveHealth(w.Name, history.HealthState{}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A grab that runs out of time on a stream ffmpeg can't decode is one
// error, whatever frames ffmpeg saw this time. Another camera, another
// time limit and another error are still new, and the line has the text.
// The outputs are internal/source's captured ones, as it shortens them.
func TestFailLogIgnoresWhatFFmpegPrintedBeforeTheDeadline(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var f failLog
	logged := func(text string) bool {
		at = at.Add(25 * time.Second)
		_, ok := f.failed(errors.New(text), at)
		return ok
	}
	late := func(cam, limit, tail string) string {
		return "grab: ffmpeg: no frame from rtsp://admin:xxxxx@" + cam + "/stream in " + limit + ": context deadline exceeded" + tail
	}
	if !logged(late("192.0.2.7:554", "20s", "")) {
		t.Error("the first failure wasn't logged")
	}
	for _, tail := range []string{
		" (exit status 1: [hevc @ 000001a5ca2828c0] Could not find ref with POC -5\n[hevc @ 000001a5ca2828c0] Error constructing the frame RPS.)",
		" (exit status 1: [hevc @ 000001a5cb0d4100] Could not find ref with POC 122\n[hevc @ 000001a5cb0d4100] Error constructing the frame RPS.)",
		" (exit status 1: [h264 @ 0000029232b3ca40] non-existing PPS 1 referenced\n[h264 @ 0000029232b3ca40] no frame!\n...\n[h264 @ 0000029232b3ca40] pps_id 477 out of range)",
		" (signal: killed: [h264 @ 0x55d0c0a1b2c0] non-existing PPS 0 referenced)",
		" (exit status 1)", // as an earlier version had it
		"",
	} {
		if logged(late("192.0.2.7:554", "20s", tail)) {
			t.Errorf("another timeout of the same camera was logged again: %q", tail)
		}
	}
	if !logged(late("192.0.2.8:554", "20s", "")) {
		t.Error("a timeout of another camera wasn't logged")
	}
	if !logged(late("192.0.2.8:554", "15s", "")) {
		t.Error("a timeout with another limit wasn't logged")
	}
	if !logged("grab: ffmpeg: exit status 8: [rtsp @ 0x55d0c0a1b2c0] method DESCRIBE failed: 404 Not Found") {
		t.Error("another error after the timeouts wasn't logged")
	}
	if !logged(late("192.0.2.8:554", "20s", " (exit status 1: [h264 @ 0x1] no frame!)")) {
		t.Error("a timeout after another error wasn't logged")
	}
	at = at.Add(failLogEvery)
	line, ok := f.failed(errors.New(late("192.0.2.8:554", "20s", " (exit status 1: [h264 @ 0x2] no frame!)")), at)
	if !ok || !strings.HasPrefix(line, "still no frame after ") || !strings.HasSuffix(line, "no frame!)") {
		t.Errorf("the 10 minute line: %q %v", line, ok)
	}
}

// Masking more logins must not change what a watch is: these are v0.1.12's
// fingerprints, so a watch from then keeps its saved state (when it last
// alerted) on the upgrade. The reference for its position check has a key
// of its own, with the values from before the new logins were masked. A
// camera whose login StripLogin doesn't know keeps it in both.
func TestFingerprintsAreV0112s(t *testing.T) {
	for _, c := range []struct{ src, fingerprint, position string }{
		{"http://cam/snap.jpg", "57ff08c671a9fedb8eb444b19f58d3cc2f59ad5b48e09ba9fc90f2b047039294", "3144c555b9b68c5e3a18801f"},
		{"http://admin:pw@cam/snap.jpg", "57ff08c671a9fedb8eb444b19f58d3cc2f59ad5b48e09ba9fc90f2b047039294", "3144c555b9b68c5e3a18801f"},
		{"rtsp://admin:pw@192.0.2.7:554/stream1", "ba13057fd5cfccf54cbbd077e065af1298683790c0257901db33c49cc2efe9c5", "d2b8b68121db7fdc833e897d"},
		{"http://cam/cgi?cmd=Snap&user=admin&password=x&ch=1", "5fcac80465a5a44eeb9bcff83526d694b916b4a59d71c18e97e7305ea6634d9a", "2d4fd9d53863662cbae67f10"},
		{"http://cam/snap.jpg?token=abc", "57ff08c671a9fedb8eb444b19f58d3cc2f59ad5b48e09ba9fc90f2b047039294", "3144c555b9b68c5e3a18801f"},
		{"rtsp://192.0.2.7:554/user=admin&password=word&channel=1&stream=0.sdp?real_stream", "fe753acfe589b5f71b24c8c2c0fcb1cfca214b1c85865b9a80d598e885c9e1aa", "197a7f7e6074de9517698570"},
		{"rtsp://192.0.2.7:554/user=admin_password=word_channel=1_stream=0.sdp?real_stream", "1238e57951d367908ac55c75aeb4dd7b20e1d4c1ca9193930af7d560d1de5481", "7501c713553a5a2a7ee87fcc"},
		{"http://192.0.2.7:81/snapshot.cgi?loginuse=admin&loginpas=word", "43394001325928d0c0ad270642759835eb7e7ef38f1ac4b0b107c90322c5c5d2", "74e092b055c5bcc460b0f415"},
		{"http://192.0.2.7/image/cam1?user=bi&pw=word", "cbd7d4940fe3febbdabc9e6ccb9da10870b77a95a2f5bdb2a09dcf6a38608482", "cb43cb5e551baeb1594c23f8"},
		{"ffmpeg:-rtsp_transport udp -i rtsp://admin:pw@192.0.2.7:554/stream1", "ee5e50fd86d1e154e4658dad422b05e19724e005074a815007949c3c541bbc33", "f88050763f4d7ef6ff959f64"},
		{"ffmpeg:-headers X-Api-Key:word -i http://192.0.2.7/video", "ce0391a4b8c2e429c4ec936065041abf47debd1adf7dd09477735ede9bde4746", "718505bb9e4aedc73d70f06d"},
		{"ffmpeg:-http_proxy http://127.0.0.1:3128 -i http://192.0.2.1/video", "82be1f5231f04e590a8fcaa5966a8dfcbe85ba5103efc383e173906bbccb0d2f", "ca752c9186d51742bbe1e771"},
		{"v4l2:/dev/video0", "1bfe943c0a7aa4aaf8a24cd53e8b70d99767fe0ebdb4cf19467f2ca4069e0c3d", "de5632c69782207d9a3604a2"},
	} {
		w := config.Watch{Name: "meter", Source: c.src, Interval: config.Duration(5 * time.Second),
			Region: config.Region{X: 0.1, Y: 0.2, W: 0.3, H: 0.4}, Engine: "sevenseg",
			Trigger: config.Trigger{Type: "numeric", Op: "gt", Threshold: 60, Confirm: 3, Cooldown: config.Duration(5 * time.Minute)}}
		if got := Fingerprint(w); got != c.fingerprint {
			t.Errorf("%s: fingerprint %s, want v0.1.12's %s", c.src, got, c.fingerprint)
		}
		if got := drift.Key(w); got != c.position {
			t.Errorf("%s: position key %s, want %s", c.src, got, c.position)
		}
	}
}
