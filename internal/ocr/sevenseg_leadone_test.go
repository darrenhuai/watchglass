package ocr

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"strings"
	"testing"
)

// A slanted, slightly blurred "1" (sizeRef, loneBar). Its single bar's ends
// were taken for a top and a bottom bar, so the "1" counted as a smaller
// digit, two thirds of the row; the lean widened its box past wideCellFrac
// of that, it was laid out as a full-width digit with no left side, and the
// top of the leaning bar lit the top bar's probes: 12.3 read 72.3 and 1.5
// read 7.5. The decoder measured no lean on these renders, so nothing was
// de-sheared.

// TestSevenSegSlantedLeadingOne holds the reads of V20's slant sweep (its
// generator, seeds and crops) that read 72.3 or 7.5 before the fix: 12.3 at
// 30 and 36 px leaning 0.15 to 0.22, and 1.5 at 28 and 30 px leaning 0.12
// to 0.22, all blurred, LED and LCD, with and without noise. exact: the read
// the fix gives; the others read with a '?' (the 1 against the box's edge,
// or another digit unsure), or, once, a lone "-", the 1 left out as a bar at
// the edge of a tight box and the rest unread: never a number that isn't the
// display's.
func TestSevenSegSlantedLeadingOne(t *testing.T) {
	type row struct {
		text      string
		h, stroke int
		lean      float64
		dark      bool
		gap       int
		noise     float64
		crop      float64
		seed      int64
		exact     bool
	}
	rows := []row{
		{"1.5", 28, 4, 0.12, false, 0, 4, -1, 5454, true},
		{"1.5", 28, 4, 0.12, true, 0, 4, 0.05, 5460, false},
		{"1.5", 28, 4, 0.12, true, 1, 4, 0.05, 5462, false},
		{"1.5", 28, 4, 0.15, true, 1, 4, 0.05, 5486, false},
		{"1.5", 28, 4, 0.18, false, 0, 4, 0.05, 5502, false},
		{"1.5", 28, 4, 0.18, true, 1, 4, 0.05, 5510, false},
		{"1.5", 28, 4, 0.22, true, 1, 4, 0.05, 5534, true},
		{"1.5", 28, 4, 0.22, true, -1, 0, -1, 5535, true},
		{"1.5", 28, 4, 0.22, true, -1, 4, -1, 5536, true},
		{"1.5", 30, 4, 0.18, false, 1, 4, 0.05, 5672, true},
		{"12.3", 30, 4, 0.18, false, 0, 0, -1, 6677, false},
		{"12.3", 30, 4, 0.18, false, 0, 0, 0.05, 6677, false},
		{"12.3", 30, 4, 0.18, false, 1, 0, -1, 6679, false},
		{"12.3", 30, 4, 0.18, false, 1, 0, 0.05, 6679, false},
		{"12.3", 30, 4, 0.18, false, -1, 0, -1, 6681, false},
		{"12.3", 30, 4, 0.18, false, -1, 0, 0.05, 6681, false},
		{"12.3", 30, 4, 0.18, false, -1, 4, 0.05, 6682, false},
		{"12.3", 30, 4, 0.18, true, 0, 0, -1, 6683, false},
		{"12.3", 30, 4, 0.18, true, 0, 0, 0.05, 6683, false},
		{"12.3", 30, 4, 0.18, true, 0, 4, -1, 6684, false},
		{"12.3", 30, 4, 0.18, true, 0, 4, 0.05, 6684, false},
		{"12.3", 30, 4, 0.18, true, 1, 0, -1, 6685, false},
		{"12.3", 30, 4, 0.18, true, 1, 0, 0.05, 6685, false},
		{"12.3", 30, 4, 0.18, true, -1, 0, -1, 6687, false},
		{"12.3", 30, 4, 0.18, true, -1, 0, 0.05, 6687, false},
		{"12.3", 36, 5, 0.15, true, 0, 0, -1, 6827, true},
		{"12.3", 36, 5, 0.15, true, 0, 0, 0.05, 6827, true},
		{"12.3", 36, 5, 0.15, true, 0, 4, -1, 6828, true},
		{"12.3", 36, 5, 0.15, true, 0, 4, 0.05, 6828, true},
		{"12.3", 36, 5, 0.15, true, 1, 0, -1, 6829, true},
		{"12.3", 36, 5, 0.15, true, 1, 0, 0.05, 6829, true},
		{"12.3", 36, 5, 0.15, true, 1, 4, -1, 6830, true},
		{"12.3", 36, 5, 0.15, true, 1, 4, 0.05, 6830, true},
		{"12.3", 36, 5, 0.15, true, -1, 0, -1, 6831, true},
		{"12.3", 36, 5, 0.15, true, -1, 0, 0.05, 6831, true},
		{"12.3", 36, 5, 0.15, true, -1, 4, -1, 6832, true},
		{"12.3", 36, 5, 0.15, true, -1, 4, 0.05, 6832, true},
		{"12.3", 36, 5, 0.18, false, 0, 0, -1, 6845, false},
		{"12.3", 36, 5, 0.18, false, 0, 0, 0.05, 6845, true},
		{"12.3", 36, 5, 0.18, false, 0, 4, -1, 6846, true},
		{"12.3", 36, 5, 0.18, false, 1, 0, -1, 6847, false},
		{"12.3", 36, 5, 0.18, false, 1, 0, 0.05, 6847, true},
		{"12.3", 36, 5, 0.18, false, -1, 0, -1, 6849, false},
		{"12.3", 36, 5, 0.18, false, -1, 0, 0.05, 6849, true},
		{"12.3", 36, 5, 0.18, false, -1, 4, -1, 6850, true},
		{"12.3", 36, 5, 0.18, false, -1, 4, 0.05, 6850, true},
		{"12.3", 36, 5, 0.18, true, 0, 0, -1, 6851, true},
		{"12.3", 36, 5, 0.18, true, 0, 0, 0.05, 6851, true},
		{"12.3", 36, 5, 0.18, true, 0, 4, -1, 6852, true},
		{"12.3", 36, 5, 0.18, true, 0, 4, 0.05, 6852, true},
		{"12.3", 36, 5, 0.18, true, 1, 0, -1, 6853, true},
		{"12.3", 36, 5, 0.18, true, 1, 0, 0.05, 6853, true},
		{"12.3", 36, 5, 0.18, true, 1, 4, -1, 6854, true},
		{"12.3", 36, 5, 0.18, true, 1, 4, 0.05, 6854, true},
		{"12.3", 36, 5, 0.18, true, -1, 0, -1, 6855, true},
		{"12.3", 36, 5, 0.18, true, -1, 0, 0.05, 6855, true},
		{"12.3", 36, 5, 0.18, true, -1, 4, -1, 6856, true},
		{"12.3", 36, 5, 0.18, true, -1, 4, 0.05, 6856, true},
		{"12.3", 36, 5, 0.22, false, 0, 0, -1, 6869, false},
		{"12.3", 36, 5, 0.22, false, 0, 0, 0.05, 6869, false},
		{"12.3", 36, 5, 0.22, false, 0, 4, -1, 6870, false},
		{"12.3", 36, 5, 0.22, false, 0, 4, 0.05, 6870, true},
		{"12.3", 36, 5, 0.22, false, 1, 0, -1, 6871, false},
		{"12.3", 36, 5, 0.22, false, 1, 0, 0.05, 6871, false},
		{"12.3", 36, 5, 0.22, false, -1, 0, -1, 6873, false},
		{"12.3", 36, 5, 0.22, false, -1, 0, 0.05, 6873, false},
		{"12.3", 36, 5, 0.22, true, 0, 0, -1, 6875, false},
		{"12.3", 36, 5, 0.22, true, 0, 0, 0.05, 6875, false},
		{"12.3", 36, 5, 0.22, true, 0, 4, -1, 6876, false},
		{"12.3", 36, 5, 0.22, true, 0, 4, 0.05, 6876, true},
		{"12.3", 36, 5, 0.22, true, 1, 0, -1, 6877, false},
		{"12.3", 36, 5, 0.22, true, 1, 0, 0.05, 6877, false},
		{"12.3", 36, 5, 0.22, true, 1, 4, -1, 6878, false},
		{"12.3", 36, 5, 0.22, true, 1, 4, 0.05, 6878, false},
		{"12.3", 36, 5, 0.22, true, -1, 0, -1, 6879, false},
		{"12.3", 36, 5, 0.22, true, -1, 0, 0.05, 6879, false},
		{"12.3", 36, 5, 0.22, true, -1, 4, -1, 6880, false},
		{"12.3", 36, 5, 0.22, true, -1, 4, 0.05, 6880, false},
	}
	exact := 0
	for _, r := range rows {
		o := renderOpts{H: r.h, Stroke: r.stroke, Gap: 1, Shear: r.lean, Blur: 1, Noise: r.noise, Dark: r.dark, Seed: r.seed}
		if r.gap >= 0 {
			o = o.withDotGap(r.gap)
		}
		got, words := decode(t, slantedCrop(render(r.text, o), r.crop))
		where := fmt.Sprintf("%s H%d lean %.2f dark %v gap %d noise %.0f crop %.2f seed %d", r.text, r.h, r.lean, r.dark, r.gap, r.noise, r.crop, r.seed)
		switch {
		case got == r.text:
			exact++
		case r.exact:
			t.Errorf("%s: read %q %v, want %s", where, got, words, r.text)
		case strings.HasPrefix(got, "7"):
			t.Errorf("%s: read %q %v: the 1 read as a 7", where, got, words)
		case !strings.Contains(got, "?") && strings.ContainsAny(got, "0123456789"):
			t.Errorf("%s: read a confident %q %v, want %s or a '?'", where, got, words, r.text)
		}
	}
	t.Logf("%d of %d read exactly", exact, len(rows))
}

