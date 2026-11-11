package drift

// A gated watch reads its value only on the frames its gate lets through,
// and hands the check ReadNone on the others (runner.go). Observe used to
// reset the run of clean readings on ReadNone, so a gate that opens one
// poll in six never got readRun clean readings in a row, and the "the box
// still reads" way out of the lost rule could never open: a meter in a
// room gone dark, its value still read and published every cycle, was
// reported "not in view" after five minutes and sent the alert.

import (
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// roomChanged is img with every pixel outside keep times gain, plus
// offset and noise; the pixels inside keep stay as they are. The display
// is lit and reads as before; the room around it went dark, or its
// housing is blown out by glare.
func roomChanged(img image.Image, keep image.Rectangle, gain, offset, noise float64, seed int64) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	rng := rand.New(rand.NewSource(seed))
	clamp := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, v+0.5))) }
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if (image.Point{X: x, Y: y}).In(keep) {
				continue
			}
			i := out.PixOffset(x, y)
			n := rng.NormFloat64() * noise
			for c := 0; c < 3; c++ {
				out.Pix[i+c] = clamp(float64(out.Pix[i+c])*gain + offset + n)
			}
		}
	}
	return out
}

// room is a change to everything outside the display.
type room struct {
	name                string
	gain, offset, noise float64
}

// In these rooms the check can't find its reference at all (the score is
// under findMin). A room that is only dimmer doesn't do it: at 4% of its
// light the clock photo still scores 0.78.
var noRoom = []room{
	{"pitch dark, noisy sensor (2% of the light, noise 6)", 0.02, 0, 6},
	{"black, noise 3", 0, 0, 3},
}

// The reads a watch hands the check, poll by poll.
var (
	// The gate opens one poll in six, and the value reads cleanly then.
	gatedReads = func(i int) Read {
		if i%6 == 5 {
			return ReadClean
		}
		return ReadNone
	}
	// No gate: a clean reading every poll.
	ungatedReads = func(int) Read { return ReadClean }
	// The gate opens one poll in six, and the value can't be read.
	gatedUnreadable = func(i int) Read {
		if i%6 == 5 {
			return ReadBad
		}
		return ReadNone
	}
	// The gate never opens.
	gateShut = func(int) Read { return ReadNone }
)

// roomRun settles a tracker on the clock photo, then polls it every
// second for six minutes (lostAfter and a minute) in room r, with the
// reads given, and returns where the check stands and its news.
func roomRun(t *testing.T, r room, reads func(i int) Read) (Status, []Change) {
	t.Helper()
	photo := sony(t)
	base := view(photo, 0, 0)
	box := boxOf(base, sonyBox)
	f, b := settled(t, sonyWatch(), nil, func(s int64) image.Image { return camera(base, plain, 3, s) })
	// A few frames of the room, each with its own noise. Seven of them,
	// so the checks (every fifth poll) see them all in turn.
	var frames []image.Image
	for s := int64(0); s < 7; s++ {
		img := roomChanged(base, box, r.gain, r.offset, r.noise, 1000+s)
		if m := Measure(f.tr.ref, img); m.Found && m.Local >= findMin {
			t.Fatalf("%s: the check still finds its reference (score %.2f, findMin %.2f), so this run would prove nothing", r.name, m.Local, findMin)
		}
		frames = append(frames, img)
	}
	f.every = time.Second
	for i := 0; i < int((lostAfter+time.Minute)/f.every); i++ {
		f.poll(frames[i%len(frames)], reads(i))
	}
	st, _ := b.Status("clock")
	return st, f.news
}

// A gated watch whose value reads cleanly every time its gate opens is
// not "not in view", whatever the room around the display looks like.
func TestGatedWatchIsNotLostWhileItsValueReads(t *testing.T) {
	for _, r := range noRoom {
		st, news := roomRun(t, r, gatedReads)
		if st.State == Lost || len(news) != 0 {
			t.Errorf("%s: a gated watch whose value read cleanly at every sixth poll: state %s, news %+v; want no news", r.name, st.State, news)
		}
	}
}

// The same rooms with no gate, a clean reading every poll: never lost
// either. The gated watch above must do as well as this one.
func TestUngatedWatchIsNotLostWhileItsValueReads(t *testing.T) {
	for _, r := range noRoom {
		st, news := roomRun(t, r, ungatedReads)
		if st.State == Lost || len(news) != 0 {
			t.Errorf("%s: an ungated watch reading cleanly every poll: state %s, news %+v; want no news", r.name, st.State, news)
		}
	}
}

// A gated watch whose value can't be read when the gate opens, in a
// picture the check can't find, is a real loss and is still reported.
func TestGatedWatchThatCantReadIsLost(t *testing.T) {
	for _, r := range noRoom {
		st, news := roomRun(t, r, gatedUnreadable)
		if st.State != Lost || len(news) != 1 || news[0].State != Lost {
			t.Errorf("%s: a gated watch with no clean reading: state %s, news %+v; want lost, said once", r.name, st.State, news)
		}
	}
}

