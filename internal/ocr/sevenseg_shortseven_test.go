package ocr

import (
	"context"
	"image"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A 7 must never vanish from a reading. These crops are the recipe box of
// docs/recipes/meter-energy-dashboard.md on frames made from the photo
// docs/recipes/samples/meter-logarex.jpg is cut from (testdata/shortseven
// says how): the box's top edge takes in a
// sliver of the housing, and one digit is half lit (or, in faint7, the
// 7's top bar is short), so the reading as it is has a '?' and the
// flattened read is consulted. There, the housing strip took a 7's top bar
// with it, dropEdgeStrips erased both, and a confident shorter number won
// (377541 read 37541). Each must read right or hold a '?'.
func TestSevenSegNoSevenDropped(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "shortseven", "*.png"))
	if len(files) == 0 {
		t.Fatal("no crops in testdata/shortseven")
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
		got, err := NewSevenSeg().Recognize(context.Background(), img)
		if err != nil {
			t.Fatal(err)
		}
		if got != want && !strings.Contains(got, "?") {
			t.Errorf("%s: read %q, want %s or a '?'", filepath.Base(f), got, want)
		}
	}
}