// TestSevenSegSlantedLeadingOneBoldOrNoisy holds the reads where a slanted
// leading 1 still read a confident 7 once sizeRef judged a full-size 1
// against the row: a bold font (stroke 7 at 36 px, a fifth of the height),
// whose 1 runs less of the row than fullOneFrac, and heavy noise, whose
// specks broke loneBar's one run a row. The rows are the K17 checkers'
// sweeps (their generators and seeds). Laid out as a full-width digit, the
// bar spelled 7 (10.0 read 789, 123 read 723); a lone bar now reads '?'
// there, and nothing may read a confident wrong number. 2713 is a 1 in
// third place: flattened, its upper bar tapered to a pixel over the gap
// between its bars, loneBar failed it, and it read 2773.
func TestSevenSegSlantedLeadingOneBoldOrNoisy(t *testing.T) {
	rows := []struct {
		text        string
		h, stroke   int
		lean        float64
		blur        int
		dark        bool
		noise, crop float64
		seed        int64
	}{
		{"10.0", 36, 7, 0.22, 1, false, 0, -1, 110353},
		{"10.0", 36, 7, 0.22, 2, false, 0, -1, 110357},
		{"10.0", 36, 7, 0.22, 2, false, 0, 0.05, 110357},
		{"10.0", 36, 7, 0.22, 2, true, 0, 0.05, 110359},
		{"10.0", 36, 7, 0.22, 2, true, 4, -1, 110360},
		{"10.0", 36, 7, 0.22, 2, true, 4, 0.05, 110360},
		{"100", 36, 7, 0.22, 2, false, 0, -1, 150357},
		{"100", 36, 7, 0.22, 2, false, 0, 0.05, 150357},
		{"100", 36, 7, 0.22, 2, true, 0, 0.05, 150359},
		{"100", 36, 7, 0.22, 2, true, 4, -1, 150360},
		{"100", 36, 7, 0.26, 2, true, 4, -1, 150372},
		{"100", 36, 7, 0.26, 2, true, 4, 0.05, 150372},
		{"100", 24, 3, 0.15, 2, false, 4, 0.05, 150046},
		{"17", 44, 6, 0.30, 1, false, 4, 0.05, 140474},
		{"15", 24, 3, 0.22, 1, false, 8, -1, 7513},
		{"15", 30, 4, 0.10, 1, false, 8, 0.05, 7657},
		{"15", 36, 5, 0.22, 1, false, 8, 0.05, 7874},
		{"123", 30, 4, 0.12, 1, false, 8, -1, 8281},
		{"123", 30, 4, 0.12, 1, false, 8, 0.05, 8281},
		{"123", 36, 5, 0.15, 1, true, 8, 0.05, 8432},
		{"2713", 36, 5, 0.18, 1, false, 8, -1, 10250},
		{"2713", 36, 5, 0.18, 1, false, 8, 0.05, 10250},
	}
	for _, r := range rows {
		o := renderOpts{H: r.h, Stroke: r.stroke, Gap: 1, Shear: r.lean, Blur: r.blur, Noise: r.noise, Dark: r.dark, Seed: r.seed}
		got, words := decode(t, slantedCrop(render(r.text, o), r.crop))
		if got != r.text && !strings.Contains(got, "?") && strings.ContainsAny(got, "0123456789") {
			t.Errorf("%s H%d stroke %d lean %.2f blur %d dark %v noise %.0f crop %.2f seed %d: read a confident %q %v, want %s or a '?'",
				r.text, r.h, r.stroke, r.lean, r.blur, r.dark, r.noise, r.crop, r.seed, got, words, r.text)
		}
	}
}