// A gated watch whose gate never opens again (a covered lens shows the
// gate nothing to match) is lost too: polls with no reading to go by
// keep the run of clean readings, they don't add to it.
func TestGatedWatchWhoseGateStaysShutIsLost(t *testing.T) {
	for _, r := range noRoom {
		st, news := roomRun(t, r, gateShut)
		if st.State != Lost || len(news) != 1 || news[0].State != Lost {
			t.Errorf("%s: a gated watch whose gate stayed shut: state %s, news %+v; want lost, said once", r.name, st.State, news)
		}
	}
}

// A covered gated watch whose gate matches noise once and reads a stray
// clean value on that frame is still lost: the run of clean readings from
// before the cover must not carry across the closed polls and be finished
// by the stray one. Poll 4 is the check that starts the loss; 290 is
// shortly before lostAfter runs out.
func TestGatedWatchWithOneStrayCleanReadingIsLost(t *testing.T) {
	for _, r := range noRoom {
		for _, k := range []int{4, 10, 150, 290} {
			stray := func(i int) Read {
				if i == k {
					return ReadClean
				}
				return ReadNone
			}
			st, news := roomRun(t, r, stray)
			if st.State != Lost || len(news) != 1 || news[0].State != Lost {
				t.Errorf("%s: a covered gated watch with one stray clean reading at poll %d: state %s, news %+v; want lost, said once", r.name, k, st.State, news)
			}
		}
	}
}

// gatedFramesEnv names a folder of six frames (frame_0.png to
// frame_5.png) of a real electricity meter whose display cycles: a
// register, blank, another register, blank, the segment test, blank. The
// photos aren't in the repository, so the test below skips without it.
const gatedFramesEnv = "WATCHGLASS_TEST_GATED_FRAMES"

// The real meter, played as a camera plays it: 1.5 s per frame, a poll
// every second, the gate open on frame 0 only. After two minutes the
// room around the lit display changes, for eight minutes. Whatever second
// of the cycle the watch started at, the gated watch is never called
// lost, as the same watch without a gate isn't.
func TestGatedMeterOnRealFramesIsNotLost(t *testing.T) {
	dir := os.Getenv(gatedFramesEnv)
	if dir == "" {
		t.Skipf("set %s to a folder with frame_0.png to frame_5.png of a cycling meter display", gatedFramesEnv)
	}
	var orig []image.Image
	for i := 0; i < 6; i++ {
		orig = append(orig, loadPhoto(t, filepath.Join(dir, fmt.Sprintf("frame_%d.png", i))))
	}
	// The box round the value, and the display's panel, which stays lit
	// (read off frame 0; the frames are 450x800).
	w := config.Watch{Name: "meter", Source: "http://cam.local/snapshot.jpg",
		Region: config.Region{X: 0.315, Y: 0.392, W: 0.41, H: 0.074}}
	if fw, fh := orig[0].Bounds().Dx(), orig[0].Bounds().Dy(); fw != 450 || fh != 800 {
		t.Fatalf("the frames are %dx%d; the box and the panel below are for 450x800 frames", fw, fh)
	}
	panel := image.Rect(5, 298, 375, 412)
	type pattern struct {
		name string
		read func(open bool) Read
	}
	patterns := []pattern{
		{"gated", func(open bool) Read {
			if open {
				return ReadClean
			}
			return ReadNone
		}},
		{"ungated", func(bool) Read { return ReadClean }},
	}
	for _, r := range []room{
		{"dark", 0, 0, 4},
		{"night, 2% of the light", 0.02, 0, 6},
		{"night, 8% of the light", 0.08, 0, 3},
		{"glare on the housing", 0.1, 230, 3},
	} {
		var frames []image.Image
		for i, img := range orig {
			frames = append(frames, roomChanged(img, panel, r.gain, r.offset, r.noise, int64(7+i)))
		}
		for _, p := range patterns {
			settledN, lostN := 0, 0
			for phase := 0; phase < 9; phase++ {
				b := NewBoard()
				tr := b.Tracker(w, nil, func(string, ...any) {})
				f := &feed{t: t, tr: tr, at: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC), every: time.Second}
				start := f.at
				// The frame the next poll gets.
				next := func() int {
					return int((f.at.Add(f.every).Sub(start).Seconds()+float64(phase))/1.5) % 6
				}
				for i := 0; i < 120; i++ {
					idx := next()
					f.poll(orig[idx], p.read(idx == 0))
				}
				if tr.Status().State != Steady {
					// Started on a second of the cycle whose frames don't
					// settle a reference; gated or not makes no difference.
					continue
				}
				settledN++
				for i := 0; i < 480; i++ {
					idx := next()
					f.poll(frames[idx], p.read(idx == 0))
				}
				if tr.Status().State == Lost || len(f.news) != 0 {
					lostN++
					t.Errorf("%s, %s, started at second %d of the cycle: state %s, news %+v; want no news", r.name, p.name, phase, tr.Status().State, f.news)
				}
			}
			t.Logf("%-24s %-8s lost %d of the %d start seconds that settled (9 tried)", r.name, p.name, lostN, settledN)
			if settledN == 0 {
				t.Errorf("%s, %s: no start second settled a reference, so nothing was checked", r.name, p.name)
			}
		}
	}
}
