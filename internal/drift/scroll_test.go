package drift

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// The room for the console tests: a textured wall, and on it a monitor
// whose bezel frames a console of light text on black, lines 18 px apart
// (consolePitch) unless a test says otherwise.
// Drawn once, bigger than the camera's 960x540 view, so a camera that
// moved sees real wall at every edge.
const (
	roomW, roomH   = 1040, 620
	roomX, roomY   = 40, 40 // where the camera's view starts in the room
	conW, conH     = 960, 540
	consolePitch   = 18
	consoleLines   = 22  // at consolePitch; as deep a block at any pitch
	consoleLeft    = 250 // the screen, in room pixels
	consoleTop     = 150
	consoleRight   = 790
	consoleBottom  = 560
	consoleMarginX = 12
)

// consoleBox is a 140x16 box on one line of the text, in fractions of the
// camera's view.
var consoleBox = config.Region{X: 362.0 / conW, Y: 255.0 / conH, W: 140.0 / conW, H: 16.0 / conH}

// consoleWall is the room without the screen's text: wall, bezel, black
// screen.
func consoleWall() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, roomW, roomH))
	rng := rand.New(rand.NewSource(17))
	// A wall with a coarse texture: blotches of darker and lighter paint,
	// a picture frame, a shelf.
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{150, 140, 128, 255}}, image.Point{}, draw.Src)
	for i := 0; i < 260; i++ {
		x, y, r := rng.Intn(roomW), rng.Intn(roomH), 4+rng.Intn(18)
		v := uint8(110 + rng.Intn(80))
		draw.Draw(img, image.Rect(x-r, y-r/2, x+r, y+r/2), &image.Uniform{color.RGBA{v, v - 6, v - 14, 255}}, image.Point{}, draw.Src)
	}
	draw.Draw(img, image.Rect(60, 80, 190, 230), &image.Uniform{color.RGBA{60, 50, 40, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(72, 92, 178, 218), &image.Uniform{color.RGBA{200, 190, 150, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(820, 420, 1010, 434), &image.Uniform{color.RGBA{90, 70, 50, 255}}, image.Point{}, draw.Src)
	// The monitor: a bezel with a power light, then the screen.
	draw.Draw(img, image.Rect(consoleLeft-28, consoleTop-26, consoleRight+28, consoleBottom+40), &image.Uniform{color.RGBA{28, 28, 30, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(consoleRight-10, consoleBottom+20, consoleRight, consoleBottom+26), &image.Uniform{color.RGBA{40, 200, 80, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(consoleLeft, consoleTop, consoleRight, consoleBottom), &image.Uniform{color.RGBA{4, 4, 6, 255}}, image.Point{}, draw.Src)
	return img
}

// consoleText writes the console's lines on room, pitch px apart,
// starting at line first of the log (a scroll by n lines is first+n): a
// log, each line a time and a host, then words, in a thin 5x9 px font of
// strokes.
func consoleText(room *image.RGBA, first, pitch int) {
	ink := color.RGBA{200, 205, 200, 255}
	glyph := func(x, y int, c byte) {
		if c == ' ' {
			return
		}
		// Each character is a few strokes of a 5x9 cell, the same strokes
		// every time it is drawn.
		bits := uint32(c)*2654435761 + 12345
		strokes := [][4]int{{0, 0, 0, 8}, {4, 0, 4, 8}, {2, 0, 2, 8}, {0, 0, 4, 0}, {0, 4, 4, 4}, {0, 8, 4, 8}, {0, 2, 4, 2}, {0, 6, 4, 6}}
		drawn := 0
		for k, st := range strokes {
			if bits>>(uint(k)*3)&3 != 0 && drawn < 3 {
				continue
			}
			drawn++
			for yy := st[1]; yy <= st[3]; yy++ {
				for xx := st[0]; xx <= st[2]; xx++ {
					room.SetRGBA(x+xx, y+yy, ink)
				}
			}
		}
	}
	words := []string{"nas", "eth0", "up", "timeout", "cron", "session", "opened", "for", "user", "root", "backup.service", "504", "GET", "/api/v1/status",
		"systemd", "Started", "Stopped", "unit", "lease", "renewed", "dhclient", "kernel:", "usb", "disk", "sda1", "mounted", "worker", "[1234]"}
	for row := 0; row*pitch < consoleLines*consolePitch; row++ {
		n := first + row
		rng := rand.New(rand.NewSource(int64(n)*7919 + 1))
		line := fmt.Sprintf("Nov 04 23:%02d:%02d %s", n/60%60, n%60, words[rng.Intn(4)])
		for len(line) < 18+rng.Intn(48) {
			line += " " + words[rng.Intn(len(words))]
		}
		y := consoleTop + 4 + row*pitch
		for k := 0; k < len(line) && consoleLeft+consoleMarginX+(k+1)*7 < consoleRight-consoleMarginX; k++ {
			glyph(consoleLeft+consoleMarginX+k*7, y, line[k])
		}
	}
}

// consoleView is what the camera sends: the console, lines consolePitch
// apart, scrolled to line first, the picture moved dx right and dy down,
// with a little noise.
func consoleView(wall *image.RGBA, first, dx, dy int, seed int64) *image.RGBA {
	return consoleViewAt(wall, consolePitch, first, dx, dy, seed)
}

// consoleViewAt is consoleView with lines pitch px apart.
func consoleViewAt(wall *image.RGBA, pitch, first, dx, dy int, seed int64) *image.RGBA {
	room := image.NewRGBA(wall.Bounds())
	copy(room.Pix, wall.Pix)
	consoleText(room, first, pitch)
	return camera(soften(room.SubImage(image.Rect(roomX-dx, roomY-dy, roomX-dx+conW, roomY-dy+conH))), plain, 2, seed)
}

// soften blurs img a little, as a camera's lens and JPEG do.
func soften(img image.Image) *image.RGBA {
	b := img.Bounds()
	src := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	out := image.NewRGBA(src.Bounds())
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for c := 0; c < 3; c++ {
				var sum, n int
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						xx, yy := x+dx, y+dy
						if xx < 0 || yy < 0 || xx >= w || yy >= h {
							continue
						}
						k := (2 - dx*dx) * (2 - dy*dy)
						sum += k * int(src.Pix[yy*src.Stride+4*xx+c])
						n += k
					}
				}
				out.Pix[y*out.Stride+4*x+c] = uint8(sum / n)
			}
			out.Pix[y*out.Stride+4*x+3] = 255
		}
	}
	return out
}

func consoleWatch() config.Watch {
	return config.Watch{Name: "console", Source: "http://cam.local/snap.jpg", Region: consoleBox}
}

// The box's margin is all lines of text, so the reference is the whole
// frame, and the console scrolling by one line or three is not a move: it
// used to be reported as the picture moving a line up. The same scene
// moved by the camera is still reported, soon and to within 1.5 px.
//
// Consoles come with lines from about 11 px apart (a small font far
// away) to 30: the line pitch is found, and saved, as the lines' own, not
// a multiple of it. These 9 px characters 10 px apart, a pixel between
// lines that the lens blurs, are past what it can tell.
func TestScrollingConsoleIsNotAMove(t *testing.T) {
	wall := consoleWall()
	for _, pitch := range []int{11, 12, 13, 14, 15, consolePitch, 22, 28} {
		t.Run(fmt.Sprintf("lines %d px apart", pitch), func(t *testing.T) {
			t.Parallel()
			view := func(first, dx, dy int, seed int64) image.Image {
				return consoleViewAt(wall, pitch, first, dx, dy, seed)
			}
			ref := Take(view(0, 0, 0, 1), boxOf(view(0, 0, 0, 1), consoleBox))
			if ref == nil || !ref.Widened || math.Abs(ref.Pitch-float64(pitch)) > 0.5 || ref.Area != image.Rect(0, 0, conW, conH) {
				t.Fatalf("reference: %+v, want the whole frame for lines %d px apart", refSummary(ref), pitch)
			}
			for _, scroll := range []int{1, 3} {
				f, _ := settled(t, consoleWatch(), nil, func(s int64) image.Image { return view(0, 0, 0, s) })
				for i := 0; i < 30; i++ {
					f.poll(view(scroll, 0, 0, int64(500+i)), ReadClean)
				}
				if len(f.news) != 0 || f.tr.Status().State != Steady {
					t.Errorf("console scrolled %d lines, nothing moved: %+v, news %+v", scroll, f.tr.Status(), f.news)
				}
			}
			for _, mv := range [][2]int{{9, 0}, {0, -16}} {
				f, _ := settled(t, consoleWatch(), nil, func(s int64) image.Image { return view(0, 0, 0, s) })
				reported := -1
				for i := 0; i < 12; i++ {
					// The text scrolls on while the picture is moved.
					f.poll(view(i/3, mv[0], mv[1], int64(700+i)), ReadClean)
					if len(f.news) > 0 && reported < 0 {
						reported = i + 1
					}
				}
				if reported < 0 || reported > 6 || len(f.news) != 1 {
					t.Errorf("picture moved %v: reported after %d checks, news %+v; want one report within 6", mv, reported, f.news)
					continue
				}
				st := f.news[0].Status
				if e := math.Hypot(st.FX-float64(mv[0]), st.FY-float64(mv[1])); e > 1.5 {
					t.Errorf("picture moved %v: reported %.2f, %.2f, %.2f px off", mv, st.FX, st.FY, e)
				}
			}
		})
	}
}

func refSummary(r *Reference) any {
	if r == nil {
		return nil
	}
	return struct {
		Area    image.Rectangle
		Pitch   float64
		Widened bool
	}{r.Area, r.Pitch, r.Widened}
}

// A restart keeps the widened reference and its numbers, and the console
// scrolling afterwards is still not a move; a save that changes the box
// takes a new reference.
func TestWidenedReferenceSurvivesARestart(t *testing.T) {
	wall := consoleWall()
	store := &memStore{}
	f, _ := settled(t, consoleWatch(), store, func(s int64) image.Image { return consoleView(wall, 0, 0, 0, s) })
	sv, ok := store.m["console"]
	if !ok || !sv.Ref.Widened || sv.Ref.Pitch == 0 {
		t.Fatalf("saved: %+v", refSummary(&sv.Ref))
	}
	tr2 := NewBoard().Tracker(consoleWatch(), store, t.Logf)
	if tr2.Status().State != Steady || tr2.ref == nil || !tr2.ref.Widened || tr2.ref.Pitch != sv.Ref.Pitch {
		t.Fatalf("restored: %+v, %+v", tr2.Status(), refSummary(tr2.ref))
	}
	f2 := &feed{t: t, tr: tr2, at: f.at.Add(time.Minute), every: checkEvery}
	for i := 0; i < 20; i++ {
		f2.poll(consoleView(wall, 2, 0, 0, int64(900+i)), ReadClean)
	}
	if len(f2.news) != 0 || tr2.Status().State != Steady {
		t.Errorf("after the restart the console scrolled: %+v, news %+v", tr2.Status(), f2.news)
	}
	w := consoleWatch()
	w.Region.Y += 36.0 / conH
	if st := NewBoard().Tracker(w, store, t.Logf).Status(); st.State != Learning {
		t.Errorf("a new box: %+v, want learning", st)
	}
}

// A check with a widened reference on a 960x540 JPEG frame, as a camera
// sends it: B4 measured 8 to 9 ms, against 3.5 ms for the box's margin
// alone. A benchmark, not a test: a machine busy with other work can't
// keep a deadline (go test -run X -bench WidenedCheck ./internal/drift).
func BenchmarkWidenedCheck(b *testing.B) {
	wall := consoleWall()
	a, cur := asJPEG(b, consoleView(wall, 0, 0, 0, 1)), asJPEG(b, consoleView(wall, 1, 0, 0, 2))
	ref := Take(a, boxOf(a, consoleBox))
	if ref == nil || !ref.Widened {
		b.Fatalf("reference %+v", refSummary(ref))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		measure(ref, cur, 0, 0)
	}
}

// asJPEG is img as a camera sends it: JPEG, decoded to YCbCr.
func asJPEG(t testing.TB, img image.Image) image.Image {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
