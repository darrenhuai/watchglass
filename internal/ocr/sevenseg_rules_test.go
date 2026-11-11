package ocr

import (
	"image"
	"image/draw"
	"math"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/imgproc"
)

// Rules that take a wrong number away from a watch: a ghost bar under
// uneven light, a clean reading the light fooled, two points side by
// side, a decimal comma, an L's foot, and a digit sure at one threshold
// and unsure at another. The photos are crops in testdata/photos (see
// the README there).

var (
	pumpCommaBox = photoBox{file: "pump-hu-liter.jpg", box: image.Rect(16, 16, 176, 59)}
	fluke87Box   = photoBox{file: "mm-fluke87-0024.jpg", box: image.Rect(16, 16, 361, 170)}
	fluke70Box   = photoBox{file: "mm-fluke70-0L.jpg", box: image.Rect(24, 24, 126, 158), pp: config.Preprocess{Rotate: 90}}
)

// An LCD's 23.5 under a light falloff to a fifth across the glass, with
// its unlit segments at 0.3: evened out, the loose threshold lit one
// ghost bar of the 5 and read a confident 23.9, which scored higher than
// the tight threshold's 23.5. A digit with the sure digit's bars and more
// is the sure digit with a ghost (supersetGhost).
func TestSevenSegFalloffGhostIsNoNine(t *testing.T) {
	for seed := int64(11); seed <= 12; seed++ {
		o := renderOpts{H: 60, Stroke: 8, Gap: 1, Dark: true, Ghost: 0.3, Noise: 6, Blur: 1, Seed: seed}
		img := lightField(render("23.5", o), func(x, y float64) float64 { return 1 - 0.8*x })
		got, _ := decode(t, img)
		if got != "23.5" {
			t.Errorf("seed %d: read %q, want 23.5", seed, got)
		}
	}
}

// The superset rule stands only on digits 18 px tall or more: on a 16 px
// clock, read enlarged and flattened, one threshold saw the colon's dots
// and the other didn't, and a sure 8:08 read 8?08.
func TestSevenSegSmallClockKeepsItsColon(t *testing.T) {
	const h = 16
	img := withNoise(shrinkTo(render("8:08", renderOpts{H: 200, Stroke: 18, Gap: 4, Dark: true, Seed: h * 5}), 200/float64(h)), 4, h*13)
	if got, _ := decode(t, padded(img, h/5)); got != "8:08" {
		t.Errorf("8:08 at %d px in a tight box: read %q", h, got)
	}
}

// Under a light falloff to a fifth, the crop as it is read cleanly and
// wrongly: the dark end's 5 lit a ghost bar (45 read 49) and the point
// of 0.39 was lost (039). Read flattened, those places read otherwise,
// and the clean reading is doubted: a '?', never a number a watch would
// take.
func TestSevenSegUnevenCleanReadIsDoubted(t *testing.T) {
	for _, want := range []string{"45", "0.39"} {
		for seed := int64(11); seed <= 12; seed++ {
			o := renderOpts{H: 60, Stroke: 8, Gap: 1, Dark: true, Noise: 6, Blur: 1, Seed: seed}
			img := lightField(render(want, o), func(x, y float64) float64 { return 1 - 0.8*x })
			got, _ := decode(t, img)
			if got != want && !strings.Contains(got, "?") {
				t.Errorf("%s seed %d: read %q, a wrong number a watch would act on", want, seed, got)
			}
		}
	}
}

