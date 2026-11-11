package ocr

import (
	"image"
	"strings"
	"testing"
)

// A digit the box cuts must end the reading in '?', never leave a shorter
// or a different number a watch would act on, and a whole digit the box
// only touches must still read.

// cutRight crops img at the right edge of its last digit, keeping share of
// that digit's ink width (or, with share 1, at the ink's very edge).
func cutRight(t *testing.T, img *image.RGBA, gap int, share float64) *image.RGBA {
	t.Helper()
	runs := inkRuns(img, gap)
	if len(runs) == 0 {
		t.Fatal("no ink")
	}
	x0, x1 := runs[len(runs)-1][0], runs[len(runs)-1][1]
	x := x0 + int(share*float64(x1-x0)+0.5)
	b := img.Bounds()
	return img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Min.X+x, b.Max.Y)).(*image.RGBA)
}

// cutLeft crops img at the left edge of its first digit, keeping share of
// that digit's ink width.
func cutLeft(t *testing.T, img *image.RGBA, gap int, share float64) *image.RGBA {
	t.Helper()
	runs := inkRuns(img, gap)
	if len(runs) == 0 {
		t.Fatal("no ink")
	}
	x0, x1 := runs[0][0], runs[0][1]
	x := x1 - int(share*float64(x1-x0)+0.5)
	b := img.Bounds()
	return img.SubImage(image.Rect(b.Min.X+x, b.Min.Y, b.Max.X, b.Max.Y)).(*image.RGBA)
}

// inkRuns: runs of columns holding ink, merging gaps up to gap columns.
func inkRuns(img *image.RGBA, gap int) [][2]int {
	bg := img.RGBAAt(img.Bounds().Min.X, img.Bounds().Min.Y)
	b := img.Bounds()
	var runs [][2]int
	in := false
	for x := 0; x < b.Dx(); x++ {
		lit := false
		for y := 0; y < b.Dy() && !lit; y++ {
			c := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
			d := int(c.R) - int(bg.R)
			lit = d > 60 || d < -60
		}
		switch {
		case lit && !in:
			if len(runs) > 0 && x-runs[len(runs)-1][1] <= gap {
				in = true
				continue
			}
			runs = append(runs, [2]int{x, x})
			in = true
		case !lit && in:
			runs[len(runs)-1][1] = x
			in = false
		}
	}
	if in {
		runs[len(runs)-1][1] = b.Dx()
	}
	return runs
}

var cutRenders = []struct {
	n string
	o renderOpts
}{
	{"led100", clean},
	{"lcd100", renderOpts{H: 100, Stroke: 12, Gap: 2, Seed: 1, Dark: true}},
	{"led40", renderOpts{H: 40, Stroke: 6, Gap: 1, Seed: 3}},
	{"lcd40", renderOpts{H: 40, Stroke: 6, Gap: 1, Seed: 3, Dark: true}},
	{"blur60", renderOpts{H: 60, Stroke: 9, Gap: 1, Seed: 4, Blur: 1, Noise: 4}},
	{"thin80", renderOpts{H: 80, Stroke: 7, Gap: 2, Seed: 5, Noise: 3}},
}

// A 0 after the point, cut down the middle by the box, leaves the bars a
// 1 is made of: 45.0 read a confident 45.1.
func TestSevenSegCutDigitAfterThePoint(t *testing.T) {
	for _, r := range cutRenders {
		full := render("45.0", r.o)
		for _, share := range []float64{0.2, 0.3, 0.4, 0.5} {
			img := cutRight(t, full, max(3, r.o.Gap+2), share)
			got, _ := decode(t, img)
			if !strings.Contains(got, "?") && got != "45.0" {
				t.Errorf("%s 45.0 cut to %.0f%% of the 0: read %q, want 45.0 or a '?'", r.n, 100*share, got)
			}
		}
	}
}

// What the box leaves of a bar it cuts across, a few pixels from its end
// and as tall as the stroke is thick, is a digit: 9087 read 908.
func TestSevenSegCutAcrossABar(t *testing.T) {
	for _, r := range cutRenders[:2] { // 100 px digits: 0.1 of the 7 is 4-5 px
		for _, text := range []string{"9087", "2047", "1234"} {
			img := cutRight(t, render(text, r.o), max(3, r.o.Gap+2), 0.1)
			got, _ := decode(t, img)
			if !strings.Contains(got, "?") {
				t.Errorf("%s %s cut to 10%% of the last digit: read %q, want a '?'", r.n, text, got)
			}
		}
	}
}

