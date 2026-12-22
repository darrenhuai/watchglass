package source

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A stream ffmpeg can't decode: tens of KB of output on every poll
// (shortOutput).

// captured is what ffmpeg 9.0.1 printed in one 20 s grab of a test stream
// it couldn't decode (testdata/ffmpeg-output): h264-nokey and h265-nokey
// have no parameter sets, h265-nokey-sp has them but no keyframe, and
// enc-all and enc are scrambled. Each number is another poll.
func captured(t *testing.T, name string) string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "ffmpeg-output", name+".txt.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// grabFailing is the error of one grab of src whose ffmpeg fails with
// said, after the deadline when late.
func grabFailing(t *testing.T, src, said string, late bool) error {
	t.Helper()
	f, err := NewFFmpeg(src)
	if err != nil {
		t.Fatal(err)
	}
	f.Timeout = time.Hour
	if late {
		f.Timeout = time.Millisecond
	}
	f.run = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		if late {
			<-ctx.Done()
		}
		return nil, errors.New(said)
	}
	if _, err = f.Grab(context.Background()); err == nil {
		t.Fatal("no error")
	}
	return err
}

var testAddrRe = regexp.MustCompile(`@ (?:0x)?[0-9a-f]+\]`)

// sameText is text as the runner's errKey compares it: without addresses.
func sameText(text string) string { return testAddrRe.ReplaceAllString(text, "@ ]") }

func TestFFmpegCapturedOutputIsShort(t *testing.T) {
	for _, c := range []struct {
		name   string
		polls  int
		steady bool   // the same lines every poll
		want   string // the first poll's text after the first bracket
	}{
		{"h264-nokey", 2, true, "exit status 1: [h264 @ ] non-existing PPS 0 referenced\n[h264 @ ] no frame!)"},
		{"h265-nokey", 2, true, "exit status 1: [hevc @ ] PPS id out of range: 0)"},
		{"h265-nokey-sp", 3, false, "exit status 1: [hevc @ ] Could not find ref with POC -5\n[hevc @ ] Error constructing the frame RPS.)"},
		{"enc-all", 3, false, ""},
		{"enc", 1, false, ""},
	} {
		texts := map[string]bool{}
		for i := range c.polls {
			said := captured(t, fmt.Sprintf("%s-%d", c.name, i))
			for _, late := range []bool{true, false} {
				err := grabFailing(t, "rtsp://admin:pw-k22@192.0.2.7:554/stream", "exit status 1: "+said, late)
				msg := err.Error()
				if len(said) < 20_000 || len(msg) > 1000 || strings.Contains(msg, "pw-k22") {
					t.Errorf("%s poll %d: %d bytes of output make an error of %d:\n%s", c.name, i, len(said), len(msg), msg)
				}
				if late {
					texts[sameText(msg)] = true
					if _, tail, _ := strings.Cut(sameText(msg), "exceeded ("); i == 0 && c.want != "" && tail != c.want {
						t.Errorf("%s: shortened to\n%s\nwant\n%s", c.name, tail, c.want)
					}
				}
				if errors.Is(err, context.DeadlineExceeded) != late {
					t.Errorf("%s: errors.Is(err, DeadlineExceeded) = %v, late %v", c.name, !late, late)
				}
			}
		}
		// The lines whose numbers change between polls stay different
		// here: the runner's errKey leaves a late grab's lines out.
		if c.steady && len(texts) != 1 {
			t.Errorf("%s: %d polls gave %d different texts", c.name, c.polls, len(texts))
		}
		if !c.steady && c.polls > 1 && len(texts) == 1 {
			t.Errorf("%s: every poll gave the same text, so this says nothing about numbers that change", c.name)
		}
	}
}

