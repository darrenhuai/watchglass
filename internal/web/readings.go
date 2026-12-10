package web

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

// readingRun is a stretch of a reading shown one way: Unknown runs are the
// seven-segment decoder's '?', a digit it saw but couldn't read, or, with
// Point, a decimal point it missed: a smaller digit right after a full-size
// one, or a gap where the point should be, with no point seen there
// (ocr's missedPoints, whose Word under the '?' is '.'; ocr.MissedPoints,
// kept in state.Sample.Points for Live and the dashboard).
type readingRun struct {
	Text    string
	Unknown bool
	Point   bool
}

// readingView is a reading prepared for display. A bare '?' next to a
// healthy LED read as a template bug, so undecoded digits are marked, and
// an all-'?' reading is marked too and explained in words beside it. It
// is still shown: a watch can act on it (the washer recipe's pattern
// matches "?", which is how its End screen reads), and the page must show
// what the watch acted on. An empty reading is named instead (Placeholder).
type readingView struct {
	Runs []readingRun
	// Partial: some digits were read and some weren't.
	Partial bool
	// Unreadable: the decoder found digits but read none of them. Runs
	// still hold the reading ("?", "?.?"); callers add the explanation.
	Unreadable bool
	// Placeholder replaces the reading when there is nothing to show.
	Placeholder string
	// Set by viewReadingFor only, for a reading with a '?' (Partial or
	// Unreadable) or none at all (Placeholder): Skipped when the watch's
	// numeric trigger skips it, and Matched when the watch's ocr_match
	// pattern matches a '?' reading, '?' and all. A Matched '?' is what the
	// pattern was written to catch (the washer's End, the boiler's E4), so
	// the page doesn't tell the user to fix the region; a Skipped one is a
	// reading the watch ignores, so the page says that instead of showing
	// it beside a healthy green LED.
	Skipped bool
	Matched bool
	// Lettered, set by viewReadingFor: a seven-segment reading with a
	// letter in it (a watch with letters on read a fault code or a word).
	// A numeric watch skips it like a '?' reading (Skipped), and the page
	// says a letter was read rather than that a digit wasn't.
	Lettered bool
	// Held, set by viewReadingFor: a seven-segment number the watch holds
	// back because it has a different number of digits before or after the
	// point from the number it settled on (220 after 22.0; the trigger's
	// offShape), until it has been read 2 x confirm - 1 times in a row. The
	// runner marks it unsure (trigger.Event.Unsure) though it has no '?'.
	// Skipped is set too, so it gets the half-lit LED and never counts in
	// "1 of 3 readings in a row"; HeldNote says why in words.
	Held     bool
	HeldNote string
}

// matchedNote is what Test and Live say under a '?' reading the watch's
// pattern matches: the box is doing what the recipe asks, so it isn't
// told to tighten the region unless the display shows a number there.
const matchedNote = "The pattern matches the ? itself, so the watch acts on this reading. That is expected when the display shows a letter here. If it shows a number, tighten the region around the digits or adjust Binarize."

// skippedNote is the dashboard's hover text on "skipped", a numeric
// watch's '?' reading; pointSkippedNote the same where every '?' is a
// missed decimal point (readingView.PointsOnly); blankSkippedNote the same
// for a blank reading, and Live's hint on it.
const (
	skippedNote       = "A digit wasn't read for sure, so the watch skips this reading and keeps its last state."
	pointSkippedNote  = "The decimal point wasn't seen, so the watch skips this reading and keeps its last state."
	blankSkippedNote  = "Nothing was read, so the watch skips this reading and keeps its last state."
	letterSkippedNote = "A letter was read, so this is a code or a word, not a number. The watch skips this reading and keeps its last state."
)

// heldNote is what Live says under a number the watch holds back for its
// form (readingView.Held), and the number's hover text: confirm is the
// watch's, and the hold lasts 2 x confirm - 1 readings in a row, the
// window Value is the middle of.
func heldNote(confirm int) string {
	return fmt.Sprintf("This number has a different number of digits before or after the point from the number the watch settled on, which is how a lost point or digit looks (22.0 read as 220). The watch holds it back until it has been read %d times in a row.", 2*max(confirm, 1)-1)
}

// viewReadingFor is viewReading for a watch with trigger trig: it also
// says what the running watch does with a '?', blank or lettered reading
// (Skipped, Matched, Lettered), judged by trigger.CheckRead as the runner
// judges it. unsure says a '?' is a digit the decoder wasn't sure of
// (ocr.HasUnsureDigit), which the watch skips whatever its pattern says.
func viewReadingFor(trig config.Trigger, engine, reading string, unsure bool) readingView {
	v := viewReading(engine, reading)
	v.Lettered = engine == "sevenseg" && hasLetter(reading)
	if unsure && engine == "sevenseg" && (trig.Type == "numeric" || trig.Type == "value") &&
		reading != "" && !strings.Contains(reading, "?") && !v.Lettered {
		// Unsure with no '?' in it: the decoder read every digit, and the
		// watch held the number back for its form (trigger.ObserveRead).
		v.Skipped, v.Held, v.HeldNote = true, true, heldNote(trig.Confirm)
		return v
	}
	if !v.Partial && !v.Unreadable && reading != "" && !v.Lettered {
		return v
	}
	cond, err := trigger.CheckRead(trig, engine, reading, unsure)
	if err != nil {
		return v
	}
	v.Skipped = cond.Skipped
	// Matched is about a '?' the pattern catches; a letter the pattern
	// matches (E4) is plain text and needs no note.
	v.Matched = strings.Contains(reading, "?") && trig.Type == "ocr_match" && cond.Met
	return v
}

