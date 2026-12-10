package web

import (
	"image"
	"image/color"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
)

// segmentFrame draws text (digits only) as a lit seven-segment display
// 200 px tall and shrinks it the way a camera does, averaging the pixels
// each new pixel covers, so the digits come out h px tall, with a digit's
// height of dark ground all round.
func segmentFrame(text string, h int) *image.RGBA {
	const H, W, stroke, gap, spacing = 200, 110, 22, 4, 44
	segs := map[rune]string{'0': "abcdef", '1': "bc", '2': "abdeg", '3': "abcdg", '4': "bcfg",
		'5': "acdfg", '6': "acdefg", '7': "abc", '8': "abcdefg", '9': "abcdfg"}
	bw := len(text)*(W+spacing) - spacing + 2*H
	big := make([]bool, bw*3*H)
	fill := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				big[y*bw+x] = true
			}
		}
	}
	for i, ch := range text {
		x, y := H+i*(W+spacing), H
		mid := y + H/2 - stroke/2
		for _, s := range segs[ch] {
			switch s {
			case 'a':
				fill(x+gap, y, x+W-gap, y+stroke)
			case 'g':
				fill(x+gap, mid, x+W-gap, mid+stroke)
			case 'd':
				fill(x+gap, y+H-stroke, x+W-gap, y+H)
			case 'f':
				fill(x, y+gap, x+stroke, y+H/2-gap)
			case 'b':
				fill(x+W-stroke, y+gap, x+W, y+H/2-gap)
			case 'e':
				fill(x, y+H/2+gap, x+stroke, y+H-gap)
			case 'c':
				fill(x+W-stroke, y+H/2+gap, x+W, y+H-gap)
			}
		}
	}
	k := float64(H) / float64(h)
	w, ht := int(float64(bw)/k), int(float64(3*H)/k)
	out := image.NewRGBA(image.Rect(0, 0, w, ht))
	for y := range ht {
		for x := range w {
			var lit, n float64
			for yy := int(float64(y) * k); yy < int(float64(y+1)*k); yy++ {
				for xx := int(float64(x) * k); xx < int(float64(x+1)*k); xx++ {
					if big[yy*bw+xx] {
						lit++
					}
					n++
				}
			}
			v := uint8(20 + 215*lit/n)
			out.SetRGBA(x, y, color.RGBA{v, v / 3, v / 4, 255})
		}
	}
	return out
}

var testReadRe = regexp.MustCompile(`<span class="mono test-reading">[^
]*?</span></dd>`)

var smallNote = regexp.MustCompile(`The digits are about (\d+) px tall in this picture\. Under about 18 px a reading can be wrong, not only unsure\. Move the camera closer or use a larger snapshot\.`)

// A seven-segment Test of digits under 18 px tall says so, with their
// height in the camera's picture; at 30 px, or read by another engine, it
// says nothing of the kind.
func TestTestSaysWhenDigitsAreSmall(t *testing.T) {
	s, _ := newTestServerWith(t, ocr.Engines{Tesseract: fakeDetailed{}, SevenSeg: ocr.NewSevenSeg()})
	test := func(h int, engine, upscale string) (string, string) {
		t.Helper()
		frame := segmentFrame("305", h)
		s.NewSource = func(w config.Watch) (source.Source, error) { return &fakeSource{img: frame}, nil }
		form := url.Values{"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}, "ttype": {"ocr_match"}, "pattern": {"x"},
			"engine": {engine}, "pp_upscale": {upscale}}
		_, body := postForm(t, s.Handler(), "/watch/printer/test", form)
		m := smallNote.FindStringSubmatch(body)
		if m == nil {
			return body, ""
		}
		return body, m[1]
	}
	for _, c := range []struct {
		h       int
		upscale string
	}{{12, ""}, {12, "2"}, {16, "3"}} {
		body, got := test(c.h, "sevenseg", c.upscale)
		if !strings.Contains(body, "<dt>Read</dt>") {
			t.Fatalf("%d px: no reading; body:\n%s", c.h, body)
		}
		t.Logf("%d px, upscale %q: read %s, note says %s px", c.h, c.upscale, testReadRe.FindString(body), got)
		px, err := strconv.Atoi(got)
		if err != nil || math.Abs(float64(px-c.h)) > 2 {
			t.Errorf("%d px digits, upscale %q: note says %q px; body:\n%s", c.h, c.upscale, got, body)
		}
		if strings.Contains(body, "—") {
			t.Errorf("an em dash in the result")
		}
	}
	for _, c := range []struct {
		h       int
		engine  string
		upscale string
	}{{30, "sevenseg", ""}, {18, "sevenseg", ""}, {12, "tesseract", ""}} {
		if body, got := test(c.h, c.engine, c.upscale); got != "" || strings.Contains(body, "px tall") {
			t.Errorf("%d px digits read by %s: a small-digit note; body:\n%s", c.h, c.engine, body)
		}
	}
}