// TestSevenSegSlantedTenthsOne: a slanted display's tenths drawn a little
// smaller than the digits before them (R2's L fonts, segments standing
// apart, 40 to 60 px, leaning 0.15, blurred; the 7 with a hook), a dim
// point. The tenths' 1, a lone bar, was laid out in a cell its own size,
// and the top of the leaning bar lit the top bar's probes: 17.1 at 60 px
// read a confident 17.7 once the leading 1 read right let that threshold
// level win. Read '?' there, the lone bar then counted as ghosts at the
// loose level and handed the row to the tight one, which took a piece of
// the 1's foot for the point: 17.1 at 40 px read 171. and 7.1 read 71.
// (oneElsewhere, ghostEvidence). Each reads exactly, or with its tenths
// '?' where the 1 is in doubt; never 17.7 or a moved point.
func TestSevenSegSlantedTenthsOne(t *testing.T) {
	fonts := map[string]renderOpts{
		"L60a": {H: 60, Stroke: 7, Gap: 1, Overlap: -3, Seed: 31, Blur: 1, Shear: 0.15},
		"L60b": {H: 60, Stroke: 7, Gap: 2, Overlap: -2, Seed: 32, Blur: 1, Shear: 0.15},
		"L40a": {H: 40, Stroke: 4, Gap: 1, Overlap: -2, Seed: 35, Blur: 1, Shear: 0.15},
		"L40b": {H: 40, Stroke: 4, Gap: 2, Overlap: -1, Seed: 36, Blur: 1, Shear: 0.15},
	}
	for _, c := range []struct {
		font, big string
		pt        string
		dim       float64
		share     float64
		exact     bool
	}{
		{"L60a", "1Z", "dim15", 0.15, 0.95, true},
		{"L60a", "1Z", "dim30", 0.3, 0.95, true},
		{"L60a", "1Z", "dim15", 0.15, 0.85, false},
		{"L60a", "1Z", "dim30", 0.3, 0.85, false},
		{"L60a", "1Z", "lit", 0, 0.95, false},
		{"L60b", "1Z", "dim15", 0.15, 0.95, true},
		{"L60b", "1Z", "dim30", 0.3, 0.95, true},
		{"L60b", "1Z", "dim15", 0.15, 0.85, false},
		{"L60b", "1Z", "dim30", 0.3, 0.85, false},
		{"L60b", "1Z", "lit", 0, 0.95, false},
		{"L40a", "1Z", "dim30", 0.3, 0.90, true},
		{"L40a", "Z", "dim30", 0.3, 0.90, true},
		{"L40b", "1Z", "dim30", 0.3, 0.90, true},
		{"L40b", "Z", "dim30", 0.3, 0.90, true},
	} {
		o := fonts[c.font]
		bo := o
		if c.dim > 0 {
			bo.DimIndex, bo.DimLevel = len(c.big), c.dim
		}
		// The tenths at share of the height, its stroke, gaps and overlap
		// scaled the same, feet level with the big digits'.
		so := o
		so.H = int(math.Round(float64(o.H) * c.share))
		so.Stroke = max(2, int(float64(o.Stroke)*c.share+0.5))
		so.Gap = max(0, int(float64(o.Gap)*c.share+0.5))
		so.Overlap = int(math.Round(float64(o.Overlap) * c.share))
		a, b := render(c.big+".", bo), render("1", so)
		am, bm := max(2, o.H/5), max(2, so.H/5)
		img := image.NewRGBA(image.Rect(0, 0, a.Bounds().Dx()+b.Bounds().Dx()-bm, max(a.Bounds().Dy(), am+o.H+bm)))
		draw.Draw(img, img.Bounds(), image.NewUniform(a.RGBAAt(0, 0)), image.Point{}, draw.Src)
		draw.Draw(img, a.Bounds(), a, image.Point{}, draw.Src)
		draw.Draw(img, b.Bounds().Add(image.Pt(a.Bounds().Dx()-bm, am+o.H-(bm+so.H))), b, image.Point{}, draw.Src)
		got, words := decode(t, img)
		whole := strings.ReplaceAll(c.big, "Z", "7")
		where := fmt.Sprintf("%s %s.1, point %s, tenths at %.2f", c.font, whole, c.pt, c.share)
		switch {
		case got == whole+".1":
		case c.exact:
			t.Errorf("%s: read %q %v, want %s.1", where, got, words, whole)
		case got != whole+".?":
			t.Errorf("%s: read %q %v, want %s.1 or %s.?", where, got, words, whole, whole)
		}
	}
}

