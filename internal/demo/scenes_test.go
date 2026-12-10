package demo_test

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/demo"
	"github.com/darrenhuai/watchglass/internal/imgproc"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

func TestScenesAndNames(t *testing.T) {
	if got, want := demo.Names(), "demo:printer, demo:sevenseg, demo:meter or demo:boiler"; got != want {
		t.Errorf("Names() = %q, want %q", got, want)
	}
	for _, s := range []string{demo.Printer, demo.SevenSeg, demo.Meter, demo.Boiler} {
		if !demo.Valid(s) {
			t.Errorf("%s should be a scene", s)
		}
		if _, err := demo.NewSource(s); err != nil {
			t.Errorf("NewSource(%q): %v", s, err)
		}
		if _, err := config.SourceKind(demo.Prefix + s); err != nil {
			t.Errorf("%s%s should be a valid source: %v", demo.Prefix, s, err)
		}
	}
	if _, err := demo.Frames(demo.Meter); err == nil {
		t.Error("the meter is drawn, not a loop of frames")
	}
	if _, err := demo.FramePNG(demo.Meter, 0); err == nil {
		t.Error("the meter has no numbered frames")
	}
}

// The meter only climbs: 0.1 kWh every MeterStep from 4821.3, and it
// stops at 99999.9 rather than roll over.
func TestMeterTenthsOnlyClimbs(t *testing.T) {
	cases := []struct {
		at   time.Duration
		want int
	}{
		{-time.Hour, 48213}, {0, 48213}, {3999 * time.Millisecond, 48213}, {4 * time.Second, 48214},
		{10 * time.Minute, 48213 + 150}, {24 * time.Hour, 48213 + 21600}, {365 * 24 * time.Hour, 999999},
	}
	for _, c := range cases {
		if got := demo.MeterTenths(c.at); got != c.want {
			t.Errorf("MeterTenths(%v) = %d, want %d", c.at, got, c.want)
		}
	}
	last := 0
	for at := time.Duration(0); at < 2*time.Hour; at += 1700 * time.Millisecond {
		n := demo.MeterTenths(at)
		if n < last || n > last+1 && last != 0 {
			t.Fatalf("MeterTenths(%v) = %d after %d", at, n, last)
		}
		last = n
	}
	for tenths, want := range map[int]string{48213: "04821.3", 0: "00000.0", 999999: "99999.9", 123456: "12345.6"} {
		if got := demo.MeterText(tenths); got != want {
			t.Errorf("MeterText(%d) = %q, want %q", tenths, got, want)
		}
	}
	if _, err := demo.MeterFrame(-1); err == nil {
		t.Error("a negative reading should be refused")
	}
	if _, err := demo.MeterFrame(1_000_000); err == nil {
		t.Error("a seven-digit reading should be refused")
	}
}

// meterReadings is every reading the tests put through the decoder: each
// digit in every place (000000 to 999999 by 111111), the first ten
// minutes and a few carries.
func meterReadings() []int {
	var out []int
	for d := 0; d <= 9; d++ {
		out = append(out, d*111111)
	}
	for n := demo.MeterStart; n <= demo.MeterStart+150; n++ {
		out = append(out, n)
	}
	return append(out, 48299, 48300, 49999, 50000, 99999, 100000, 102345, 567890)
}

// read is what a watch's decoder makes of a frame: its region cropped,
// its preprocess applied, the built-in decoder with the watch's Letters.
func read(t *testing.T, w config.Watch, img image.Image) (string, []ocr.Word) {
	t.Helper()
	text, words, err := ocr.NewSevenSeg().WithLetters(w.Letters).RecognizeWords(context.Background(), imgproc.Apply(imgproc.Crop(img, w.Region), w.Preprocess))
	if err != nil {
		t.Fatal(err)
	}
	return text, words
}

func sure(words []ocr.Word) error {
	for _, w := range words {
		if w.Conf < 100 {
			return fmt.Errorf("%q at %.0f%%", w.Text, w.Conf)
		}
	}
	return nil
}

