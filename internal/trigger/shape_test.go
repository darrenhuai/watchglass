package trigger

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// values feeds readings to e and returns every Value published.
func values(e *Evaluator, readings ...string) []float64 {
	var got []float64
	for _, r := range readings {
		if ev := e.ObserveText(r); ev.HasValue {
			got = append(got, ev.Value)
		}
	}
	return got
}

// The readings a value watch got on a camera's H.264 sub-stream before it
// published 220 and 22.6 for a 22.0 display (the launch check's keyframe
// run, one keyframe per poll): a number with its point lost, or its last
// digit, is held back once the watch has settled on 22.0, and so is never
// in the median that two misreads in a row moved.
func TestShapeHeldBack(t *testing.T) {
	for _, c := range []struct {
		name     string
		confirm  int
		readings []string
		bad      []float64
	}{
		{"point lost, confirm 2", 2, []string{"22.0", "22.0", "22.0", "22.0", "220", "22.0", "220", "22.0", "22.0", "22.?", "22.0", "220", "220", "22.?", "22.0"}, []float64{220}},
		{"point lost then a misread digit", 2, []string{"22.0", "22.0", "22.0", "22.0", "22.0", "220", "22.6", "22.0", "22?", "22.0", "22.0", "22.6", "220", "22.0"}, []float64{220, 22.6}},
		{"point lost, confirm 3", 3, []string{"22.0", "22.0", "22.0", "22.0", "22.0", "220", "22?", "22.0", "22.0", "22.6", "220", "22.0", "220", "220", "22.0"}, []float64{220, 22.6}},
		{"last digit lost", 2, []string{"23.5", "23.5", "23.5", "23", "23.5", "23", "23?", "23", "23.5", "23.5"}, []float64{23}},
		{"last two digits lost", 2, []string{"105616", "105616", "105616", "1056", "1056?", "105616", "1056", "105616", "1056", "105616"}, []float64{1056}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := sevenseg(t, config.Trigger{Type: "value", Confirm: c.confirm})
			got := values(e, c.readings...)
			if len(got) == 0 {
				t.Fatal("nothing published")
			}
			for _, v := range got {
				for _, b := range c.bad {
					if v == b {
						t.Fatalf("published %v (all: %v)", v, got)
					}
				}
			}
		})
	}
}

// A number held back for its form is skipped as an unsure one is: it
// counts toward Confirm in neither direction, and its Event says so.
func TestShapeHeldNumberNeverFires(t *testing.T) {
	e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: 100, Confirm: 2})
	feed(e, "22.0", "22.0", "22.0")
	for i, r := range []string{"220", "22.0", "220", "22.?", "220"} {
		ev := e.ObserveText(r)
		if ev.Fired || ev.Pending != 0 {
			t.Fatalf("reading %d %q: %+v, want no alert and no progress towards one", i, r, ev)
		}
		if r == "220" && !ev.Unsure {
			t.Errorf("reading %d %q: Unsure is false, want the held number marked unsure", i, r)
		}
	}
	// A run of 2*Confirm-1 in the other form is believed: the display
	// shows it now, and the next readings alert as any would.
	got := feed(e, "220", "220", "220", "220")
	if fires(got) != 1 {
		t.Errorf("fired %v after the form held, want one alert", got)
	}
}

// A display that really changes its form further than a power of ten gets
// through once the new form has held for 2*Confirm-1 readings in a row,
// Value moves to it at once, and a numeric watch alerts on the last of
// them, not Confirm readings after: a power meter when a kettle switches
// on, a multimeter changing range.
func TestShapeRealChangeGetsThrough(t *testing.T) {
	t.Run("power meter jumps", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
		values(e, "85.3", "85.3", "85.4")
		for i, r := range []string{"2150", "2150"} {
			// Held back: nothing new is published, 85.3 stands.
			if ev := e.ObserveText(r); ev.HasValue || !ev.Unsure {
				t.Fatalf("reading %d %q: %+v, want it held back while the new form is new", i, r, ev)
			}
		}
		got := values(e, "2150", "2160", "2160")
		if len(got) != 3 || got[0] != 2150 || got[2] != 2160 {
			t.Errorf("values %v, want 2150 on the third reading in the new form, then the meter as read", got)
		}
	})
	for _, c := range []int{2, 3} {
		t.Run(fmt.Sprintf("kettle alert, confirm %d", c), func(t *testing.T) {
			e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: 1000, Confirm: c})
			feed(e, "85.3", "85.3", "85.3", "85.3", "85.3")
			got := feed(e, "2150", "2150", "2150", "2150", "2150", "2150")
			if fires(got) != 1 || !got[2*c-2] {
				t.Errorf("fired %v, want one alert on reading %d, the last of the run that made the form believed", got, 2*c-1)
			}
		})
	}
	t.Run("a reading in the old form breaks the run", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
		values(e, "85.3", "85.3", "85.3")
		got := values(e, "2150", "2150", "85.3", "2150", "2150")
		for _, v := range got {
			if v != 85.3 {
				t.Fatalf("values %v: the run was broken by 85.3, want 85.3 held", got)
			}
		}
		if got := values(e, "2150"); len(got) != 1 || got[0] != 2150 {
			t.Errorf("third 2150 in a row: %v, want 2150", got)
		}
	})
	t.Run("skipped readings don't break the run", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
		values(e, "85.3", "85.3", "85.3")
		if got := values(e, "2150", "21?0", "2150", "", "2150"); got[len(got)-1] != 2150 {
			t.Errorf("values %v, want 2150 after three 2150 with a '?' and a blank between", got)
		}
	})
}

