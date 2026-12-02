package ocr

import (
	"fmt"
	"image"
	"image/draw"
	"strings"
	"testing"
)

// Slanted displays and the decimal point another threshold level saw
// (withMissedPoint). Each level is read in its own de-sheared columns, and
// when the first level read showed no lean the others are measured on their
// own, so the level that saw the point and the reading it goes into can be
// read at different leans. The gap check must compare them in the same
// columns: a slanted 4.7 whose point touches the 4's foot read a confident
// 47, its point thrown away as if it stood inside the 4.

// slantedCrop is the render cut to its ink with a margin of f times the
// ink's height round it, as a box drawn tight round the display would be.
// A negative f keeps the whole render.
func slantedCrop(img *image.RGBA, f float64) image.Image {
	if f < 0 {
		return img
	}
	bg := img.RGBAAt(0, 0)
	b := img.Bounds()
	r, first := image.Rectangle{}, true
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if absInt(int(img.RGBAAt(x, y).R)-int(bg.R)) > 40 {
				p := image.Rect(x, y, x+1, y+1)
				if first {
					r, first = p, false
				} else {
					r = r.Union(p)
				}
			}
		}
	}
	d := int(f * float64(r.Dy()))
	r = image.Rect(r.Min.X-d, r.Min.Y-d, r.Max.X+d, r.Max.Y+d).Intersect(img.Bounds())
	o := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(o, o.Bounds(), img, r.Min, draw.Src)
	return o
}

// slanted is a slanted LED render with blur, the point placed as given
// (renderOpts.Shear: a positive lean leans left).
func slanted(h, stroke int, lean, noise float64, seed int64) renderOpts {
	return renderOpts{H: h, Stroke: stroke, Gap: 1, Shear: lean, Blur: 1, Noise: noise, Seed: seed}
}

type slantCase struct {
	text string
	o    renderOpts
	crop float64 // slantedCrop's margin
}

func TestSevenSegSlantedPointKept(t *testing.T) {
	// The point touches its digit's foot. Each read without the point
	// before the gap check compared the two in the same columns.
	cases := []slantCase{
		{"4.7", slanted(30, 4, 0.18, 0, 48), -1},
		{"9.6", slanted(30, 4, 0.12, 4, 30120), -1},
		{"4.7", slanted(30, 4, 0.15, 0, 30150), -1},
		{"4.7", slanted(30, 4, 0.15, 0, 30150), 0.05},
		{"5.0", slanted(36, 5, 0.15, 0, 36150), -1},
		{"4.7", slanted(30, 4, 0.18, 0, 30180), -1},
		{"4.7", slanted(30, 4, 0.15, 4, 1614), 0.05},
		{"4.7", slanted(30, 4, 0.22, 0, 1661), -1},
		{"9.6", slanted(44, 6, 0.18, 4, 2982), -1},
		{"7.9", slanted(28, 4, 0.15, 0, 12533), -1},
		{"7.9", slanted(28, 4, 0.15, 4, 12534), 0.05},
		{"7.9", slanted(36, 5, 0.12, 0, 12845), -1},
		{"7.9", slanted(36, 5, 0.18, 0, 12893), 0.05},
		{"7.9", slanted(36, 5, 0.22, 0, 12917), -1},
		{"7.9", slanted(44, 6, 0.15, 4, 13038), -1},
		// Leaning the other way with a big point. The reading that won
		// was read upright, so its cells are as wide as the slant, and the
		// point, judged against them, stood inside the 3's (read 1234).
		{"123.4", bigPoint(slanted(24, 3, -0.15, 0, 83073)), -1},
		{"123.4", bigPoint(slanted(24, 3, -0.15, 0, 83073)), 0.20},
	}
	for _, c := range cases {
		got, words := decode(t, slantedCrop(render(c.text, c.o.withDotGap(0)), c.crop))
		if got != c.text {
			t.Errorf("%s H%d lean %.2f noise %.0f seed %d crop %.2f, point touching its digit: read %q %v, want %s",
				c.text, c.o.H, c.o.Shear, c.o.Noise, c.o.Seed, c.crop, got, words, c.text)
		}
	}
}

// bigPoint is o with a point a fifth of the digit's height.
func bigPoint(o renderOpts) renderOpts { o.Dot = o.H / 5; return o }