// smallDigits: under 18 px in the camera's picture, Upscale taken out.
func TestSmallDigits(t *testing.T) {
	for _, c := range []struct {
		h       float64
		upscale int
		want    int
	}{
		{0, 0, 0}, {12.4, 0, 12}, {17.4, 0, 17}, {17.5, 0, 0}, {18, 0, 0}, {30, 0, 0},
		{24, 2, 12}, {36, 2, 0}, {45, 3, 15}, {12, 1, 12},
	} {
		if got := smallDigits(c.h, config.Preprocess{Upscale: c.upscale}); got != c.want {
			t.Errorf("smallDigits(%v, upscale %d) = %d, want %d", c.h, c.upscale, got, c.want)
		}
	}
}

var smallBoxNote = regexp.MustCompile(`The box is only (\d+) px tall in this picture, so any digits in it are smaller than that\. Under about 18 px a reading can be wrong, not only unsure\. Move the camera closer or use a larger snapshot\.`)

// A seven-segment Test that reads no digit at all ('?') has no digit to
// measure, but a box under 18 px tall can only hold digits smaller than
// that, so it says so with the box's height. A '?' in a taller box, a
// reading with digits (which gets the digit note instead) and another
// engine get no such note.
func TestTestSaysWhenBoxIsSmall(t *testing.T) {
	s, _ := newTestServerWith(t, ocr.Engines{Tesseract: fakeDetailed{}, SevenSeg: ocr.NewSevenSeg()})
	const third = "0.3334"
	test := func(text string, h int, y, bh, engine, upscale string) (body, box, digits string) {
		t.Helper()
		frame := segmentFrame(text, h)
		s.NewSource = func(w config.Watch) (source.Source, error) { return &fakeSource{img: frame}, nil }
		form := url.Values{"x": {"0"}, "y": {y}, "w": {"1"}, "h": {bh}, "ttype": {"ocr_match"}, "pattern": {"x"},
			"engine": {engine}, "pp_upscale": {upscale}}
		_, body = postForm(t, s.Handler(), "/watch/printer/test", form)
		if !strings.Contains(body, "<dt>Read</dt>") {
			t.Fatalf("%s at %d px: no reading; body:\n%s", text, h, body)
		}
		if m := smallBoxNote.FindStringSubmatch(body); m != nil {
			box = m[1]
		}
		if m := smallNote.FindStringSubmatch(body); m != nil {
			digits = m[1]
		}
		return body, box, digits
	}
	// Digits 4 px tall: the box round them alone is 4 px (enlarged 3
	// times, still 4 px of the camera's picture); with their ground above
	// and below, 12 px. The decoder reads no digit in either.
	for _, c := range []struct {
		y, h, upscale, want string
	}{{third, third, "", "4"}, {third, third, "3", "4"}, {"0", "1", "", "12"}} {
		body, box, digits := test("2030", 4, c.y, c.h, "sevenseg", c.upscale)
		if !strings.Contains(body, "no digits read") {
			t.Fatalf("box %s+%s, upscale %q: read %s, want no digits", c.y, c.h, c.upscale, testReadRe.FindString(body))
		}
		if box != c.want || digits != "" {
			t.Errorf("box %s+%s, upscale %q: box note %q, digit note %q, want box %s px; body:\n%s", c.y, c.h, c.upscale, box, digits, c.want, body)
		}
		if strings.Contains(body, "\u2014") {
			t.Errorf("an em dash in the result")
		}
	}
	// A lone 1 reads '?' however tall: in a 20 px box, no note.
	if body, box, digits := test("1", 20, third, third, "sevenseg", ""); !strings.Contains(body, "no digits read") || box != "" || digits != "" {
		t.Errorf("'1' 20 px in a 20 px box: read %s, box note %q, digit note %q", testReadRe.FindString(body), box, digits)
	}
	// 88 at 5 px reads: the digit note, not the box note.
	if body, box, digits := test("88", 5, third, third, "sevenseg", ""); box != "" || digits == "" {
		t.Errorf("88 at 5 px: read %s, box note %q, digit note %q", testReadRe.FindString(body), box, digits)
	}
	// Another engine: nothing about size.
	if body, box, _ := test("2030", 4, third, third, "tesseract", ""); box != "" || strings.Contains(body, "px tall") {
		t.Errorf("tesseract: a size note; body:\n%s", body)
	}
}

// smallBox: only with no digit read, under 18 px of the camera's picture,
// Upscale taken out.
func TestSmallBox(t *testing.T) {
	for _, c := range []struct {
		h       float64
		boxH    int
		upscale int
		want    int
	}{
		{0, 0, 0, 0}, {0, 4, 0, 4}, {0, 17, 0, 17}, {0, 18, 0, 0}, {0, 40, 0, 0},
		{0, 12, 3, 4}, {0, 54, 3, 0}, {0, 51, 3, 17}, {0, 12, 1, 12},
		{5, 12, 0, 0}, {30, 12, 0, 0},
	} {
		if got := smallBox(c.h, c.boxH, config.Preprocess{Upscale: c.upscale}); got != c.want {
			t.Errorf("smallBox(%v, %d, upscale %d) = %d, want %d", c.h, c.boxH, c.upscale, got, c.want)
		}
	}
}