// The doubt is for dark digits only. On a light-on-dark display the
// strips' light is the lit bars, and an LED's clean reading with its
// right end dimmed still reads as it did. So do small LED digits, whose
// strips differ only by how many bars are lit in each: doubted, and
// flattened, 2.10 read 2??10, and loosely boxed 62.3 lost its point and
// read a confident 623.
func TestSevenSegUnevenDoubtLeavesLEDs(t *testing.T) {
	for _, want := range []string{"1234", "852", "68.1"} {
		o := renderOpts{H: 60, Stroke: 8, Gap: 1, Noise: 6, Blur: 1, Seed: 11}
		img := lightField(render(want, o), func(x, y float64) float64 { return 1 - 0.4*x })
		if got, _ := decode(t, img); got != want {
			t.Errorf("LED %s dimmed to 0.6: read %q", want, got)
		}
	}
	for _, c := range []struct {
		want          string
		h, stroke, si int
		loose         bool
	}{
		{"2.10", 16, 36, 2, false},
		{"2.10", 16, 24, 1, false},
		{"62.3", 12, 16, 0, true},
		{"0.07", 12, 16, 0, true},
	} {
		o := renderOpts{H: 200, Stroke: c.stroke, Gap: 4, Seed: int64(c.h + c.si)}
		img := withNoise(shrinkTo(render(c.want, o), 200/float64(c.h)), 5, int64(c.h*7+c.si))
		if c.loose {
			b := img.Bounds()
			p := image.NewRGBA(image.Rect(0, 0, b.Dx()+4*c.h, b.Dy()+2*c.h))
			draw.Draw(p, p.Bounds(), image.NewUniform(img.RGBAAt(0, 0)), image.Point{}, draw.Src)
			draw.Draw(p, b.Add(image.Pt(2*c.h, c.h)), img, b.Min, draw.Src)
			img = p
		}
		if got, _ := decode(t, img); got != c.want {
			t.Errorf("LED %s %d px tall (loose %v): read %q", c.want, c.h, c.loose, got)
		}
	}
}

// No display draws two points side by side. 9:39 through Binarize 192
// read 9..39: the colon's upper dot ran into the 3 and a speck under the
// row read as a second point. The pair reads '?'.
func TestSevenSegTwoPointsSideBySide(t *testing.T) {
	r := reading{glyphs: []glyph{
		{ch: '9', conf: 100, x: 10, ink: image.Rect(0, 0, 20, 40)},
		{ch: '.', conf: 100, x: 25, ink: image.Rect(23, 36, 27, 40)},
		{ch: '.', conf: 100, x: 30, ink: image.Rect(28, 42, 32, 46)},
		{ch: '3', conf: 100, x: 45, ink: image.Rect(35, 0, 55, 40)},
		{ch: '9', conf: 100, x: 70, ink: image.Rect(60, 0, 80, 40)},
	}}
	twoPoints(&r)
	if got := spelled(r); got != "9?39" {
		t.Errorf("9..39 read %q, want 9?39", got)
	}
	// A point between digits is left alone.
	r = reading{glyphs: []glyph{{ch: '1', conf: 100, x: 10}, {ch: '.', conf: 100, x: 20}, {ch: '5', conf: 100, x: 30}}}
	twoPoints(&r)
	if got := spelled(r); got != "1.5" {
		t.Errorf("1.5 read %q", got)
	}
}

// A decimal comma, a point with a tail under the row, through Binarize 64,
// 96 and 128 on a fuel pump's LCD (0000,00 litres): the comma was taller
// than a point, fell to the bars and out, and 0000,00 read a confident
// 000000. It reads as a point.
func TestSevenSegDecimalCommaPhoto(t *testing.T) {
	for _, level := range []int{64, 96, 128} {
		if got := pumpCommaBox.with(config.Preprocess{Threshold: level}).read(t); got != "0000.00" {
			t.Errorf("Binarize %d: read %q, want 0000.00", level, got)
		}
	}
	if got := pumpCommaBox.read(t); got != "0000.00" {
		t.Errorf("no preprocessing: read %q, want 0000.00", got)
	}
}