// TestSevenSegSlantedPointKnownLimits holds slanted reads the gap check gets
// wrong, so a change that fixes one shows, and one that makes it worse
// fails. Each reads its known number, the right one, or a '?'.
//
//   - 47, the 4's right-hand bar broken by jitter: at a level read upright a
//     piece of it, at the bar's foot, stands alone like a point. In the
//     columns of the reading that won (read at a lean) it stands 18% of the
//     4's cell inside it, within the 20% leeway. Where the reading had the
//     lean and the level read upright, real points run into their digit
//     stood up to 19% inside the cell and pieces like this one from 18%,
//     so no line between the two holds.
//   - 4.7 and 27.0 with noise, at or near the smallest digits the decoder
//     reads, the point run into its digit: no level shows it apart from the
//     digit, and the only point any level offers is a piece of a digit, in
//     its cell. v0.1.12 read the 4.7 right and the 27.0 as ?4.?, by taking
//     those pieces; taking them is what read 005103 as 005.103.
func TestSevenSegSlantedPointKnownLimits(t *testing.T) {
	jitter := slanted(30, 4, 0.18, 0, 78395)
	jitter.Jitter = 1
	lcd := slanted(20, 3, 0.15, 4, 20150)
	lcd.Dark = true
	cases := []struct {
		slantCase
		known string
	}{
		{slantCase{"47", jitter, 0.05}, "4.7"},
		{slantCase{"47", jitter, 0.20}, "4.7"},
		{slantCase{"4.7", slanted(30, 4, 0.15, 4, 30150).withDotGap(0), 0.05}, "47"},
		{slantCase{"27.0", lcd.withDotGap(0), 0.05}, "270"},
	}
	for _, c := range cases {
		got, _ := decode(t, slantedCrop(render(c.text, c.o), c.crop))
		switch {
		case got == c.text || strings.Contains(got, "?"):
			t.Logf("%s H%d seed %d crop %.2f: read %q, no longer the known %q: take it out of the known limits", c.text, c.o.H, c.o.Seed, c.crop, got, c.known)
		case got != c.known:
			t.Errorf("%s H%d seed %d crop %.2f: read %q, want %s, a '?', or the known %q", c.text, c.o.H, c.o.Seed, c.crop, got, c.text, c.known)
		}
	}
}

func TestSevenSegSlantedNoPointAdded(t *testing.T) {
	// No point on the display. At one level a piece of a digit stands
	// alone like a point, in the digit's own cell once it is put in the
	// reading's columns; compared in the columns of the level that saw it,
	// it stood in the gap, and a check that skipped the gap when the two
	// levels' leans differed read 50 as 5.0.
	cases := []slantCase{
		{"50", slanted(24, 3, 0.15, 0, 6261), -1},
		{"50", slanted(24, 3, 0.15, 0, 6262), 0.05},
		{"50", slanted(24, 3, 0.15, 4, 6263), -1},
		{"50", slanted(28, 4, 0.15, 0, 6381), -1},
		{"50", slanted(28, 4, 0.15, 0, 6382), 0.05},
		{"123", slanted(28, 4, 0.12, 4, 8159), -1},
		{"123", slanted(28, 4, 0.12, 4, 8159), 0.05},
		{"270", slanted(28, 4, 0.22, 0, 9429), -1},
		{"270", slanted(28, 4, 0.22, 0, 9430), 0.05},
	}
	for _, c := range cases {
		got, words := decode(t, slantedCrop(render(c.text, c.o), c.crop))
		if got != c.text {
			t.Errorf("%s H%d lean %.2f noise %.0f seed %d crop %.2f, no point on the display: read %q %v, want %s",
				c.text, c.o.H, c.o.Shear, c.o.Noise, c.o.Seed, c.crop, got, words, c.text)
		}
	}
}

// TestSevenSegSlantedNoPointSweep reads slanted displays with no point,
// 1,200 reads of each of 11 numbers, and looks for readings with a point
// and no '?' in them. Some come from noise or a 1's foot at the level that
// won and were there before the gap check learnt the leans
// (straySweepKnown, by seed and crop); the gap check must add none, not
// even in place of one that went away.
func TestSevenSegSlantedNoPointSweep(t *testing.T) {
	if testing.Short() {
		t.Skip("13,200 reads")
	}
	type size struct{ h, stroke int }
	sizes := []size{{24, 3}, {28, 4}, {30, 4}, {36, 5}, {44, 6}}
	for i, text := range []string{"47", "96", "50", "79", "15", "123", "88", "270", "2713", "404", "61"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			known := map[string]bool{}
			for _, k := range strings.Fields(straySweepKnown[text]) {
				known[k] = true
			}
			var stray []string
			seen := 0
			n := 600 * i // each number has 600 renders; the seeds run on across them
			for _, sz := range sizes {
				for _, lean := range []float64{0.1, 0.12, 0.15, 0.18, 0.22} {
					for _, blur := range []int{0, 1} {
						for _, dark := range []bool{false, true} {
							for _, noise := range []float64{0, 4, 8} {
								for range 2 {
									n++
									o := renderOpts{H: sz.h, Stroke: sz.stroke, Gap: 1, Shear: lean, Blur: blur, Noise: noise, Dark: dark, Seed: int64(5000 + n)}
									img := render(text, o)
									for _, crop := range []float64{-1, 0.05} {
										got, _ := decode(t, slantedCrop(img, crop))
										if !strings.Contains(got, ".") || strings.Contains(got, "?") {
											continue
										}
										if known[fmt.Sprintf("%d/%g", o.Seed, crop)] {
											seen++
											continue
										}
										stray = append(stray, fmt.Sprintf("%q at H%d lean %.2f blur %d dark %v noise %.0f seed %d crop %.2f", got, sz.h, lean, blur, dark, noise, o.Seed, crop))
									}
								}
							}
						}
					}
				}
			}
			if len(stray) > 0 {
				t.Errorf("%d readings with a point the display doesn't have, not among the known ones:\n%s", len(stray), strings.Join(stray, "\n"))
			}
			if seen < len(known) {
				t.Logf("%d of the %d known stray points are gone: take them out of straySweepKnown", len(known)-seen, len(known))
			}
		})
	}
}

