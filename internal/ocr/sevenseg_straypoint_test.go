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

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/imgproc"
)

// A decimal point the display doesn't have must never be read. These are
// frames of a Logarex-style meter that shows six digits and no point,
// served as a camera serves them (JPEG, quality 92), read with two boxes a
// user drew round the digits. A level whose dark threshold joined the
// housing to the digits read junk, and the one "point" in it was a piece
// of a 5's own bottom bar, inside the 5's cell: withMissedPoint put it in,
// and 005103 read a confident 005.103 that a value watch published as
// 5.103. Each frame is read the way the runner reads it (Crop, Apply,
// RecognizeWords) and must read right or hold a '?', which a value watch
// skips.
//
// testdata/straypoint holds the band of each decoded frame round the
// boxes, losslessly, at straypointBand on a straypointW x straypointH
// frame: the test puts it back there and crops the frame as the runner
// does.
const straypointW, straypointH = 1280, 1244

var straypointBand = image.Pt(480, 168)

func TestSevenSegNoPointThatIsNotThere(t *testing.T) {
	boxes := map[string]config.Region{
		"tight": {X: 0.389, Y: 0.1415, W: 0.197, H: 0.058},
		"wide":  {X: 0.385, Y: 0.1415, W: 0.205, H: 0.058},
	}
	files, _ := filepath.Glob(filepath.Join("testdata", "straypoint", "*.png"))
	if len(files) == 0 {
		t.Fatal("no frames in testdata/straypoint")
	}
	for _, f := range files {
		want := strings.TrimSuffix(filepath.Base(f), ".png")
		want = want[strings.LastIndex(want, "-")+1:]
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		band, _, err := image.Decode(fh)
		fh.Close()
		if err != nil {
			t.Fatal(err)
		}
		frame := image.NewRGBA(image.Rect(0, 0, straypointW, straypointH))
		draw.Draw(frame, band.Bounds().Add(straypointBand), band, image.Point{}, draw.Src)
		for _, name := range []string{"tight", "wide"} {
			prepped := imgproc.Apply(imgproc.Crop(frame, boxes[name]), config.Preprocess{})
			text, words, err := NewSevenSeg().RecognizeWords(context.Background(), prepped)
			if err != nil {
				t.Fatal(err)
			}
			if text != want && !strings.Contains(text, "?") {
				t.Errorf("%s, %s box: read %q (%+v), want %s or a '?'", filepath.Base(f), name, text, words, want)
			}
		}
	}
}
