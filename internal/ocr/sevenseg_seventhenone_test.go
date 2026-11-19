package ocr

import (
	"context"
	"image"
	"image/draw"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A 1 right after a 7 is a full-size digit, not smaller tenths after a
// point the decoder missed. On a Logarex-style meter, whose segments stand
// apart, the 1 starts under the 7's top bar and the gap after it, and both
// end at the same foot, so missedPoints took the 1 for a smaller digit:
// 007100 read 007?100 and said a decimal point wasn't seen, on a meter
// with no point, for every reading while a 7 then a 1 showed. These crops
// are the recipe box of docs/recipes/meter-energy-dashboard.md on such
// frames, and each must read exactly what the display shows.
func TestSevenSegSevenThenOne(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "seventhenone", "*.png"))
	if len(files) == 0 {
		t.Fatal("no crops in testdata/seventhenone")
	}
	for _, f := range files {
		want := strings.TrimSuffix(filepath.Base(f), ".png")
		want = want[strings.LastIndex(want, "-")+1:]
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		img, _, err := image.Decode(fh)
		fh.Close()
		if err != nil {
			t.Fatal(err)
		}
		got, words, err := NewSevenSeg().RecognizeWords(context.Background(), img)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: read %q (missed points %q), want %s", filepath.Base(f), got, MissedPoints(got, words), want)
		}
	}
}

// A real 7.1 whose tenths 1 is drawn smaller, with its point dim or not
// lit, must not read a confident 71: the 1 is told from a full-size one by
// where its two bars break, not by how far under the 7's top it starts,
// which is the same for a full-size 1 on a meter whose segments stand
// apart and for a 1 a fifth smaller. Where the 1 is read, the point must
// be read too or stand as a '?'. (Where the decoder loses the small 1
// altogether, 27.1 reads 27 on some of these; that is not this rule's.)
func TestSevenSegSmallOneAfterSeven(t *testing.T) {
	fonts := map[string]renderOpts{
		"clean": clean,
		"h40":   {H: 40, Stroke: 6, Gap: 1, Seed: 3},
		"h60b":  {H: 60, Stroke: 9, Gap: 1, Seed: 4, Blur: 1},
		"slant": {H: 60, Stroke: 8, Gap: 2, Seed: 9, Shear: 0.12},
	}
	for name, f := range fonts {
		for _, dark := range []bool{false, true} {
			for _, big := range []string{"17", "27", "77", "107"} {
				for _, dim := range []bool{false, true} {
					for _, share := range []float64{0.7, 0.75, 0.8, 0.85} {
						o, text := f, big
						o.Dark = dark
						if dim {
							text += "."
							o.DimIndex, o.DimLevel = len(big), 0.3
						}
						got, _ := decode(t, scaledTail(text, "1", share, o))
						if got == big+"1" {
							t.Errorf("%s dark=%v %s then a 1 at %.2f, point dim=%v: read %q, want %s.1 or a '?' for the point", name, dark, big, share, dim, got, big)
						}
					}
				}
			}
		}
	}
}

// scaledTail draws big, then small at share of its height, its stroke and
// its segments' gaps scaled the same way, the two feet level, as a display
// with smaller tenths draws them (smallTail leaves the gaps full-size).
func scaledTail(big, small string, share float64, o renderOpts) *image.RGBA {
	a := render(big, o)
	so := o
	so.H = int(float64(o.H) * share)
	so.Stroke = max(2, int(float64(o.Stroke)*share+0.5))
	so.Gap = max(0, int(float64(o.Gap)*share+0.5))
	b := render(small, so)
	am, bm := max(2, o.H/5), max(2, so.H/5)
	img := image.NewRGBA(image.Rect(0, 0, a.Bounds().Dx()+b.Bounds().Dx()-bm, a.Bounds().Dy()))
	draw.Draw(img, img.Bounds(), image.NewUniform(a.RGBAAt(0, 0)), image.Point{}, draw.Src)
	draw.Draw(img, a.Bounds(), a, image.Point{}, draw.Src)
	draw.Draw(img, b.Bounds().Add(image.Pt(a.Bounds().Dx()-bm, am+o.H-(bm+so.H))), b, image.Point{}, draw.Src)
	return img
}
