package supervisor

import (
	"context"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
)

// The registry's sample says which '?' is a decimal point the decoder
// missed (state.Sample.Points), so Live and the dashboard can say so: the
// real decoder reads this 9.99, whose point runs into the 9 before it, as
// 9?99 with a '.' Word under the '?'.
func TestSampleCarriesMissedPoints(t *testing.T) {
	f, err := os.Open("../ocr/testdata/missed/drawn-9.99-s36.png")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	reg := state.New(5)
	s := New(nil, reg, ocr.Engines{}, func(string, ...any) {})
	s.NewSource = func(w config.Watch) (source.Source, error) { return &fakeSource{img: img}, nil }
	w := testWatch("meter")
	w.Interval = config.Duration(30 * time.Millisecond)
	w.Engine = "sevenseg"
	w.Trigger = config.Trigger{Type: "numeric", Op: "gt", Threshold: 25, Confirm: 1}
	if err := s.Start(context.Background(), w); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.StopAll()
	waitForSample(t, reg, "meter")
	latest, _ := reg.Latest("meter")
	if latest.Reading != "9?99" || latest.Points != " .  " || !latest.Unsure {
		t.Errorf("sample %q points %q unsure %v, want 9?99 with \" .  \" and unsure", latest.Reading, latest.Points, latest.Unsure)
	}
}