// withComma draws a tail under every point of a render: a stroke of the
// point's width, going down and left from its foot, tail times the
// point's height long, in the ink's colour. A point is a run of columns
// a dot wide lit on the baseline and dark a dot above it, judged on each
// pixel's brightest channel (a red LED's green is dark when lit).
func withComma(img *image.RGBA, o renderOpts, tail float64) *image.RGBA {
	b := img.Bounds()
	lum := func(x, y int) int {
		c := img.RGBAAt(x, y)
		return max(int(c.R), int(c.G), int(c.B))
	}
	ink := image.Point{}
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if o.Dark && lum(x, y) < lum(ink.X, ink.Y) || !o.Dark && lum(x, y) > lum(ink.X, ink.Y) {
				ink = image.Pt(x, y)
			}
		}
	}
	il, col := lum(ink.X, ink.Y), img.RGBAAt(ink.X, ink.Y)
	on := func(x, y int) bool {
		if o.Dark {
			return lum(x, y) < il+40
		}
		return lum(x, y) > il-40
	}
	dot := max(2, int(math.Round(0.12*float64(o.H))))
	margin := max(2, o.H/5)
	base := margin + o.H
	var cols []int
	for x := 0; x < b.Dx(); x++ {
		if on(x, base-2) && !on(x, base-dot-2) && !on(x, margin+o.H/2) {
			cols = append(cols, x)
		}
	}
	for i := 0; i < len(cols); {
		j := i
		for j+1 < len(cols) && cols[j+1] == cols[j]+1 {
			j++
		}
		if w := cols[j] - cols[i] + 1; w <= dot+2 && w >= dot-2 {
			for k := 0; k < int(tail*float64(dot)); k++ {
				x0 := cols[i] + w/2 - k/3 - max(1, w/3)
				draw.Draw(img, image.Rect(x0, base+k, x0+max(2, w*2/3), base+k+1), image.NewUniform(col), image.Point{}, draw.Src)
			}
		}
		i = j + 1
	}
	return img
}

// A drawn comma on 30 to 60 px LCD and LED digits keeps its point: 12.5
// never reads 125. It did on the 40 px LCD with a tail 1.5 times the
// point (the comma fell to the bars), and on the 45 px one with a tail
// twice the point (the tail, slanting, left the box round the comma half
// empty, which no point is).
func TestSevenSegDecimalCommaKeepsThePoint(t *testing.T) {
	for _, v := range []struct {
		n string
		o renderOpts
	}{
		{"lcd60", renderOpts{H: 60, Stroke: 8, Gap: 1, Dark: true, Noise: 3, Seed: 31}},
		{"lcd45", renderOpts{H: 45, Stroke: 6, Gap: 1, Dark: true, Noise: 4, Blur: 1, Seed: 42}},
		{"lcd40", renderOpts{H: 40, Stroke: 5, Gap: 1, Dark: true, Noise: 3, Seed: 32}},
		{"lcd30", renderOpts{H: 30, Stroke: 4, Gap: 1, Dark: true, Noise: 3, Seed: 33}},
		{"led60", renderOpts{H: 60, Stroke: 8, Gap: 1, Noise: 3, Seed: 34}},
		{"led45", renderOpts{H: 45, Stroke: 6, Gap: 1, Noise: 4, Blur: 1, Seed: 45}},
		{"led30", renderOpts{H: 30, Stroke: 4, Gap: 1, Noise: 3, Seed: 44}},
	} {
		for _, text := range []string{"12.5", "3.14", "0.39", "48.0"} {
			for _, tail := range []float64{0.6, 1, 1.5, 2} {
				got, _ := decode(t, withComma(render(text, v.o), v.o, tail))
				if got != text {
					t.Errorf("%s %s with a comma tail %.1f: read %q", v.n, text, tail, got)
				}
			}
		}
	}
}