// TestSevenSegLoneBar checks loneBar and sizeRef on drawn bitmaps: a "1"
// upright and leaning, its two bars a gap apart, is one bar; a 7, a 4 and a
// 3 are not. A full-size "1" is judged against the row, as the full-size
// digits are; a smaller one, standing on the baseline with its top well
// under the row's, against its own height, as before, and so is a colon
// whose dots glowed into one blob half the row tall.
func TestSevenSegLoneBar(t *testing.T) {
	const w, h = 40, 40
	draw := func(rects ...image.Rectangle) (bitmap, blob) {
		m := bitmap{w: w, h: h, on: make([]bool, w*h)}
		b := blob{x0: w, y0: h, x1: -1, y1: -1}
		for _, r := range rects {
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					m.on[y*w+x] = true
					b.x0, b.y0, b.x1, b.y1 = min(b.x0, x), min(b.y0, y), max(b.x1, x), max(b.y1, y)
				}
			}
		}
		return m, b
	}
	// leaning draws a bar 4 px wide from row y0 to y1, its left edge at x
	// on row y1 and moving right by lean px a row going up.
	leaning := func(x, y0, y1 int, lean float64) []image.Rectangle {
		var rs []image.Rectangle
		for y := y0; y <= y1; y++ {
			x0 := x + int(lean*float64(y1-y)+0.5)
			rs = append(rs, image.Rect(x0, y, x0+4, y+1))
		}
		return rs
	}
	// The row's ink runs from row 4 to row 35 (inkTop 4, inkH 32), stroke 4
	// unless the case says otherwise.
	const inkTop, inkH = 4, 32
	cases := []struct {
		name   string
		rects  []image.Rectangle
		lone   bool
		full   bool // sizeRef is the row's height
		stroke int
	}{
		{"upright 1", []image.Rectangle{image.Rect(20, 9, 24, 19), image.Rect(20, 21, 24, 31)}, true, true, 0},
		{"leaning 1", append(leaning(17, 9, 19, 0.2), leaning(15, 21, 31, 0.2)...), true, true, 0},
		{"leaning 1, one piece", leaning(15, 9, 31, 0.25), true, true, 0},
		{"7", []image.Rectangle{image.Rect(10, 4, 20, 8), image.Rect(20, 9, 24, 19), image.Rect(20, 21, 24, 31)}, false, true, 0},
		{"4", []image.Rectangle{image.Rect(6, 9, 10, 19), image.Rect(20, 9, 24, 19), image.Rect(10, 19, 20, 21), image.Rect(20, 21, 24, 31)}, false, true, 0},
		{"3", []image.Rectangle{image.Rect(10, 4, 20, 8), image.Rect(20, 9, 24, 19), image.Rect(10, 18, 20, 22), image.Rect(20, 21, 24, 31), image.Rect(10, 32, 20, 36)}, false, true, 0},
		// A smaller 1 on the baseline, at two thirds of the row: its top
		// stands 10 px (2.5 strokes) under the row's.
		{"small 1", []image.Rectangle{image.Rect(20, 14, 24, 23), image.Rect(20, 25, 24, 34)}, true, false, 0},
		// A colon's dots, glowed into one blob, in a fat font: within a
		// stroke and a half of the row's top and foot, but half the row.
		{"colon blob", []image.Rectangle{image.Rect(20, 12, 25, 19), image.Rect(21, 19, 24, 21), image.Rect(20, 21, 25, 28)}, true, false, 7},
		// A speck of noise beside the bar, in its box: one odd row.
		{"1 and a speck", []image.Rectangle{image.Rect(20, 9, 24, 19), image.Rect(20, 21, 24, 31), image.Rect(27, 14, 28, 15)}, true, true, 0},
		// The bar's top rounded off to one pixel at its left edge: the
		// row under it is wider by more than the step.
		{"1 with a rounded top", []image.Rectangle{image.Rect(20, 9, 21, 10), image.Rect(20, 10, 25, 19), image.Rect(20, 21, 25, 31)}, true, true, 5},
		// Its upper bar tapers to a pixel over the gap, and noise breaks
		// the first row of the lower bar into specks: the row after them
		// is compared with that pixel, both ends of a bar (a third-place
		// 1 at 36 px under heavy noise, flattened: 2713 read 2773).
		{"1 tapering over its gap", []image.Rectangle{image.Rect(20, 8, 27, 17), image.Rect(23, 17, 24, 18), image.Rect(22, 22, 23, 23), image.Rect(24, 22, 25, 23), image.Rect(26, 22, 27, 23), image.Rect(21, 23, 30, 32)}, true, true, 6},
	}
	for _, c := range cases {
		stroke := c.stroke
		if stroke == 0 {
			stroke = 4
		}
		reach := stroke + max(1, stroke/5)
		m, b := draw(c.rects...)
		if got := loneBar(m, b, stroke); got != c.lone {
			t.Errorf("%s: loneBar %v, want %v", c.name, got, c.lone)
		}
		ref := sizeRef(m, b, inkTop, inkH, stroke, reach)
		if full := ref >= float64(inkH); full != c.full {
			t.Errorf("%s: sizeRef %.1f of a %d px row, want full %v", c.name, ref, inkH, c.full)
		}
	}
	// Not a lone bar, with the stroke the row measured: the side bars of a
	// small digit in a fat font, 7 px wide, and its top, middle and bottom
	// bars 11 px wide, the row's stroke (rows of a 27.3's tenths at 60 px,
	// 0.5 of the height, at the loose threshold: as a lone bar it read '?'
	// and the tight level's 271 won); and the dots a small 5's bars thin to
	// at a tight threshold, in one column (1.5 at 20 px).
	rows := func(rs ...[3]int) []image.Rectangle {
		var out []image.Rectangle
		for _, r := range rs {
			out = append(out, image.Rect(r[1], r[0], r[2]+1, r[0]+1))
		}
		return out
	}
	var fat [][3]int
	add := func(y0, y1, x0, x1 int) {
		for y := y0; y <= y1; y++ {
			fat = append(fat, [3]int{y, x0, x1})
		}
	}
	add(3, 3, 24, 28)
	add(4, 8, 23, 29)
	add(9, 9, 24, 34)
	add(10, 14, 29, 35)
	add(15, 15, 24, 34)
	add(16, 20, 23, 29)
	add(21, 21, 24, 34)
	add(22, 27, 29, 35)
	add(28, 28, 24, 34)
	add(29, 33, 23, 29)
	add(34, 34, 24, 28)
	dots := rows([3]int{2, 15, 15}, [3]int{3, 14, 16}, [3]int{4, 15, 15}, [3]int{6, 11, 11}, [3]int{7, 10, 12}, [3]int{8, 11, 11},
		[3]int{10, 15, 15}, [3]int{11, 14, 16}, [3]int{12, 15, 15}, [3]int{14, 19, 19}, [3]int{15, 18, 20}, [3]int{16, 18, 20}, [3]int{17, 19, 19},
		[3]int{19, 15, 15}, [3]int{20, 14, 16}, [3]int{21, 15, 15})
	// The leading 3 of 318139 drawn 22 px tall and blurred, at the loose
	// threshold: one run a row, each a pixel or two off the one above, but
	// swinging right and back left (the straight-line check); and a 7 as
	// small, its top bar blurred into its side bar a stroke at a time (the
	// two-stroke run).
	three := [][3]int{{7, 11, 14}, {8, 11, 15}, {9, 12, 16}, {10, 14, 17}, {11, 14, 18}, {12, 14, 18}, {13, 14, 18}, {14, 14, 17},
		{15, 12, 16}, {16, 11, 15}, {17, 11, 14}, {18, 12, 15}, {19, 14, 17}, {20, 14, 17}, {21, 14, 18}, {22, 14, 18}, {23, 14, 17},
		{24, 12, 16}, {25, 11, 15}, {26, 10, 14}, {27, 11, 13}}
	seven := [][3]int{{4, 10, 17}, {5, 12, 17}, {6, 14, 17}, {7, 15, 17}}
	for y := 8; y <= 25; y++ {
		seven = append(seven, [3]int{y, 15, 17})
	}
	// An upright 7 drawn 22 px tall and blurred (a drawn LCD's 498873),
	// at the tight threshold, the row's stroke measured 5: its top bar,
	// blurred into the side bar, is one run a row stepping along the bar,
	// but twice the bar's width (the width check). Read '?', it cost the
	// exact read.
	seven22 := [][3]int{{6, 11, 15}, {7, 10, 16}, {8, 10, 17}, {9, 11, 18}, {10, 13, 18}, {11, 14, 18}, {12, 15, 18}, {13, 15, 18},
		{14, 15, 18}, {15, 15, 18}, {16, 17, 17}, {18, 16, 17}, {19, 15, 18}, {20, 15, 18}, {21, 15, 18}, {22, 15, 18}, {23, 15, 18},
		{24, 16, 18}}
	for _, c := range []struct {
		name   string
		rects  []image.Rectangle
		stroke int
	}{
		{"small digit, fat font", rows(fat...), 11},
		{"a 5's dots", dots, 3},
		{"a small 3, blurred", rows(three...), 4},
		{"a small 7, blurred", rows(seven...), 2},
		{"an upright 7 at 22 px, blurred", rows(seven22...), 5},
	} {
		m, b := draw(c.rects...)
		if loneBar(m, b, c.stroke) {
			t.Errorf("%s: a lone bar, want not", c.name)
		}
	}
}
