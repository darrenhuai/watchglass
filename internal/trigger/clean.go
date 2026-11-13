package trigger

import "strings"

// Clean reports whether s, one reading of a watch that reads text or
// digits (unsure as ObserveRead takes it), is a clean reading: one that
// says what the display shows. A numeric or value watch needs a number in
// it, with no letter on the seven-segment decoder ("E4", "OFF" and "Err"
// are no number). Every other type needs some text. On the seven-segment
// decoder a blank reading, or one with a '?' in it, is never clean, nor
// is a reading with a digit the decoder wasn't sure of. A pixel_change
// watch reads nothing, so none of its readings is.
//
// The runner times stale_after from the last clean reading (config
// stale.go): a display that went dark, or reads '?' on every frame, says
// nothing about the value however often it is read.
func (e *Evaluator) Clean(s string, unsure bool) bool {
	if unsure || e.unread(s) {
		return false
	}
	switch e.cfg.Type {
	case "numeric", "value":
		if e.lettered(s) {
			return false
		}
		_, ok := e.extract(s)
		return ok
	case "pixel_change":
		return false
	}
	return strings.TrimSpace(s) != ""
}