// straySweepKnown is TestSevenSegSlantedNoPointSweep's reads of each number
// that came with a point and no '?' when the gap check learnt the leans, as
// seed/crop. That change left every one of them as it was (the same 121 as
// before it); a check that skipped the gap on differing leans added 15 (50,
// 123 and 270). Reading a slanted "1" as a "1" (sizeRef, loneBar) took out
// three (123 8017/-1, 61 11237 at both crops) and put in five: 15 read 1.5
// (7611/-1, 7612/-1) and 61 read 6.1 (11183/-1, 11423 at both crops), where
// the "1" read 7 or '?' before. The point is a piece of the 6's lower right
// bar, or a speck at the 1's foot, that another threshold level or the
// enlarged crop shows apart; v0.1.12 read the three 61s the same.
var straySweepKnown = map[string]string{
	"47":   "5041/0.05 5053/-1 5065/0.05 5066/-1 5066/0.05 5112/-1 5112/0.05 5113/-1 5137/-1 5137/0.05 5141/-1 5141/0.05 5143/-1 5159/0.05 5161/0.05 5162/-1 5166/-1 5168/0.05 5173/-1 5183/-1 5189/-1 5189/0.05 5191/0.05 5192/-1 5279/0.05 5282/0.05 5341/0.05 5360/-1 5360/0.05 5456/-1 5456/0.05 5479/0.05",
	"50":   "6221/0.05 6536/-1 6536/0.05 6552/-1",
	"79":   "6815/0.05 6817/0.05 6839/-1 6846/-1 6871/0.05 6943/-1",
	"15":   "7416/-1 7416/0.05 7417/-1 7439/-1 7439/0.05 7512/-1 7537/0.05 7538/-1 7597/-1 7609/0.05 7611/-1 7612/-1 7631/-1 7639/0.05 7657/0.05 7681/0.05",
	"123":  "8264/-1 8402/0.05",
	"88":   "8906/-1",
	"270":  "9552/-1 9650/0.05",
	"2713": "10037/-1 10202/-1",
	"404":  "10416/-1 10416/0.05 10418/0.05 10424/0.05 10445/-1 10454/0.05 10477/0.05 10536/0.05 10537/-1 10537/0.05 10538/-1 10538/0.05 10544/0.05 10567/0.05 10583/-1 10585/-1 10585/0.05 10610/0.05 10616/-1 10616/0.05 10637/-1 10655/0.05",
	"61":   "11016/-1 11017/-1 11017/0.05 11040/-1 11040/0.05 11042/-1 11042/0.05 11070/-1 11070/0.05 11163/-1 11163/0.05 11164/-1 11164/0.05 11165/-1 11165/0.05 11166/0.05 11183/-1 11213/-1 11213/0.05 11216/0.05 11229/-1 11229/0.05 11230/-1 11230/0.05 11232/-1 11232/0.05 11235/-1 11235/0.05 11236/-1 11236/0.05 11258/-1 11258/0.05 11264/0.05 11282/-1 11423/-1 11423/0.05",
}

