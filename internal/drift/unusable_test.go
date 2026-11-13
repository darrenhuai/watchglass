package drift

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A box that was too plain to go by is tried again lostAfter after the
// check gave up, from the next clean readings: a room that was dark when
// the watch started has light by then. The page keeps saying it is too
// plain while it tries, and once the picture settles it is checked as
// any other.
func TestUnusableTriesAgainAfterFiveMinutes(t *testing.T) {
	photo := sony(t)
	wall := func(seed int64) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, winW, winH))
		draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{12, 12, 12, 255}}, image.Point{}, draw.Src)
		return camera(img, plain, 2, seed)
	}
	b := NewBoard()
	tr := b.Tracker(sonyWatch(), nil, t.Logf)
	f := &feed{t: t, tr: tr, at: time.Date(2026, 10, 28, 14, 0, 0, 0, time.UTC), every: checkEvery}
	var gaveUp time.Time
	for i := 0; i < 40 && gaveUp.IsZero(); i++ {
		f.poll(wall(int64(i)), ReadClean)
		if tr.Status().State == Unusable {
			gaveUp = f.at
		}
	}
	if gaveUp.IsZero() {
		t.Fatalf("a dark frame never gave up: %+v", tr.Status())
	}
	// Light: the photo from now on. Nothing happens until 5 minutes
	// after it gave up.
	for f.at.Add(f.every).Sub(gaveUp) < lostAfter {
		f.poll(camera(view(photo, 0, 0), plain, 3, f.at.Unix()), ReadClean)
		if tr.st.State != Unusable || tr.ref != nil {
			t.Fatalf("%v after giving up: %+v, ref %v; want it left alone for %v", f.at.Sub(gaveUp), tr.st, tr.ref != nil, lostAfter)
		}
	}
	for i := 0; i < learnReadings+settleChecks+2; i++ {
		f.poll(camera(view(photo, 0, 0), plain, 3, f.at.Unix()), ReadClean)
		if st, _ := b.Status("clock"); st.State != Unusable && st.State != Steady {
			t.Fatalf("while it tries again the page shows %s", st.State)
		}
	}
	if st, _ := b.Status("clock"); st.State != Steady || len(f.news) != 0 {
		t.Fatalf("tried again in the light: %+v, news %+v; want steady", st, f.news)
	}
	for i := 0; i < window+2; i++ {
		f.poll(camera(view(photo, 9, 0), plain, 3, f.at.Unix()), ReadBad)
	}
	if len(f.news) != 1 || f.news[0].Status.DX != 9 {
		t.Errorf("a move after it settled: news %+v", f.news)
	}
}

// panelScene is a light panel that runs across the whole frame on a dark
// screen, with digits in the box: around the box the only edges are the
// panel's top and bottom, so a picture moved sideways lines up as well
// at any shift sideways. moved shifts it dx right, dy down.
func panelScene(dx, dy int, seed int64) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{30, 24, 28, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 120+dy, 640, 300+dy), &image.Uniform{color.RGBA{215, 218, 212, 255}}, image.Point{}, draw.Src)
	for k := 0; k < 5; k++ {
		x := 215 + dx + k*44
		draw.Draw(img, image.Rect(x, 172+dy, x+30, 248+dy), &image.Uniform{color.RGBA{20, 20, 20, 255}}, image.Point{}, draw.Src)
		draw.Draw(img, image.Rect(x+6, 180+dy, x+24, 206+dy), &image.Uniform{color.RGBA{215, 218, 212, 255}}, image.Point{}, draw.Src)
	}
	return camera(img, plain, 2, seed)
}

var panelBox = config.Region{X: 200.0 / 640, Y: 160.0 / 480, W: 240.0 / 640, H: 100.0 / 480}

// A check can't tell how far such a picture moved sideways: it used to
// trust a shift whole digit cells off with a score of 0.94 or more (a
// seven-segment font on a screen, round 6's photos), and "Move the box
// with it" would have put the box on the wrong digits. Such checks
// aren't trusted: the check says the picture repeats and reports no move.
func TestRepeatingSurroundingsAreNotTrusted(t *testing.T) {
	ref := Take(panelScene(0, 0, 1), boxOf(panelScene(0, 0, 1), panelBox))
	if ref == nil {
		t.Fatal("no reference")
	}
	for _, dx := range []int{-12, 0, 7, 16} {
		if r := Measure(ref, panelScene(dx, 0, int64(10+dx))); !r.Found || !r.Repeats {
			t.Errorf("moved %d px sideways: %+v, want found and repeats", dx, r)
		}
	}
	var lines []string
	b := NewBoard()
	w := config.Watch{Name: "panel", Source: "http://cam.local/snap.jpg", Region: panelBox}
	tr := b.Tracker(w, nil, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	f := &feed{t: t, tr: tr, at: time.Date(2026, 10, 28, 14, 0, 0, 0, time.UTC), every: checkEvery}
	for i := 0; i < 40; i++ {
		f.poll(panelScene(0, 0, int64(100+i)), ReadClean)
	}
	for i := 0; i < 20; i++ {
		f.poll(panelScene(14, 0, int64(200+i)), ReadClean)
	}
	st, _ := b.Status("panel")
	if st.State != Unusable || !st.Repeats || len(f.news) != 0 {
		t.Errorf("status %+v, news %+v; want unusable because the picture repeats, and no news", st, f.news)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "repeats") {
		t.Errorf("log %q", lines)
	}
}

// A picture that was lost and comes back is in view again when its
// checks line up well, even if they can't say where it is because the
// surroundings repeat: the "not in view" warning goes.
func TestRepeatingChecksBringALostPictureBack(t *testing.T) {
	tr := NewBoard().Tracker(config.Watch{Name: "c", Region: config.Region{X: 0.4, Y: 0.3, W: 0.2, H: 0.3}}, nil, func(string, ...any) {})
	tr.ref = &Reference{FrameW: 800, FrameH: 450, W: 10, H: 10, Scale: 1}
	at := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	check := func(r Result) {
		at = at.Add(checkEvery)
		tr.judge(r, at)
	}
	for i := 0; i < 20; i++ {
		check(Result{Score: 0.9, Local: 0.9, Found: true})
	}
	for i := 0; i < int(lostAfter/checkEvery)+2; i++ {
		check(Result{Found: true, Score: 0.1, Local: 0.1})
	}
	if st := tr.Status(); st.State != Lost {
		t.Fatalf("covered: %+v, want lost", st)
	}
	check(Result{Score: 0.95, Local: 0.95, Found: true, Repeats: true})
	if st := tr.Status(); st.State != Steady {
		t.Errorf("back in view with checks that repeat: %+v, want steady", st)
	}
}
