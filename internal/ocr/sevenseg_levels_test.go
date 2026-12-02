package ocr

import (
	"image"
	"image/draw"
	"os"
	"testing"
)

// Where two threshold levels count a different number of glyphs, pick weighs
// the readings before the scores (colonAsOne, breaksDigit): a score adds up
// glyph by glyph, so a reading with a glyph too many outscored the right
// one. The pictures are in testdata/levels (see the README there) and
// testdata/photos.

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	got, _ := decode(t, img)
	return got
}

// A clock's colon whose dots, at one level, were too big for a colon's and
// read as one "1" between them: the 1 added its confidence, the colon adds
// nothing, and 4:41 read 4141. Drawn clocks, 24 to 44 px, upright; times
// spelled with 1, 4 and 7, which have no bottom bar.
func TestSevenSegColonIsNoOne(t *testing.T) {
	for name, want := range map[string]string{
		"levels/clock-17.41-24px.png": "17:41",
		"levels/clock-14.41-28px.png": "14:41",
		"levels/clock-4.11-25px.png":  "4:11",
		"levels/clock-17.17-25px.png": "17:17",
		"levels/clock-4.41-29px.png":  "4:41",
		"levels/clock-14.11-38px.png": "14:11",
		"levels/clock-14.41-43px.png": "14:41",
		"levels/clock-4.41-44px.png":  "4:41",
		// A 1 drawn as two short bars a gap apart reads as a colon at
		// the loose level, which loses the point: the level that reads
		// the 1 reads the point too, so the two don't read the same but
		// for the colon, and the 1 stays.
		"levels/one-21.4-60px.png": "21.4",
		"levels/one-21.8-35px.png": "21.8",
		// No clock shows a decimal point: two small 1s after 0.7, each of
		// two short bars, read as a colon and a 1 (0.7:1).
		"levels/tenths-0.711-50px.png": "0.711",
	} {
		if got := readTestdata(t, name); got != want {
			t.Errorf("%s: read %q, want %q", name, got, want)
		}
	}
	// A small 1 whose bars stand far apart, in the sweeps' block font.
	o := renderOpts{H: 20, Stroke: 3, Gap: 1, Seed: 1}.withDotGap(0)
	if got, _ := decode(t, render("1.5", o)); got != "1.5" {
		t.Errorf("1.5 at 20 px: read %q", got)
	}
}

// A digit that one level breaks into pieces, each of them a "1" (its side
// bars) or a digit read below UnsureDigit, while the other level reads it
// whole and surely: the pieces outscored it (88 read 1313, 857 read 1111,
// a multimeter's 002.4 read 71.12.4).
func TestSevenSegDigitInPiecesStaysWhole(t *testing.T) {
	for name, want := range map[string]string{
		"levels/pieces-857-24px.png": "857",
		// The Fluke 87 photo's box (testdata/photos/README.md) resized so
		// its digits are about 24 px tall.
		"photos/mm-fluke87-0024-h32a.jpg": "002.4",
		"photos/mm-fluke87-0024-h32b.jpg": "002.4",
	} {
		if got := readTestdata(t, name); got != want {
			t.Errorf("%s: read %q, want %q", name, got, want)
		}
	}
	// V20's sweep: 44 px, stroke 6, leaning left 0.12, blurred, dark, noise 4.
	o := renderOpts{H: 44, Stroke: 6, Gap: 1, Shear: 0.12, Blur: 1, Dark: true, Noise: 4, Seed: 9125}
	for _, crop := range []float64{-1, 0.05} {
		if got, _ := decode(t, slantedCrop(render("88", o), crop)); got != "88" {
			t.Errorf("88 at 44 px, crop %.2f: read %q", crop, got)
		}
	}

	// Two digits close together are not one broken digit: at a loose
	// level a 1 runs into the digit after it, and the two read as one sure
	// digit there, but the tight level reads that digit whole.
	for name, want := range map[string]string{
		"levels/close-18.5-58px.png":     "18.5",
		"levels/close-18.5-34px-lcd.png": "18.5",
		// An LCD's unlit segments at 28%, under a shadow, at the loose
		// level: every digit an 8 there.
		"levels/ghost-874-43px.png": "874",
	} {
		if got := readTestdata(t, name); got != want {
			t.Errorf("%s: read %q, want %q", name, got, want)
		}
	}
}

// A degree sign straight over the smaller tenths of a thermometer (the
// Seiko wall clock's, its digits painted to other readings, see
// testdata/missed/README.md). Over a 1 the sign lit a 7's top bars and
// 21.1 read 21.7; over a 7 the sign and the digit, laid out as one narrow
// cell, read 1, and 25.7 read 25.1. Cut off a 1, and a '?' over anything
// else that doesn't read with the sign.
func TestSevenSegDegreeSignOverTheTenths(t *testing.T) {
	for name, want := range map[string]string{
		"missed/seiko-20.1-t1.png":         "20.1",
		"missed/seiko-21.1-t1.png":         "21.1",
		"missed/seiko-26.1-t1.png":         "26.1",
		"missed/seiko-21.1-dash-t1.png":    "21.1",
		"missed/seiko-21.1-dash-tight.png": "21.1",
		"missed/seiko-21.1-dash-pad.png":   "21.1",
	} {
		if got := readTestdata(t, name); got != want {
			t.Errorf("%s: read %q, want %q", name, got, want)
		}
	}
	if got := readTestdata(t, "missed/seiko-25.7-t1.png"); got != "25.7" && got != "25.?" {
		t.Errorf("seiko-25.7-t1.png: read %q, want 25.7 or 25.?", got)
	}

	// No ring, no sign: the tops of an 8 and a 6 cut off at their middle
	// at a loose level stand over the rest like a sign (two pieces, a gap
	// under them), and 386 read 311.
	if got := readTestdata(t, "levels/slant-386-49px.png"); got != "386" {
		t.Errorf("slant-386-49px.png: read %q, want 386", got)
	}
	// Small digits at 28 px: the pieces of a broken digit stood over the
	// rest of it like a sign, and 1:05 read 1:07, 88.8 read 138.8.
	for _, text := range []string{"88.8", "1:05"} {
		img := withNoise(shrinkTo(render(text, renderOpts{H: 200, Stroke: 36, Gap: 4, Seed: 30}), 200/28.0), 5, 28*7+2)
		// The box drawn loosely: two digit heights of room each side, one
		// above and below.
		box := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx()+4*28, img.Bounds().Dy()+2*28))
		draw.Draw(box, box.Bounds(), image.NewUniform(img.RGBAAt(0, 0)), image.Point{}, draw.Src)
		draw.Draw(box, img.Bounds().Add(image.Pt(2*28, 28)), img, image.Point{}, draw.Src)
		if got, _ := decode(t, box); got != text {
			t.Errorf("%s at 28 px: read %q", text, got)
		}
	}
}
