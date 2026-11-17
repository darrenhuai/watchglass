package web

import (
	"bytes"
	"context"
	"image"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// A seven-segment number in another form from the one the watch settled
// on (220 after 22.0) is held back by the trigger (offShape), which marks
// the reading unsure though it has no '?'. The dashboard and Live show it
// as skipped, with the LED half lit and words of its own, and the count
// toward confirm is told as staying, never as "1 of 3 needed to fire".
func TestHeldNumberShowsAsSkipped(t *testing.T) {
	s, _ := newTestServer(t)
	startBlocked(t, s, "sevenseg")
	h := s.Handler()
	trig := config.Trigger{Type: "numeric", Op: "gt", Threshold: 100, Confirm: 3}
	s.mu.Lock()
	s.cfg.Watches[0].Trigger = trig
	s.mu.Unlock()

	// The runner's own verdict on 220 after 22.0, not a hand-set flag.
	e, err := trigger.New(trig)
	if err != nil {
		t.Fatal(err)
	}
	e.SevenSeg = true
	for range 5 { // 2 x confirm - 1 numbers settle Value and its form
		e.ObserveRead("22.0", false)
	}
	ev := e.ObserveRead("220", false)
	if !ev.Unsure || strings.Contains(ev.Reading, "?") {
		t.Fatalf("the trigger should hold 220 after 22.0 as unsure: %+v", ev)
	}
	png := pngBytes(t)
	t0 := time.Unix(1700000000, 0)
	s.reg.Add("printer", state.Sample{TS: t0, Reading: "22.0", PNG: png})
	// Pending 1 of 3 is what a numeric watch on its way to a fire carries
	// into a held reading; the line must say the count stays.
	s.reg.Add("printer", state.Sample{TS: t0.Add(2 * time.Second), Reading: ev.Reading, PNG: png, Unsure: ev.Unsure, Pending: 1, Need: 3})

	note := heldNote(3)
	if !strings.Contains(note, "read 5 times in a row") {
		t.Errorf("confirm 3 holds for 5 readings: %q", note)
	}

	_, index := get(t, h, "/")
	row := index[strings.Index(index, `data-label="Last reading"`):]
	row = row[:strings.Index(row, "</td>")]
	if !strings.Contains(row, "led-unsure") || strings.Contains(row, "led-green") ||
		!strings.Contains(row, `<span class="mono"><span title="`+note+`">220</span></span>`) ||
		!strings.Contains(row, `<span class="reading-sub" title="`+note+`">skipped</span>`) ||
		strings.Contains(row, strings.ReplaceAll(skippedNote, "'", "&#39;")) {
		t.Errorf("the row should show a held 220 as skipped, with the hold's words on it and on its skipped label; row:\n%s", row)
	}

	_, live := get(t, h, "/watch/printer/live")
	for _, want := range []string{
		`<p class="readout-hint">` + note + `</p>`,
		`<span class="progress-text">This reading was skipped, so the count stays at 1 of 3 readings in a row above 100.</span>`,
		`title="220 (skipped) (still 1 of 3 needed to fire)"`,
	} {
		if !strings.Contains(live, want) {
			t.Errorf("live missing %q; body:\n%s", want, live)
		}
	}
	if !strings.Contains(live, `<span class="led led-unsure"`) || strings.Contains(live, `<span class="led led-green"`) ||
		strings.Contains(live, "Above 100: 1 of 3") || strings.Contains(live, skippedNote) {
		t.Errorf("Live should mark the held 220 skipped, in its own words; body:\n%s", live)
	}
}

// Held is the trigger's form hold only: an unsure reading with a '?' is a
// digit not read, a sure reading is shown as it is, and the text engines,
// ocr_match and ocr_changed never hold a number.
func TestHeldIsOnlyTheFormHold(t *testing.T) {
	numeric := config.Trigger{Type: "numeric", Op: "gt", Threshold: 10, Confirm: 2}
	value := config.Trigger{Type: "value", Confirm: 4}
	for _, c := range []struct {
		name    string
		trig    config.Trigger
		engine  string
		reading string
		unsure  bool
		held    bool
		count   string
	}{
		{"numeric 220", numeric, "sevenseg", "220", true, true, "read 3 times"},
		{"value 23", value, "sevenseg", "23", true, true, "read 7 times"},
		{"value -9.5", value, "sevenseg", "-9.5", true, true, "read 7 times"},
		{"sure 220", numeric, "sevenseg", "220", false, false, ""},
		{"a digit not read", numeric, "sevenseg", "22?0", true, false, ""},
		{"tesseract", numeric, "tesseract", "220", true, false, ""},
		{"ocr_match", config.Trigger{Type: "ocr_match", Pattern: "x", Confirm: 3}, "sevenseg", "220", true, false, ""},
		{"ocr_changed", config.Trigger{Type: "ocr_changed", Confirm: 3}, "sevenseg", "220", true, false, ""},
		{"blank", numeric, "sevenseg", "", true, false, ""},
	} {
		v := viewReadingFor(c.trig, c.engine, c.reading, c.unsure)
		if v.Held != c.held || (c.held && !v.Skipped) {
			t.Errorf("%s: held %v skipped %v, want held %v", c.name, v.Held, v.Skipped, c.held)
		}
		if c.held && !strings.Contains(v.HeldNote, c.count) {
			t.Errorf("%s: note %q, want %q", c.name, v.HeldNote, c.count)
		}
		if !c.held && v.HeldNote != "" {
			t.Errorf("%s: note %q on a reading that isn't held", c.name, v.HeldNote)
		}
	}
}

// pointEngine reads 22?0 where the decoder missed a point: its Word under
// the '?' is '.' (ocr's missedPoints), and 2?.5 where it missed a digit.
type pointEngine struct{ text string }

func (p pointEngine) Recognize(ctx context.Context, img image.Image) (string, error) {
	return p.text, nil
}

func (p pointEngine) RecognizeWords(ctx context.Context, img image.Image) (string, []ocr.Word, error) {
	words := map[string][]ocr.Word{
		"22?0": {{Text: "2", Conf: 90}, {Text: "2", Conf: 90}, {Text: ".", Conf: 30}, {Text: "0", Conf: 90}},
		"2?.5": {{Text: "2", Conf: 90}, {Text: "8", Conf: 30}, {Text: ".", Conf: 90}, {Text: "5", Conf: 90}},
		"2??5": {{Text: "2", Conf: 90}, {Text: "8", Conf: 30}, {Text: ".", Conf: 30}, {Text: "5", Conf: 90}},
	}[p.text]
	return p.text, words, nil
}

// A '?' standing where the decoder missed a decimal point is titled as
// one on Test this region, and a '?' over a digit as before.
func TestTestTitlesAMissedPoint(t *testing.T) {
	s, _ := newTestServer(t)
	form := url.Values{"x": {"0"}, "y": {"0"}, "w": {"1"}, "h": {"1"}, "engine": {"sevenseg"}, "ttype": {"numeric"}, "op": {"gt"}, "tthreshold": {"10"}}
	point := `<span class="digit-unknown" title="Decimal point not seen">?</span>`
	digit := `<span class="digit-unknown" title="Digit not read">?</span>`
	// The words beside it say the same: a point not seen where every '?'
	// is one, digits not read where any '?' is a digit.
	pointSR, digitSR := `<span class="sr-only"> (decimal point not seen)</span>`, `<span class="sr-only"> (some digits not read)</span>`
	pointNote, digitNote := "must have a decimal point that the seven-segment decoder didn't see", "marks a digit the seven-segment decoder couldn't read"
	pointVerdict, digitVerdict := "The decimal point wasn&#39;t seen, so this reading is skipped", "A digit wasn&#39;t read for sure, so this reading is skipped"
	for _, c := range []struct{ text, want, sr, note, verdict string }{
		{"22?0", "22" + point + "0", pointSR, pointNote, pointVerdict},
		{"2?.5", "2" + digit + ".5", digitSR, digitNote, digitVerdict},
		{"2??5", "2" + digit + point + "5", digitSR, digitNote, digitVerdict},
	} {
		s.engines.SevenSeg = pointEngine{c.text}
		_, body := postForm(t, s.Handler(), "/watch/printer/test", form)
		if !strings.Contains(body, `<span class="mono test-reading">`+c.want+c.sr) {
			t.Errorf("%s: want %s%s; body:\n%s", c.text, c.want, c.sr, body)
		}
		for _, want := range []string{c.note, c.verdict} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the page should say %q; body:\n%s", c.text, want, body)
			}
		}
		for _, other := range []string{pointSR, digitSR, pointNote, digitNote, pointVerdict, digitVerdict} {
			if other != c.sr && other != c.note && other != c.verdict && strings.Contains(body, other) {
				t.Errorf("%s: says %q too; body:\n%s", c.text, other, body)
			}
		}
	}

	// Without the Words or the sample's Points a '?' is a digit not read.
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "readingText", viewReading("sevenseg", "22?0")); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.HasPrefix(got, "22"+digit+"0") {
		t.Errorf("readingText = %s", got)
	}
}