// PointsOnly reports whether every '?' of the reading is a decimal point
// the decoder missed (readingRun.Point), so the page says a point wasn't
// seen rather than that digits weren't read.
func (v readingView) PointsOnly() bool {
	points := false
	for _, r := range v.Runs {
		if r.Unknown && !r.Point {
			return false
		}
		points = points || r.Point
	}
	return points
}

// pointDetail is Test's verdict detail for a reading whose every '?' is a
// decimal point the decoder missed (readingView.PointsOnly): the trigger
// judges the text alone (trigger.CheckRead), where a '?' is a digit it
// wasn't sure of.
func pointDetail(detail string) string {
	return strings.NewReplacer("A digit wasn't read for sure", "The decimal point wasn't seen",
		"a digit wasn't read for sure", "the decimal point wasn't seen").Replace(detail)
}

// viewTestReading is viewReadingFor for Test this region, which has the
// decoder's Words: a '?' whose Word is '.' is a decimal point the decoder
// missed, not a digit (readingRun.Point), and is told as one.
func viewTestReading(trig config.Trigger, engine, reading string, words []ocr.Word) readingView {
	return viewSampleReading(trig, engine, reading, ocr.HasUnsureDigit(reading, words), ocr.MissedPoints(reading, words))
}

// viewSampleReading is viewReadingFor with points, the '?' that stand for
// a decimal point the decoder missed (ocr.MissedPoints, which the runner
// keeps in state.Sample.Points), so Live and the dashboard title them as
// Test does. The pages' "readingFor".
func viewSampleReading(trig config.Trigger, engine, reading string, unsure bool, points string) readingView {
	v := viewReadingFor(trig, engine, reading, unsure)
	if len(points) != len(reading) || !strings.Contains(reading, "?") || engine != "sevenseg" {
		return v
	}
	var runs []readingRun
	for i := 0; i < len(reading); i++ {
		r := readingRun{Text: reading[i : i+1], Unknown: reading[i] == '?'}
		r.Point = r.Unknown && points[i] == '.'
		if n := len(runs); n > 0 && runs[n-1].Unknown == r.Unknown && runs[n-1].Point == r.Point {
			runs[n-1].Text += r.Text
			continue
		}
		runs = append(runs, r)
	}
	v.Runs = runs
	return v
}

// hasLetter reports whether a seven-segment reading holds a letter.
func hasLetter(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' })
}

// viewReading splits reading for display. Only the sevenseg engine's '?'
// means "not decoded": tesseract and rapidocr read printed text, where a
// question mark is just a question mark.
func viewReading(engine, reading string) readingView {
	if reading == "" {
		return readingView{Placeholder: "Nothing read"}
	}
	if engine != "sevenseg" || !strings.Contains(reading, "?") {
		return readingView{Runs: []readingRun{{Text: reading}}}
	}
	// The decoder's alphabet is digits, '-', '.', ':' and '?', and with a
	// watch's letters on the letters of fault codes; with no digit or
	// letter read at all ("?", "?.?", "-?") it is unreadable rather than
	// partial.
	v := readingView{Partial: true}
	if !strings.ContainsAny(reading, "0123456789") && !hasLetter(reading) {
		v = readingView{Unreadable: true}
	}
	for len(reading) > 0 {
		unknown := reading[0] == '?'
		n := strings.IndexFunc(reading, func(r rune) bool { return (r == '?') != unknown })
		if n < 0 {
			n = len(reading)
		}
		v.Runs = append(v.Runs, readingRun{Text: reading[:n], Unknown: unknown})
		reading = reading[n:]
	}
	return v
}

// lowConfidence is the line under which a test chip is marked low.
const lowConfidence = 60.0

// confidencePct is an engine confidence (0-100) as a whole percent,
// rounded down: 99.996 never shows as an overstated 100, and 59.9 shows as
// 59, on the same side of the low-confidence line as its marker.
func confidencePct(c float64) int {
	if math.IsNaN(c) || c < 0 {
		return 0
	}
	return int(math.Floor(c))
}

// isoTime is t for a <time datetime> attribute; app.js rewrites the text
// in the viewer's own time zone from it. The server's zone (often UTC in a
// container) stays as the no-script fallback text.
func isoTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