func TestSevenSegMissedPointLean(t *testing.T) {
	// cur was read de-sheared at lean -0.3 in a 40-row crop: the 4's cell
	// is columns 15-36, the 7's 41-62. A level read upright saw a point;
	// its p.x is in the crop's own columns, where the gap check's limits
	// (31.8 and 45.2) are not. These are an italic 4.7's numbers.
	cell := func(ch byte, x0, x1 int) glyph {
		return glyph{ch: ch, conf: 100, x0: x0, x1: x1, x: float64(x0+x1) / 2}
	}
	cur := reading{glyphs: []glyph{cell('4', 15, 36), cell('7', 41, 62)}, lean: -0.3, cropH: 40}
	point := func(ink image.Rectangle) glyph {
		p := cell('.', ink.Min.X, ink.Max.X-1)
		p.ink = ink
		return p
	}
	text := func(r reading) string {
		var b strings.Builder
		for _, gl := range r.glyphs {
			b.WriteByte(gl.ch)
		}
		return b.String()
	}
	cases := []struct {
		name  string
		level reading
		want  string
	}{
		// At the foot (rows 32-35) the reading's columns are 2 to the
		// right of the crop's: x 31 is 33, past the 4's 31.8.
		{"a point at the 4's foot", reading{glyphs: []glyph{point(image.Rect(29, 32, 34, 36))}}, "4.7"},
		// Near the top (rows 4-6) they are 11 to the right: x 37, in the
		// gap in the crop's columns, is 48, inside the 7's cell.
		{"a piece of the 7 near the top", reading{glyphs: []glyph{point(image.Rect(36, 4, 39, 7))}}, "47"},
		// Read at cur's own lean, p.x is already in cur's columns.
		{"same lean, in the gap", reading{glyphs: []glyph{cell('.', 37, 39)}, lean: -0.3}, "4.7"},
		{"same lean, inside the 4", reading{glyphs: []glyph{cell('.', 29, 31)}, lean: -0.3}, "47"},
	}
	for _, c := range cases {
		got := withMissedPoint(cur, []reading{c.level})
		if text(got) != c.want {
			t.Errorf("%s: got %q, want %q", c.name, text(got), c.want)
			continue
		}
		for _, gl := range got.glyphs {
			if gl.ch == '.' && (gl.x <= float64(cur.glyphs[0].x1)-0.2*21 || gl.x >= float64(cur.glyphs[1].x0)+0.2*21) {
				t.Errorf("%s: the point went in at column %.1f, not in the reading's gap", c.name, gl.x)
			}
		}
	}
}

func TestSevenSegMissedPointUprightCells(t *testing.T) {
	// cur was read upright in a 64-row crop of a display leaning the
	// other way: its 3's cell, columns 87-116, is as wide as the slant. A
	// level read at lean 0.17 saw the point at its column 118.5, where the
	// 3's ink, put in its columns, ends at 117. These are the
	// numbers of a 123.4 leaning right, with a big point run into the 3's
	// foot.
	g := func(ch byte, x0, x1 int, ink image.Rectangle) glyph {
		return glyph{ch: ch, conf: 100, x0: x0, x1: x1, x: float64(x0+x1) / 2, ink: ink}
	}
	cur := reading{glyphs: []glyph{
		g('3', 87, 116, image.Rect(87, 7, 117, 57)),
		g('4', 129, 156, image.Rect(129, 15, 157, 49)),
	}, cropH: 64}
	text := func(r reading) string {
		var b strings.Builder
		for _, gl := range r.glyphs {
			b.WriteByte(gl.ch)
		}
		return b.String()
	}
	cases := []struct {
		name  string
		point glyph
		want  string
	}{
		// In the crop's own columns its centre, 110, stood inside the 3's
		// cell, past the 20% leeway (110.2), and 123.4 read 1234.
		{"the point at the 3's foot", g('.', 116, 121, image.Rect(107, 49, 114, 55)), "3.4"},
		// 108 in the level's columns: inside the 3's ink there (96-117).
		{"a piece of the 3", g('.', 106, 110, image.Rect(97, 49, 104, 55)), "34"},
	}
	for _, c := range cases {
		got := withMissedPoint(cur, []reading{{glyphs: []glyph{c.point}, lean: 0.17, cropH: 64}})
		if text(got) != c.want {
			t.Errorf("%s: got %q, want %q", c.name, text(got), c.want)
		}
	}
}

func TestSevenSegInkColumns(t *testing.T) {
	// A glyph read at lean s and put back in the crop (toCrop) comes out
	// in the same columns.
	for _, s := range []float64{-0.3, -0.12, 0, 0.17, 0.3} {
		for _, box := range []image.Rectangle{image.Rect(30, 4, 50, 36), image.Rect(80, 20, 83, 39), image.Rect(60, 0, 68, 40)} {
			r := reading{glyphs: []glyph{{ch: '8', ink: box}}}
			r.toCrop(s, 200, 40)
			x0, x1 := inkColumns(r.glyphs[0].ink, s, 40)
			if x0 != float64(box.Min.X) || x1 != float64(box.Max.X-1) {
				t.Errorf("lean %.2f, %v read back as %v: columns %.0f-%.0f, want %d-%d", s, box, r.glyphs[0].ink, x0, x1, box.Min.X, box.Max.X-1)
			}
		}
	}
}