// On a small display with gaps between the bars, the two left bars of a
// 0, 6 or 7 the box cut down the middle pair like a colon's dots, and a
// colon after the last digit was dropped silently (2580 read 258) unless
// letters were on.
func TestSevenSegCutDigitIsNoColon(t *testing.T) {
	o := renderOpts{H: 30, Stroke: 6, Gap: 1, Seed: 6, Noise: 3, Dark: true}
	for _, text := range []string{"2580", "906", "9087", "4000"} {
		for _, share := range []float64{0.25, 0.3} { // 0.2 of a small 7 is a 2 px sliver
			img := cutRight(t, render(text, o), 3, share)
			for _, letters := range []bool{false, true} {
				got, _ := readWith(t, img, letters)
				if !strings.Contains(got, "?") {
					t.Errorf("small %s cut to %.0f%% (letters %v): read %q, want a '?'", text, 100*share, letters, got)
				}
			}
		}
	}
}

// Guards: a whole last digit the box only touches still reads, a 1 after
// the point among them; a clock's 1 right after its colon too.
func TestSevenSegWholeDigitOnTheEdgeReads(t *testing.T) {
	for _, r := range cutRenders {
		for _, text := range []string{"45.1", "45.0", "20.1", "9087", "12:01", "3.11"} {
			img := cutRight(t, render(text, r.o), max(3, r.o.Gap+2), 1)
			got, _ := decode(t, img)
			if got != text {
				t.Errorf("%s %s with the box on its last digit's edge: read %q", r.n, text, got)
			}
		}
	}
}

// Tenths drawn at under half the digits' height break into dot-sized bars
// that are no point, and the reading ended in the point: 25.4 read a
// confident 25. Marks left out a digit's width or less after a final
// point end the reading in '?'. Not every such tail leaves marks: at 0.45
// of a big render, and on a blurred noisy one, the small digit can vanish
// whole and the reading still ends short (a known limit).
func TestSevenSegReadingNeverEndsShortAfterThePoint(t *testing.T) {
	cases := []struct {
		o      renderOpts
		shares []float64
	}{
		{clean, []float64{0.5}},
		{renderOpts{H: 40, Stroke: 6, Gap: 1, Noise: 4, Seed: 5}, []float64{0.45, 0.5}},
	}
	for ci, c := range cases {
		for _, dark := range []bool{false, true} {
			o := c.o
			o.Dark = dark
			for _, tail := range [][2]string{{"25.", "4"}, {"20.", "1"}, {"10.", "1"}, {"99.", "9"}} {
				for _, share := range c.shares {
					img := smallTail(tail[0], tail[1], share, o)
					m := max(2, int(0.08*float64(img.Bounds().Dy())))
					for pi, crop := range []image.Image{img, padded(img, m)} {
						got, _ := decode(t, crop)
						if strings.HasSuffix(got, ".") {
							t.Errorf("render %d dark=%v %s%s tenths at %.2f (padded %v): read %q, a number that ended short", ci, dark, tail[0], tail[1], share, pi == 1, got)
						}
					}
				}
			}
		}
	}
}

// The agreement across thresholds (sureElsewhere) never lends a sure
// digit from a level that read the row with a digit more: with 5% of the
// first or last digit left in the box, one level dropped that sliver and
// read the 7 unsure, another read the sliver as a digit and the 7 surely,
// and the lent 7 made a confident 678 of 5678.
func TestSevenSegCutSliverLendsNoDigit(t *testing.T) {
	o := renderOpts{H: 60, Stroke: 9, Gap: 1, Seed: 4, Blur: 1, Noise: 4, Dark: true}
	for _, c := range []struct {
		text string
		left bool
	}{{"5678", true}, {"5678", false}, {"9087", true}} {
		full := render(c.text, o)
		img := cutRight(t, full, max(3, o.Gap+2), 0.05)
		if c.left {
			img = cutLeft(t, full, max(3, o.Gap+2), 0.05)
		}
		got, _ := decode(t, img)
		if !strings.Contains(got, "?") && got != c.text {
			t.Errorf("%s cut to 5%% (left %v): read %q, a number a watch would act on", c.text, c.left, got)
		}
	}
}

// Nor into a reading whose first digit is a 1 on the box's left edge:
// what the box left of a 0 or a 3 it cut reads as a 1, one level read the
// digit after the point unsure and another surely, and lending made a
// confident 1.07 of 0.07 and 11.7 of 31.7.
func TestSevenSegCutLeadingDigitLendsNoDigit(t *testing.T) {
	o := renderOpts{H: 50, Stroke: 7, Gap: 1, Blur: 1, Noise: 4, Seed: 104, Dark: true}
	for _, c := range []struct {
		text  string
		share float64
	}{{"0.07", 0.35}, {"31.7", 0.5}} {
		img := cutLeft(t, render(c.text, o), max(3, o.Gap+2), c.share)
		got, _ := decode(t, img)
		if !strings.Contains(got, "?") && got != c.text {
			t.Errorf("%s with its first digit cut to %.0f%%: read %q, a number a watch would act on", c.text, 100*c.share, got)
		}
	}
}
