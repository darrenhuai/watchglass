package drift

import (
	"image"
	"math"
	"path/filepath"
	"testing"
)

// A small LCD clock (round 6's clock-lcd-2030, cropped): thin segments and
// a thin bezel edge that the coarse pyramid level blurs. There the best
// coarse shift for a picture moved 10 px down was a cell off, and refined
// it lined up at 0.71, just over trustMin, 4.8 px off sideways: a trusted
// check, and the offset "Move the box with it" would use. The right
// shift, a runner-up at the coarse level, lines up at 0.99 refined.
func TestMeasureRefinesTheCoarseRunnersUp(t *testing.T) {
	photo := loadPhoto(t, filepath.Join("testdata", "clock-lcd-2030.jpg"))
	const x0, y0, w, h = 20, 20, 220, 180
	frame := func(dx, dy int, seed int64) image.Image {
		return camera(photo.SubImage(image.Rect(x0-dx, y0-dy, x0-dx+w, y0-dy+h)), plain, 2, seed)
	}
	box := image.Rect(71, 70, 120, 108)
	ref := Take(frame(0, 0, 1), box)
	if ref == nil {
		t.Fatal("no reference")
	}
	for _, sh := range [][2]int{{0, 10}, {0, -10}, {10, 0}, {-10, 0}, {7, 7}, {-7, 7}, {0, 0}} {
		for seed := int64(0); seed < 3; seed++ {
			r := Measure(ref, frame(sh[0], sh[1], 300+seed))
			if !r.Found || r.Local < trustMin || r.Repeats {
				t.Errorf("moved %v: %+v, want a trusted check", sh, r)
				continue
			}
			if e := math.Hypot(r.DX-float64(sh[0]), r.DY-float64(sh[1])); e > 1.5 {
				t.Errorf("moved %v: measured %.2f, %.2f at %.3f, %.1f px off", sh, r.DX, r.DY, r.Local, e)
			}
		}
	}
}
