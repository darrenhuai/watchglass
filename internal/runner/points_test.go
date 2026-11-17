package runner

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// wordsOCR is a seven-segment decoder that read 22?0 where it missed the
// point (its Word under the '?' is '.') and 2?.5 where it missed a digit.
type wordsOCR struct{ text string }

func (w wordsOCR) Recognize(ctx context.Context, img image.Image) (string, error) {
	return w.text, nil
}

func (w wordsOCR) RecognizeWords(ctx context.Context, img image.Image) (string, []ocr.Word, error) {
	words := map[string][]ocr.Word{
		"22?0": {{Text: "2", Conf: 90}, {Text: "2", Conf: 90}, {Text: ".", Conf: 30}, {Text: "0", Conf: 90}},
		"2?.5": {{Text: "2", Conf: 90}, {Text: "8", Conf: 30}, {Text: ".", Conf: 90}, {Text: "5", Conf: 90}},
	}[w.text]
	return w.text, words, nil
}

// The runner tells OnReading which '?' are a decimal point the decoder
// missed, so Live and the dashboard can title them as Test does.
func TestReadingCarriesMissedPoints(t *testing.T) {
	for _, c := range []struct{ text, points string }{
		{"22?0", "  . "},
		{"2?.5", ""},
	} {
		w := watchCfg(config.Trigger{Type: "numeric", Op: "gt", Threshold: 10, Confirm: 1})
		w.Engine = "sevenseg"
		r, err := New(w, &fakeSource{imgs: []image.Image{flat(10, 10, 128)}}, wordsOCR{c.text}, nil, nil, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		var got []trigger.Event
		r.OnReading = func(ev trigger.Event, _ image.Image, _ time.Time) { got = append(got, ev) }
		if _, err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Points != c.points || !got[0].Unsure {
			t.Errorf("%s: events %+v, want one unsure with Points %q", c.text, got, c.points)
		}
	}
}