// A digit's own lower bar is no comma. On a noisy dark render of -2.4,
// its 4 smaller (0.55 to 0.75 of the row), the 2's lower bars came apart
// and the foot of the row measured on the bigger pieces stood at its
// middle bar: its lower left bar read as a comma, and -2.4 read -?.4 or,
// enlarged, a confident -2.
func TestSevenSegLowerBarIsNoComma(t *testing.T) {
	o := renderOpts{H: 45, Stroke: 5, Gap: 1, Noise: 7, Blur: 1, Seed: 24, Dark: true}
	for _, share := range []float64{0.55, 0.7, 0.75} {
		img := smallTail("-2.", "4", share, o)
		m := max(2, int(0.12*float64(img.Bounds().Dy())))
		pad := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx()+2*m, img.Bounds().Dy()+2*m))
		draw.Draw(pad, pad.Bounds(), image.NewUniform(img.RGBAAt(0, 0)), image.Point{}, draw.Src)
		draw.Draw(pad, img.Bounds().Add(image.Pt(m, m)), img, image.Point{}, draw.Src)
		if got, _ := decode(t, pad); got != "-2.4" {
			t.Errorf("-2.4 with the 4 at %.2f of the row: read %q", share, got)
		}
	}
}

// A multimeter's .0L (overload) on its side, rotated upright, with the
// letter table on: the L's foot, cut off from its side bars by the gap
// between segments, is as square as a decimal point, and it read ?0?.
// The left-hand bars with a point hard against their foot read L. With
// the letter table off it is never a number.
func TestSevenSegShortFootedL(t *testing.T) {
	img := loadPhoto(t, fluke70Box.file)
	crop := imgproc.Apply(imgproc.Crop(img, region(img, fluke70Box.box)), fluke70Box.pp)
	if got, _ := readWith(t, crop, true); got != "?0L" && got != ".0L" {
		t.Errorf("letters on: read %q, want ?0L or .0L", got)
	}
	if got, _ := readWith(t, crop, false); !strings.Contains(got, "?") {
		t.Errorf("letters off: read %q, a number for an overload", got)
	}
}

// A 1 with its decimal point close or touching is no L, letters on or
// off: its bars read as a whole 1, not as a digit's left-hand bars alone.
func TestSevenSegOneWithClosePointIsNoL(t *testing.T) {
	for _, text := range []string{"1.0", "21.5", "-1.5", "0.1"} {
		for gap := 0; gap <= 3; gap++ {
			o := renderOpts{H: 60, Stroke: 9, Gap: 1, Seed: 7, Dark: true}.withDotGap(gap)
			for _, letters := range []bool{false, true} {
				if got, _ := readWith(t, render(text, o), letters); hasLetter(got) {
					t.Errorf("%s, point %d px away, letters %v: read %q", text, gap, letters, got)
				}
			}
		}
	}
}

// A multimeter's 002.4 under glare: the 4 read at 11 at the threshold
// that won and at 100 at the other, which spelled the same row. The
// sure read lends its confidence (sureElsewhere) and 002.? reads 002.4.
func TestSevenSegSureAtAnotherLevel(t *testing.T) {
	if got := fluke87Box.read(t); got != "002.4" {
		t.Errorf("read %q, want 002.4", got)
	}
}

// Not on an LED: glow at the loose level lights bars that are not there
// as surely as the tight level lights the ones that are. Lent across
// levels on LEDs, 10.0 with its unlit segments at 0.4 read 10.8, and
// 907.6 dimmed to a fifth across the glass read 907. Two rules keep these
// off a watch, the dark-digits check and the same-row check (sameDigits);
// either alone does on these renders, so the test fails only with both
// taken out.
func TestSevenSegAgreementLeavesLEDs(t *testing.T) {
	for _, c := range []struct {
		want string
		img  *image.RGBA
	}{
		{"10.0", render("10.0", renderOpts{H: 60, Stroke: 8, Gap: 1, Ghost: 0.4, Noise: 5, Blur: 1, Seed: 60})},
		{"907.6", lightField(render("907.6", renderOpts{H: 60, Stroke: 8, Gap: 1, Ghost: 0.3, Noise: 6, Blur: 1, Seed: 12}), func(x, y float64) float64 { return 1 - 0.8*x })},
	} {
		if got, _ := decode(t, c.img); got != c.want && !strings.Contains(got, "?") {
			t.Errorf("LED %s: read %q, a number a watch would act on", c.want, got)
		}
	}
}