// The same two lines for every video frame, and another number of frames
// on the next poll.
func TestFFmpegFloodIsShortAndSteady(t *testing.T) {
	flood := func(frames int, addr string) string {
		var b strings.Builder
		b.WriteString("exit status 1: ")
		for range frames {
			fmt.Fprintf(&b, "[h264 @ %s] non-existing PPS 0 referenced\r\n    Last message repeated 1 times\r\n[h264 @ %s] no frame!\r\n", addr, addr)
		}
		return strings.TrimSpace(b.String())
	}
	for _, late := range []bool{true, false} {
		const src = "rtsp://admin:pw-k22@192.0.2.7:554/stream"
		a := grabFailing(t, src, flood(440, "0000023f0f7bc480"), late).Error()
		b := grabFailing(t, src, flood(457, "000001764436aaaa"), late).Error()
		if len(a) > 400 {
			t.Errorf("late %v: the error is %d bytes", late, len(a))
		}
		if sameText(a) != sameText(b) {
			t.Errorf("late %v: two polls of one failure read differently:\n%s\n%s", late, a, b)
		}
	}
}

func TestShortOutputLeavesShortTextAlone(t *testing.T) {
	for _, s := range []string{
		"ffmpeg: exit status 1: [in#0 @ 0x1] Could not find video device with name [Cam] among source devices of type video.\r\n[in#0 @ 0x2] Error opening input: I/O error\r\nError opening input file video=Cam.\r\nError opening input files: I/O error",
		"ffmpeg: exit status 1: same\nsame\n    Last message repeated 3 times\nsame",
		"ffmpeg: exit status 1: " + strings.Repeat("x", maxOutput-len("ffmpeg: exit status 1: ")),
	} {
		if got := shortOutput(s); got != s {
			t.Errorf("%d bytes changed:\n%q\nto\n%q", len(s), s, got)
		}
	}
}

func TestShortOutputKeepsTheFirstAndLastLines(t *testing.T) {
	var b strings.Builder
	b.WriteString("ffmpeg: exit status 1: the first line")
	for i := range 300 {
		fmt.Fprintf(&b, "\n[h264 @ 0x%x] line %s %d", uint64(0x55d0c0a1b2c0)+uint64(i), strings.Repeat("a", i%30), i)
	}
	b.WriteString("\nthe last line " + strings.Repeat("é", 200))
	got := shortOutput(b.String())
	lines := strings.Split(got, "\n")
	if len(lines) != 5 || lines[0] != "ffmpeg: exit status 1: the first line" || !strings.HasSuffix(lines[1], "] line  0") || lines[2] != "..." ||
		!strings.Contains(lines[3], "] line aaaa") || !strings.HasPrefix(lines[4], "the last line éé") || !strings.HasSuffix(lines[4], "é...") || len(lines[4]) > 203 {
		t.Errorf("shortened to:\n%s", got)
	}
}

// A refused login anywhere in the output starts the login wait, and the
// text still says so, which is how the page knows.
func TestShortOutputKeepsARefusedLogin(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "[h264 @ 0xabc] a different line %s\n", strings.Repeat("a", i))
	}
	for status, line := range map[int]string{
		401: "[rtsp @ 0xabc] method DESCRIBE failed: 401 Unauthorized\n",
		403: strings.Repeat("a long line ", 30) + "Server returned 403 Forbidden (access denied)\n",
	} {
		freshLogins(t)
		err := grabFailing(t, "rtsp://admin:pw-k22@192.0.2.7:554/stream", "exit status 1: "+b.String()+line+b.String(), false)
		var lre *LoginRefusedError
		if !errors.As(err, &lre) || lre.Status != status || len(logins.byID) != 1 {
			t.Errorf("%d in the middle of a long output: %v, %d waits", status, err, len(logins.byID))
		}
		if len(err.Error()) > 1000 || refusedStatus(err.Error()) != status {
			t.Errorf("%d: the text (%d bytes) no longer says it:\n%s", status, len(err.Error()), err)
		}
	}
}