// Every frame of the seven-segment scenes reads exactly, every glyph at
// 100%, with the built-in decoder at the demo watch's settings (default
// settings, plus Letters on demo-boiler). The scale is checked the same
// way in TestSevenSegHeldFrameIsTheOnlyOneAboveThreshold.
func TestEveryDemoFrameReadsAtFullConfidence(t *testing.T) {
	ws := loadDemoConfig(t, true)
	meter := ws["demo-meter"]
	if meter.Engine != "sevenseg" || meter.Letters || meter.Preprocess != (config.Preprocess{}) {
		t.Fatalf("demo-meter should use the decoder at its defaults: %+v", meter)
	}
	for _, n := range meterReadings() {
		img, err := demo.MeterFrame(n)
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 640 || b.Dy() != 240 {
			t.Fatalf("meter frame is %v, want 640x240", b)
		}
		text, words := read(t, meter, img)
		if want := demo.MeterText(n); text != want {
			t.Errorf("meter showing %s reads %q", want, text)
		}
		if err := sure(words); err != nil {
			t.Errorf("meter showing %s: %v", demo.MeterText(n), err)
		}
	}

	boiler := ws["demo-boiler"]
	if boiler.Engine != "sevenseg" || !boiler.Letters || boiler.Preprocess != (config.Preprocess{}) {
		t.Fatalf("demo-boiler should use the decoder with letters on and nothing else: %+v", boiler)
	}
	frames, err := demo.Frames(demo.Boiler)
	if err != nil || len(frames) != 6 {
		t.Fatalf("boiler: %d frames, err %v", len(frames), err)
	}
	for i, want := range []string{"52", "55", "58", "61", "63", "E4"} {
		text, words := read(t, boiler, frames[i])
		if text != want {
			t.Errorf("boiler frame %d reads %q, want %q", i, text, want)
		}
		if err := sure(words); err != nil {
			t.Errorf("boiler frame %d: %v", i, err)
		}
		cond, err := trigger.Check(boiler.Trigger, text)
		if err != nil {
			t.Fatal(err)
		}
		if cond.Met != (i == 5) {
			t.Errorf("boiler frame %d (%q): pattern %s met = %v, want %v", i, text, boiler.Trigger.Pattern, cond.Met, i == 5)
		}
		// Letters off, the temperatures still read and E4 is a '?4'.
		off := boiler
		off.Letters = false
		if text, _ := read(t, off, frames[i]); i < 5 && text != want || i == 5 && text != "?4" {
			t.Errorf("boiler frame %d with letters off reads %q", i, text)
		}
	}

	scale := ws["demo-scale"]
	frames, err = demo.Frames(demo.SevenSeg)
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range frames {
		if text, words := read(t, scale, f); sure(words) != nil {
			t.Errorf("scale frame %d reads %q: %v", i, text, sure(words))
		}
	}
}

// demo-meter is a counter (type value, device class energy) and its
// number climbs on every poll: over ten minutes it publishes and is never
// held back, and the published total only goes up.
func TestDemoMeterCounterPublishesAndNeverHolds(t *testing.T) {
	w := loadDemoConfig(t, true)["demo-meter"]
	if w.Trigger.Type != "value" || w.Unit != "kWh" || w.DeviceClass != "energy" || !w.IsCounter() || w.MaxRise <= 0 {
		t.Fatalf("demo-meter should be a kWh energy counter with a rise limit: %+v", w)
	}
	src, err := demo.NewSource(demo.Meter)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Unix(1_700_000_000, 0)
	now := start
	src.Start, src.Now = start, func() time.Time { return now }
	r, err := runner.New(w, src, ocr.NewSevenSeg(), nil, nil, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	last, published := 0.0, 0
	for elapsed := time.Duration(0); elapsed <= 10*time.Minute; elapsed += time.Duration(w.Interval) {
		now = start.Add(elapsed)
		ev, err := r.Tick(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if ev.Held != nil {
			t.Fatalf("at %v the counter held %+v back (reading %q)", elapsed, *ev.Held, ev.Reading)
		}
		if ev.Fired {
			t.Fatalf("a value watch never fires (at %v)", elapsed)
		}
		if strings.Contains(ev.Reading, "?") || ev.Unsure {
			t.Fatalf("at %v the meter reads %q", elapsed, ev.Reading)
		}
		if !ev.HasValue {
			if elapsed > 10*time.Second {
				t.Fatalf("nothing published at %v (reading %q)", elapsed, ev.Reading)
			}
			continue
		}
		if ev.Value < last {
			t.Fatalf("at %v the published total went down from %v to %v", elapsed, last, ev.Value)
		}
		last = ev.Value
		published++
	}
	if last < 4835 || published < 290 {
		t.Errorf("after ten minutes the counter published %d values, the last %v kWh", published, last)
	}
	t.Logf("published %d values, from 4821.3 to %v kWh", published, last)
}