// A number that has just crossed a power of ten is not held: its form is
// next to the settled one and its value close to Value. A meter rolling
// from 9999.9 to 10000.0, a thermometer from 9.5 to 10.5 or a freezer from
// -9 to -10 is read at once, and so is a display hovering there. Held, a
// thermometer at 10.1 to 10.3 with a 9.9 every fourth reading never
// alerted above 10 and kept its Value at 9.9.
func TestShapeAcrossPowerOfTen(t *testing.T) {
	t.Run("meter rolls over", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
		values(e, "9999.8", "9999.8", "9999.9", "9999.9")
		got := values(e, "10000.0", "10000.0", "10000.1")
		if len(got) != 3 || got[1] != 10000 || got[2] != 10000 {
			t.Errorf("values %v, want 10000 from the second reading, the median of the window", got)
		}
	})
	t.Run("thermometer crosses 10", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: 10, Confirm: 2})
		feed(e, "9.5", "9.5", "9.5")
		got := feed(e, "10.5", "10.5", "10.5")
		if fires(got) != 1 || !got[1] {
			t.Errorf("fired %v, want one alert on the second 10.5, as for any number", got)
		}
	})
	t.Run("freezer warms past -10", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: -10, Confirm: 3})
		feed(e, "-18", "-18", "-17", "-15", "-12", "-11")
		got := feed(e, "-9", "-9", "-9", "-8")
		if fires(got) != 1 || !got[2] {
			t.Errorf("fired %v, want one alert on the third -9", got)
		}
	})
	seq := []string{}
	for i := 0; i < 10; i++ {
		seq = append(seq, "10.1", "10.2", "10.3", "9.9")
	}
	t.Run("hovering at 10, numeric", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: 10, Confirm: 3})
		feed(e, "9.6", "9.7", "9.8", "9.8", "9.9")
		if got := feed(e, seq...); fires(got) != 1 {
			t.Errorf("fired %d times over 40 readings, 30 of them above 10; want one alert", fires(got))
		}
	})
	t.Run("hovering at 10, value", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 3})
		values(e, "9.6", "9.7", "9.8", "9.8", "9.9")
		got := values(e, seq...)
		if len(got) != len(seq) || got[len(got)-1] < 10 {
			t.Errorf("values %v, want one per reading, above 10 like most of the readings", got)
		}
	})
	// A display that ranges itself shows three digits and moves its point:
	// 9.99 then 10.1, 99.8 then 101. Held, a multimeter hovering just over
	// 10 never alerted and kept its Value at 9.99.
	for _, c := range []struct {
		name      string
		threshold float64
		settle    []string
		block     []string
	}{
		{"ranging display hovering at 10", 10, []string{"9.95", "9.97", "9.98", "9.99", "9.99"}, []string{"10.1", "10.2", "10.1", "9.99"}},
		{"ranging display hovering at 100", 100, []string{"99.5", "99.6", "99.7", "99.8", "99.8"}, []string{"101", "102", "101", "99.8"}},
	} {
		var hover []string
		for i := 0; i < 10; i++ {
			hover = append(hover, c.block...)
		}
		t.Run(c.name+", numeric", func(t *testing.T) {
			e := sevenseg(t, config.Trigger{Type: "numeric", Op: "gt", Threshold: c.threshold, Confirm: 3})
			feed(e, c.settle...)
			if got := feed(e, hover...); fires(got) != 1 {
				t.Errorf("fired %d times over 40 readings, 30 of them above %v; want one alert", fires(got), c.threshold)
			}
		})
		t.Run(c.name+", value", func(t *testing.T) {
			e := sevenseg(t, config.Trigger{Type: "value", Confirm: 3})
			values(e, c.settle...)
			got := values(e, hover...)
			if len(got) != len(hover) || got[len(got)-1] <= c.threshold {
				t.Errorf("values %v, want one per reading, above %v like most of the readings", got, c.threshold)
			}
		})
	}
	t.Run("a point moved keeps the count of digits and is still held", func(t *testing.T) {
		for _, c := range []struct{ settle, bad string }{
			{"9.99", "99.9"}, {"99.8", "998"}, {"22.0", "220"}, {"10.1", "1.01"}, {"101", "10.1"},
		} {
			e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
			values(e, c.settle, c.settle, c.settle)
			want, _ := strconv.ParseFloat(c.settle, 64)
			for _, v := range values(e, c.bad, c.settle, c.bad, c.settle) {
				if v != want {
					t.Fatalf("%s settled: published %v for %s", c.settle, v, c.bad)
				}
			}
		}
	})
	t.Run("a lost leading 1 is still held", func(t *testing.T) {
		e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
		values(e, "19.5", "19.5", "19.5")
		for _, v := range values(e, "9.5", "19.5", "9.5", "19.5") {
			if v != 19.5 {
				t.Fatalf("published %v for 19.5 read with its 1 lost", v)
			}
		}
	})
}