// A long error whose lines are the same on every poll is one error,
// wherever its lines are cut and however long the addresses in them are
// (6 to 8 digits on a 32-bit Raspberry Pi).
func TestShortOutputOfASteadyErrorIsSteady(t *testing.T) {
	words := strings.Fields("alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike november oscar papa")
	for pad := range 240 {
		texts := map[string]bool{}
		for _, addr := range []string{"0000023f0f7bc480", "000001764436aaaa", "0x55d0c0a1b2c0", "0x1f3ac50", "0x4a2c50"} {
			var b strings.Builder
			b.WriteString("exit status 1: ")
			for _, w := range words {
				fmt.Fprintf(&b, "[mov,mp4,m4a @ %s] can't use the %s table%s [dec:h264 @ %s] failed and failed and failed\n", addr, w, strings.Repeat("s", pad), addr)
			}
			texts[sameText(grabFailing(t, "rtsp://192.0.2.7:554/stream", strings.TrimSpace(b.String()), false).Error())] = true
		}
		if len(texts) != 1 {
			t.Fatalf("padding %d: %d different texts for one error", pad, len(texts))
		}
	}
}

// A line is never cut inside an address, a masked password or a URL's
// host.
func TestCutLineKeepsThingsWhole(t *testing.T) {
	for what, part := range map[string]string{
		"address":  "[vist#0:0/h264 @ 000001d0970bd400]",
		"password": "&password=xxxxx&channel=1",
		"host":     "rtsp://admin:xxxxx@192.0.2.77:554/stream1",
	} {
		whole := map[string]string{"address": part, "password": masked, "host": "rtsp://admin:xxxxx@192.0.2.77:554"}[what]
		start := whole[:4]
		for pad := range 260 {
			l := strings.Repeat("x ", pad/2) + strings.Repeat("-", pad%2) + part + strings.Repeat(" y", 200)
			got := cutLine(l)
			if strings.Contains(got, start) != strings.Contains(got, whole) || !strings.HasSuffix(got, "...") || len(got) > 260 {
				t.Errorf("%s at %d: cut to %q", what, pad, got)
			}
		}
	}
}

// The password is masked before anything is cut: whatever form it has and
// wherever the cut falls, a 60 KB error shows no part of it.
func TestLongErrorsNeverShowThePassword(t *testing.T) {
	flood := strings.Repeat("\n[h264 @ 000001b802afbd00] non-existing PPS 0 referenced", 1100)
	for _, form := range testForms {
		if !strings.HasPrefix(form.url, "rtsp://") {
			continue
		}
		for _, pw := range []string{"kestrelmagpie", "kestrel&magpie", "kestrel_magpie", "kestrel magpie", "kestrel#magpie", "kestrel%26magpie"} {
			src := strings.ReplaceAll(form.url, "PW", pw)
			// Every place the cut can fall in one go: the URL at another
			// distance from the start of each line. First one poll as it
			// is, then the lines one at a time.
			var lines []string
			for pad := range 210 {
				lines = append(lines, strings.Repeat("x", pad)+" "+src+" "+strings.Repeat("y", 250))
			}
			freshLogins(t)
			err := grabFailing(t, src, "exit status 1: "+lines[0]+flood+"\n"+strings.Join(lines, "\n")+flood, false)
			noPassword(t, "a 60 KB error", src, err.Error())
			f, _ := NewFFmpeg(src)
			for pad, l := range lines {
				got := shortOutput("ffmpeg: " + f.redact("exit status 1: "+l+"\n"+l+"\n"+lines[0]+strings.Repeat("\nflood", 200)))
				noPassword(t, fmt.Sprintf("a URL at byte %d", pad), src, got)
				if len(got) > 1000 {
					t.Errorf("a URL at byte %d: %d bytes", pad, len(got))
				}
			}
		}
	}
}

func BenchmarkRedactFlood(b *testing.B) {
	said := "exit status 1: " + strings.Repeat("[h264 @ 000001b802afbd00] non-existing PPS 0 referenced\n    Last message repeated 1 times\n", 1400)
	f, err := NewFFmpeg("rtsp://192.0.2.7:554/user=admin&password=word&channel=1&stream=0.sdp?real_stream")
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(said)))
	for b.Loop() {
		shortOutput("ffmpeg: " + f.redact(said))
	}
}
