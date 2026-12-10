package ocr

import (
	"context"
	"image"
	_ "image/png"
	"os"
	"slices"
	"strings"
	"testing"
)

// Displays read off a camera's compressed sub-stream or from far away,
// where the point is a pixel or two, a tenths digit a blur and a 1 leans
// into its point. The crops in testdata/missed (see the README there) are
// each the box a watch read them through. Each must read right, or hold a
// '?': never the shortened or pointless number a watch would act on.
func TestSevenSegMissedPointsAndDigits(t *testing.T) {
	for _, c := range []struct {
		file  string
		want  string   // the display
		never []string // what each read before (or would read without the rule)
		exact bool     // must read want itself
	}{
		// H.264 keyframes of an alarm clock's thermometer, the tenths
		// smaller, the point a dot no threshold kept: 220 for 22.0.
		{"tfa-28-f014.png", "22.0", []string{"220"}, false},
		{"tfa-32-f018.png", "22.0", []string{"220"}, false},
		// The tenths themselves lost at the level that read: 22 for 22.0.
		{"tfa-32-f069.png", "22.0", []string{"22"}, false},
		// A thermostat's small tenths blurred into one blob that is no
		// digit: 23 for 23.5.
		{"hand-28-f001.png", "23.5", []string{"23"}, false},
		{"hand-32-f001.png", "23.5", []string{"23"}, false},
		// An odometer's last two digits, pale and set apart, left two
		// slivers at the threshold that read the rest: 1056 for 105616.
		{"odo-28-f005.png", "105616", []string{"1056"}, false},
		{"odo-32-f003.png", "105616", []string{"1056"}, false},
		// A wall clock's thermometer shrunk to digits 28-33 px tall: the
		// point ran into the 8 and the small 8 joined the number (288).
		{"seiko-288-s24bl.png", "28.8", []string{"288"}, false},
		{"seiko-288-s26bl.png", "28.8", []string{"288"}, false},
		{"seiko-288-s28lz.png", "28.8", []string{"288"}, false},
		{"seiko-288-s30lz.png", "28.8", []string{"288"}, true},
		// Its 8 painted into a 1 and shrunk: the 1's top leans out over its
		// point to within a sliver of the next digit's lower bars, which
		// made the three one '?' cell (2?).
		{"seiko-21.0-s33.png", "21.0", []string{"2?"}, true},
		{"seiko-21.2-s33.png", "21.2", []string{"2?"}, true},
		{"seiko-21.6-s33.png", "21.6", []string{"2?"}, true},
		{"seiko-21.8-s33.png", "21.8", []string{"2?"}, true},
		{"seiko-21.9-s33.png", "21.9", []string{"2?"}, true},
		// A drawn meter whose point touches its 1: 00452?.
		{"obis-004521.8.png", "004521.8", []string{"00452?"}, true},
		{"temp-11.0.png", "11.0", []string{"1?"}, true},
		// T1 photos shrunk to 29-33%: the tight threshold that read the
		// big digits lost the small tenths (22 for 22.3), or ran the
		// tenths 0 into the °C over it (22 for 22.0); the loose one read
		// a cell there.
		{"hama-s33bc.png", "22.3", []string{"22"}, false},
		{"tfa-s29bx.png", "22.0", []string{"22"}, false},
		{"tfa-s31bc.png", "22.0", []string{"22"}, false},
		// A line of the odometer's window under the digits, on the box's
		// bottom edge, taken for a point the box cut: 105.616.
		{"odo-32-f046.png", "105616", []string{"105.616"}, false},
		// At 25 px tall the small 2's foot sits a pixel under the 1's:
		// 212 for 21.2.
		{"seiko-21.2-s22lz.png", "21.2", []string{"212"}, false},
		// At 22% the small tenths 1 stood closer to the big 1 than the 1
		// to the 2 before it, the space before a 1 being half a digit:
		// 21 for 21.1. The tenths 6 ran into the 1 at the loose level,
		// which read the two a 6 at 11: 26 for 21.6.
		{"seiko-21.1-s22bl.png", "21.1", []string{"21"}, false},
		{"seiko-21.6-s22bl.png", "21.6", []string{"26"}, false},
		// The odometer's 16 on a keyframe with the right of the display
		// 35 grey levels paler: nothing of it at the threshold that read
		// the rest, 1056 for 105616.
		{"odo-32-f041.png", "105616", []string{"1056"}, false},
		// Its last 6 run into the window's rim at the box's edge: 8.
		{"odo-28-f103.png", "105616", []string{"105618"}, false},
		{"odo-28-f110.png", "105616", []string{"105618"}, false},
		// The thermometer's small 0 under its °C read as a 6 at 33 and a
		// 7 at 11, where the other level read '?'.
		{"tfa-28-f062.png", "22.0", []string{"22.6"}, false},
		{"tfa-32-f085.png", "22.0", []string{"22.7"}, false},
		// Drawn displays shrunk until the point ran into the foot of the
		// digit before it: the point kept the two digits apart and went
		// with the first of them, which left a number with no point.
		{"drawn-9.99-s36.png", "9.99", []string{"999"}, false},
		{"drawn-0.5-s36.png", "0.5", []string{"05"}, false},
		{"drawn-neg0.5-s36.png", "-0.5", []string{"-05"}, false},
		{"drawn-neg9.9-s28.png", "-9.9", []string{"-99"}, false},
	} {
		f, err := os.Open("testdata/missed/" + c.file)
		if err != nil {
			t.Fatal(err)
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		got, words, _ := NewSevenSeg().RecognizeWords(context.Background(), img)
		for _, n := range c.never {
			if got == n {
				t.Errorf("%s: read %q, the reading it used to give", c.file, got)
			}
		}
		switch {
		case got == c.want:
		case c.exact:
			t.Errorf("%s: read %q (%+v), want %q", c.file, got, words, c.want)
		case !strings.Contains(got, "?"):
			t.Errorf("%s: read %q (%+v), want %q or a reading with a '?'", c.file, got, words, c.want)
		}
	}
}

// A doubtful point (missedPoints) reads '?' in the text, keeps its '.' in
// the Word and counts as an unsure digit, so an ocr_match pattern written
// to catch a '?' doesn't catch it; the point another threshold saw takes its
// place.
func TestSevenSegDoubtfulPoint(t *testing.T) {
	// Each glyph stands in a cell 8 columns wide round its centre.
	g := func(ch byte, x float64) glyph { return glyph{ch: ch, conf: 100, x: x, x0: int(x) - 4, x1: int(x) + 4} }
	doubt := glyph{ch: '.', conf: unsureConf, doubt: true, x: 20}
	cur := reading{glyphs: []glyph{g('2', 10), doubt, g('0', 30)}, score: 200 - doubtCost}
	text, words := cur.text()
	if text != "2?0" || words[1].Text != "." || !HasUnsureDigit(text, words) {
		t.Fatalf("doubtful point: text %q words %+v, want 2?0 with the point's Word and an unsure digit", text, words)
	}
	if readClean(cur) || spelled(cur) != "2?0" {
		t.Errorf("a reading with a doubtful point is not clean, and spells its '?'")
	}
	seen := reading{glyphs: []glyph{g('2', 10), g('.', 21), g('0', 30)}}
	got := withMissedPoint(cur, []reading{seen})
	if text, _ := got.text(); text != "2.0" {
		t.Fatalf("with the point another level saw: %q, want 2.0", text)
	}
	if got.glyphs[1].doubt || got.glyphs[1].conf > missedPointConf || got.score != 200 {
		t.Errorf("the point that took its place: %+v, score %v; want a point at most missedPointConf, the score back", got.glyphs[1], got.score)
	}
	// A level showing a colon, or no point, leaves the doubt as it is.
	for _, lv := range []reading{
		{glyphs: []glyph{g('2', 10), g(':', 21), g('0', 30)}},
		{glyphs: []glyph{g('2', 10), g('0', 30)}},
	} {
		if text, _ := withMissedPoint(cur, []reading{lv}).text(); text != "2?0" {
			t.Errorf("level %+v: %q, want 2?0", lv.glyphs, text)
		}
	}
}

// missedPoints on glyphs laid out by hand: a smaller digit right after a
// full-size one, or a last digit standing apart, gets a doubtful point; a
// clock's seconds after a colon, a row of even digits and a last digit the
// box cut don't.
func TestSevenSegMissedPointsRules(t *testing.T) {
	// A 7 at columns 25 to 44, rows 0 to 37, 4 px bars: its top bar, and
	// its right-hand bars either broken at rows 18 to 20 or running on.
	sevenApart := []image.Rectangle{image.Rect(25, 0, 45, 4), image.Rect(41, 0, 45, 18), image.Rect(41, 21, 45, 38)}
	sevenJoined := []image.Rectangle{image.Rect(25, 0, 45, 4), image.Rect(41, 0, 45, 38)}
	// A 7 and a 1 at columns 58 to 61, from row top to its foot at 37,
	// its bars broken at rows b0 to b1-1.
	sevenAndOne := func(seven []image.Rectangle, top, b0, b1 int) []image.Rectangle {
		return append(slices.Clone(seven), image.Rect(58, top, 62, b0), image.Rect(58, b1, 62, 38))
	}
	d := func(ch byte, x0, y0, x1, y1 int) glyph {
		return glyph{ch: ch, conf: 100, x0: x0, x1: x1 - 1, x: float64(x0+x1) / 2, ink: image.Rect(x0, y0, x1, y1)}
	}
	text := func(r reading) string { s, _ := r.text(); return s }
	for _, c := range []struct {
		name string
		r    reading
		w    int
		want string
		// joined: where clusterBars kept two digits apart through a
		// point run into the first one's foot.
		joined []int
		// lit: the bitmap's ink, where a rule looks at it (a 7's bars).
		lit []image.Rectangle
	}{
		{"small tenths after a full digit", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('2', 25, 0, 45, 40), d('0', 52, 18, 62, 40)}}, 70, "22?0", nil, nil},
		{"small tenths after a point", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('2', 25, 0, 45, 40), d('.', 46, 36, 49, 40), d('0', 52, 18, 62, 40)}}, 70, "22.0", nil, nil},
		{"a clock's small seconds", reading{glyphs: []glyph{d('1', 0, 0, 20, 40), d(':', 22, 10, 25, 30), d('2', 27, 0, 47, 40), d('3', 52, 18, 62, 40)}}, 70, "1:23", nil, nil},
		{"even digits", reading{glyphs: []glyph{d('1', 0, 0, 20, 40), d('2', 25, 0, 45, 40), d('3', 50, 0, 70, 40)}}, 80, "123", nil, nil},
		{"last digit apart", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('0', 25, 0, 45, 40), d('0', 50, 0, 70, 40), d('2', 85, 0, 105, 40)}}, 120, "200?2", nil, nil},
		{"last digit apart on the box's edge", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('0', 25, 0, 45, 40), d('0', 50, 0, 70, 40), d('2', 85, 0, 105, 40)}}, 105, "2002", nil, nil},
		{"last digit apart on a clock", reading{glyphs: []glyph{d('1', 0, 0, 20, 40), d(':', 22, 10, 25, 30), d('2', 27, 0, 47, 40), d('3', 52, 0, 72, 40), d('4', 87, 0, 107, 40)}}, 120, "1:234", nil, nil},
		// A 7 and a 1 have no bottom bar, so their feet are level. Where
		// the segments stand apart, a full-size 1 starts under the 7's top
		// bar and the gap after it, two strokes under, and its two bars
		// break at the rows the 7's right-hand bars do: no smaller digit.
		// A smaller 1 breaks lower, and so does a 1 standing lower still.
		// Where the 7's right-hand bar runs unbroken, nothing says the 1
		// is full-size, and two strokes under is a smaller one.
		{"a full-size 1 after a 7", reading{glyphs: []glyph{d('0', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 8, 62, 38)}}, 70, "071", nil, sevenAndOne(sevenApart, 8, 18, 21)},
		{"small tenths 1 after a 7", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 20, 62, 38)}}, 70, "27?1", nil, sevenAndOne(sevenApart, 20, 28, 30)},
		{"a full-size 1 breaking a pixel higher", reading{glyphs: []glyph{d('0', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 8, 62, 38)}}, 70, "071", nil, sevenAndOne(sevenApart, 8, 17, 20)},
		{"a 1 breaking a pixel under the 7's", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 9, 62, 38)}}, 70, "27?1", nil, sevenAndOne(sevenApart, 9, 19, 22)},
		{"a 1 smaller by a fifth after a 7", reading{glyphs: []glyph{d('2', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 14, 62, 38)}}, 70, "27?1", nil, sevenAndOne(sevenApart, 14, 23, 25)},
		{"a 1 after a 7 whose right-hand bar runs on", reading{glyphs: []glyph{d('0', 0, 0, 20, 40), d('7', 25, 0, 45, 38), d('1', 58, 8, 62, 38)}}, 70, "07?1", nil, sevenAndOne(sevenJoined, 8, 18, 21)},
		{"a point run into a digit's foot", reading{glyphs: []glyph{d('9', 0, 0, 23, 40), d('9', 25, 0, 45, 40), d('9', 50, 0, 70, 40)}}, 80, "9?99", []int{25}, nil},
		{"a point run into a digit's foot, found", reading{glyphs: []glyph{d('9', 0, 0, 20, 40), d('.', 21, 36, 24, 40), d('9', 25, 0, 45, 40), d('9', 50, 0, 70, 40)}}, 80, "9.99", []int{25}, nil},
	} {
		r := c.r
		r.glyphs = append([]glyph(nil), r.glyphs...)
		m := bitmap{w: c.w, h: 40, on: make([]bool, c.w*40)}
		for _, b := range c.lit {
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					m.on[y*m.w+x] = true
				}
			}
		}
		missedPoints(&r, m, 4, c.joined)
		if got := text(r); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