// A '?' reading with digits in it is the display read partly, as the
// decoder now reads a point it isn't sure of (22?0). A run of them says
// nothing about the form: it doesn't make the watch forget it, so a
// shortened number after the run is held as before.
func TestShapeKeptThroughPartlyRead(t *testing.T) {
	for _, c := range []struct {
		confirm  int
		readings []string
	}{
		{2, []string{"22.0", "22.0", "22.0", "22.0", "22?0", "22?0", "22?0", "220", "220", "22.0", "22.0"}},
		{3, []string{"22.0", "22.0", "22.0", "22.0", "22.0", "22.0", "22?0", "22?0", "22?0", "22?0", "22?0", "220", "220", "220", "22.0"}},
		// 22?0 between the 220s can't be a 220, and breaks their run.
		{2, []string{"22.0", "22.0", "22.0", "22?0", "220", "22?0", "220", "22?0", "220", "22?0", "220", "22.0"}},
	} {
		t.Run(fmt.Sprintf("confirm %d", c.confirm), func(t *testing.T) {
			e := sevenseg(t, config.Trigger{Type: "value", Confirm: c.confirm})
			for _, v := range values(e, c.readings...) {
				if v == 220 {
					t.Fatalf("published 220 after a run of 22?0")
				}
			}
		})
	}
}

// The text engines read whole words, not digits one by one, and the guard
// is the seven-segment decoder's: a tesseract value or numeric watch takes
// every number as it did before.
func TestShapeTextEngineUntouched(t *testing.T) {
	e, _ := mk(t, config.Trigger{Type: "value", Confirm: 3})
	seq := []string{"8", "9", "9", "8", "9", "11", "12", "9", "13", "14", "9", "15", "16", "17", "9", "18", "19", "20", "21", "9", "22"}
	got := values(e, seq...)
	if len(got) == 0 || got[len(got)-1] != 20 {
		t.Errorf("values %v, want the median of every reading, 20 at the end", got)
	}
	e, _ = mk(t, config.Trigger{Type: "value", Confirm: 2})
	got = values(e, "22.0", "22.0", "22.0", "220", "220")
	if got[len(got)-1] != 220 {
		t.Errorf("values %v, want 220 taken as it was read", got)
	}
}

// Confirm 1 has no window to protect: every number is taken as it is read.
func TestShapeConfirmOneHoldsNothing(t *testing.T) {
	e := sevenseg(t, config.Trigger{Type: "value", Confirm: 1})
	got := values(e, "22.0", "220", "22.0")
	if len(got) != 3 || got[1] != 220 {
		t.Errorf("values %v, want every reading published", got)
	}
}

// After 2*Confirm-1 readings in a row with no number, the form is no longer
// known: the display may show another one now, and the next number settles
// as the first one did.
func TestShapeForgottenAfterBlankRun(t *testing.T) {
	e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
	values(e, "9", "9", "9")
	values(e, "", "?", "")
	got := values(e, "2000", "2000")
	if got[len(got)-1] != 2000 {
		t.Errorf("values %v, want 2000 after two readings, as after a start", got)
	}
}

// A counter keeps its own rules on top: the shortened reading never
// reaches it, and a real roll-over still does.
func TestShapeCounter(t *testing.T) {
	e := sevenseg(t, config.Trigger{Type: "value", Confirm: 2})
	e.SetCounter(0, 2)
	got := values(e, "9999.8", "9999.8", "9999.9", "999.9", "9999.9", "999.9", "10000.0", "10000.0", "10000.0", "10000.1", "10000.1")
	for _, v := range got {
		if v == 999.9 {
			t.Fatalf("values %v: a shortened reading reached the counter", got)
		}
	}
	if got[len(got)-1] != 10000.1 {
		t.Errorf("values %v, want the counter at 10000.1", got)
	}
}
