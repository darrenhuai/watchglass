package ocr

import (
	"image"
	"math"
	"slices"
)

// Two thresholds of one polarity, compared glyph by glyph rather than
// reading by reading. pick ranks whole readings; these rules look at
// what each level read in one place.

// sureElsewhere lets a digit read below the line (unsure) at the level
// that won take the confidence another level read the same digit with, in
// the same place, when that level read it at confOK or more and surely: a
// scratch across the glass or a glare spot costs one level a bar's
// certainty, not all of them (a meter's 002.4 read 002.? with the 4 at
// 100 at the other level).
//
// Only for dark digits on a light ground. On an LED, glow at the loose
// level lights bars that are not there just as surely as the tight level
// lights the ones that are, and lending across levels there turned 10.?
// into 10.8 and ?07. into 907. on the probe.
//
// And only when the level that lends spells the same row: the same digits
// in the same count. What the box cut is read differently at each level:
// one level dropped a sliver of a 5 the box cut and read the 7 after it
// unsure, another read the 5 as well as a sure 7; lending that 7 made a
// confident 678 of 5678 (the '?' was all that kept a watch off it).
//
// And never when the reading starts or ends in a 1 on the box's edge
// (edgeOne), w being the crop's width: that 1 is most likely what the box
// left of a digit it cut, and lending made a reading a watch acts on of
// what the cut had left unsure (0.07 with its 0 cut read 1.0? and lent
// 1.07; 31.7 with its 3 cut read 11.? and lent 11.7).
func sureElsewhere(cur reading, levels []reading, w int) reading {
	if !cur.dark || edgeOne(cur, w) {
		return cur
	}
	copied := false
	for i, gl := range cur.glyphs {
		if !gl.numeral() || !gl.unsure() {
			continue
		}
		best := gl.conf
		for _, l := range levels {
			if !sameDigits(l, cur) {
				continue
			}
			for _, o := range l.glyphs {
				if o.ch == gl.ch && o.conf >= confOK && !o.unsure() && overlapX(o, gl) && o.conf > best {
					best = o.conf
				}
			}
		}
		if best == gl.conf {
			continue
		}
		if !copied {
			cur.glyphs = append([]glyph(nil), cur.glyphs...)
			copied = true
		}
		cur.score += best - gl.conf
		cur.glyphs[i].conf = best
	}
	return cur
}

// oneElsewhere reads a lone bar the winning level read '?' (glyph.oneBar)
// as the "1" another level of the same polarity read there surely, at
// confOK or more. At the loose level the top of a leaning "1" reaches the
// top bar's probes; the tighter level, its bar thinner, reads the 1 (the
// tenths of 17.1 at 40 and 60 px, a dim point that only the loose level
// shows). A 7 whose top bar blurred into its side bar at the loose level
// still shows its top bar at the tight one, and reads 7 there, not 1.
func oneElsewhere(cur reading, levels []reading) reading {
	copied := false
	for i, gl := range cur.glyphs {
		if !gl.oneBar {
			continue
		}
		best := 0.0
		for _, l := range levels {
			for _, o := range l.glyphs {
				if o.ch == '1' && o.conf >= confOK && !o.unsure() && overlapX(o, gl) && o.conf > best {
					best = o.conf
				}
			}
		}
		if best == 0 {
			continue
		}
		if !copied {
			cur.glyphs = append([]glyph(nil), cur.glyphs...)
			copied = true
		}
		cur.score += best - gl.conf
		cur.glyphs[i].ch, cur.glyphs[i].conf, cur.glyphs[i].alt, cur.glyphs[i].oneBar = '1', best, 0, false
	}
	return cur
}

// lostElsewhere notes in cur.lost, for keepLost, the ink of every digit
// another level of the same polarity read surely (confOK or more, not
// unsure) where cur, the reading a threshold level won with, has nothing
// at all in its columns: the winning level lost a digit the other one saw,
// and the reading would come back a digit short. A shadow across the left
// of an LED showing 68.1 left the tight level only 8.1; the loose level
// read the 6 surely and lit a faint unlit bar beside the 1, so its '?'
// lost to the tight level's sure 1, and 68.1 read a confident 8.1. Not for
// a 1 or an 8: a 1 read at one level alone can be the edge of the housing
// or a bar the box cut, and a whole cell of unlit segments shows only at
// the loose level, as an 8 (ghostEvidence). Nor when cur read no digit at
// all: the second opinions look for what the levels missed then
// (withFlatLight, withSmallDigits).
//
// Only noted here: the later steps read past the reading's ends
// (readSpans) and the flattened crop, and often find the digit itself (the
// 2 of -3.2 at the dim end of a falloff). A '?' put in now would stand in
// their way.
func lostElsewhere(cur reading, levels []reading) reading {
	if !slices.ContainsFunc(cur.glyphs, glyph.numeral) {
		return cur
	}
	for _, l := range levels {
		for _, o := range l.glyphs {
			if !o.numeral() || o.ch == '1' || o.ch == '8' || o.conf < confOK || o.unsure() ||
				inkInColumns(cur.glyphs, o.ink) || slices.ContainsFunc(cur.lost, o.ink.Overlaps) {
				continue
			}
			cur.lost = append(slices.Clone(cur.lost), o.ink)
		}
	}
	return cur
}

// inkInColumns reports whether a glyph of gs has ink in the columns of b.
func inkInColumns(gs []glyph, b image.Rectangle) bool {
	return slices.ContainsFunc(gs, func(gl glyph) bool {
		return gl.ink.Min.X < b.Max.X && b.Min.X < gl.ink.Max.X
	})
}

// keepLost puts a '?' into best where a threshold level lost a digit
// another level read surely (lostElsewhere's lost, in the crop's
// coordinates) and best, after every second opinion, still has nothing
// in its columns.
func keepLost(best reading, lost []image.Rectangle) reading {
	if !slices.ContainsFunc(best.glyphs, glyph.numeral) {
		return best
	}
	for _, d := range lost {
		if inkInColumns(best.glyphs, d) {
			continue
		}
		i := 0
		for i < len(best.glyphs) && best.glyphs[i].ink.Min.X < d.Min.X {
			i++
		}
		best.glyphs = slices.Insert(slices.Clone(best.glyphs), i, glyph{ch: '?', conf: unsureConf, x0: d.Min.X, x1: d.Max.X - 1, x: float64(d.Min.X+d.Max.X) / 2, ink: d})
		best.score -= 100
	}
	return best
}

// edgeOne reports whether the reading's first numeral is a 1 whose ink
// starts within a stroke of the crop's left edge, or its last numeral a 1
// whose ink ends within a stroke of the right edge, w being the crop's
// width. A stroke is a seventh of the digits' height, 2 px at least.
func edgeOne(r reading, w int) bool {
	var first, last *glyph
	for i := range r.glyphs {
		if r.glyphs[i].numeral() {
			if first == nil {
				first = &r.glyphs[i]
			}
			last = &r.glyphs[i]
		}
	}
	if first == nil {
		return false
	}
	s := max(2, digitHeight(r)/7)
	return first.ch == '1' && first.ink.Min.X <= s || last.ch == '1' && last.ink.Max.X >= w-s
}

// sameDigits reports whether readings a and b spell the same row of
// digits: as many cells (digits, '-', '?' and letters, not points or
// colons), one for one in the same places, and the same glyph wherever
// both read one ('?' says nothing; an unsure glyph counts as the glyph it
// read). A level that read a '?' where the other read a sure 0 still
// lends; one that read a digit more or fewer does not.
func sameDigits(a, b reading) bool {
	var ca, cb []glyph
	for _, gl := range a.glyphs {
		if gl.digit() {
			ca = append(ca, gl)
		}
	}
	for _, gl := range b.glyphs {
		if gl.digit() {
			cb = append(cb, gl)
		}
	}
	if len(ca) != len(cb) {
		return false
	}
	for i := range ca {
		if !overlapX(ca[i], cb[i]) || ca[i].ch != '?' && cb[i].ch != '?' && ca[i].ch != cb[i].ch {
			return false
		}
	}
	return true
}

// pickIn is pick, with the superset rule (supersetGhost) in the flattened
// crop: there the loose level lights unlit segments evened out with the
// lit ones, and a digit with one ghost bar more scores as well as the
// real one. Only for digits supersetMinDigitH tall or more in the
// camera's picture: under that, the enlarged read of a 16 px clock (the
// flattened read of a small crop runs on the enlarged one) found the
// colon's dots at one level and not the other, and a sure 8:08 read
// 8?08.
func pickIn(g grayImg, loose, tight reading) reading {
	if g.flat && !dashesLose(tight, loose) && !dashesLose(loose, tight) &&
		digitHeight(tight) >= supersetMinDigitH*max(1, g.scale) && supersetGhost(loose, tight) {
		return lettersAgree(tight, loose)
	}
	return pick(loose, tight)
}

// supersetMinDigitH: the superset rule's floor, the digits' height in the
// camera's pixels.
const supersetMinDigitH = 18

// digitHeight is the median height of the reading's numerals' ink, 0 with
// none.
func digitHeight(r reading) int {
	var hs []int
	for _, gl := range r.glyphs {
		if gl.numeral() {
			hs = append(hs, gl.ink.Dy())
		}
	}
	if len(hs) == 0 {
		return 0
	}
	return median(hs)
}

// supersetGhost reports whether the loose level read a digit whose lit
// bars are the tight level's sure digit's and more (5 to 9, 3 to 9, 1 to
// 7): the bars it added are unlit segments it lit, as an 8 is all of them
// (ghostEvidence). An LCD's 23.5 under a deep light falloff, evened out,
// read 23.9 at the loose level and 23.5 at the tight one, and the loose
// one scored higher.
func supersetGhost(loose, tight reading) bool {
	for _, t := range tight.glyphs {
		if !t.numeral() || t.unsure() || t.conf < confOK || t.bits == 0 {
			continue
		}
		for _, l := range loose.glyphs {
			if l.numeral() && l.ch != t.ch && l.bits&t.bits == t.bits && l.bits != t.bits && overlapX(l, t) {
				return true
			}
		}
	}
	return false
}

// allProbes: a glyph read at this confidence or more had every probe of
// its least certain bar agree. Confidences come in ninths of the probes
// (100, 89, 78 ...), so this is 100.
const allProbes = 90

// colonAsOne reports whether r reads a "1" where o, the same crop at
// another threshold, reads a colon, the 1's ink is two marks one above the
// other (glyph.twoDots), and the two levels read the same but for that 1
// and that colon (sameBut): the 1 is the colon's dots. A colon scores
// nothing and a 1 in its place adds its confidence, so at one level a
// clock's dots taken together for a 1 outscored the reading of the clock:
// 4:41 read 4141 at 24 to 45 px, the dots too big at that level to pass
// for a colon's. Only when o is a clean reading (readClean) whose colon was
// read with every probe agreeing (allProbes) and every colon stands
// between two digits: a level that read a 24 px 10.0 as 1::0 has no say. A
// 1 drawn as two short bars reads as a colon at a loose level too, but
// that level loses the point the other one reads (21.4 read 2:4), so they
// don't read the same. And no clock shows a decimal point: two small 1s
// after one, each of two short bars, read as a 1 and a colon (0.711 read
// 0.7:1).
func colonAsOne(r, o reading) bool {
	if !readClean(o) || slices.ContainsFunc(o.glyphs, func(g glyph) bool { return g.ch == '.' }) {
		return false
	}
	for i, g := range o.glyphs {
		if g.ch == ':' && (i == 0 || i == len(o.glyphs)-1 || !o.glyphs[i-1].numeral() || !o.glyphs[i+1].numeral()) {
			return false
		}
	}
	for _, g := range o.glyphs {
		if g.ch != ':' || g.conf < allProbes {
			continue
		}
		for _, p := range r.glyphs {
			if p.ch == '1' && p.twoDots && p.ink.Min.X < g.ink.Max.X && g.ink.Min.X < p.ink.Max.X && sameBut(r, o, p, g) {
				return true
			}
		}
	}
	return false
}

// sameBut reports whether readings r and o read the same glyphs in the same
// places (their ink overlapping across), but for r's glyph a and o's
// glyph b.
func sameBut(r, o reading, a, b glyph) bool {
	matched := func(g glyph, in reading, skip glyph) bool {
		for _, h := range in.glyphs {
			if h.ink != skip.ink && h.ch == g.ch && h.ink.Min.X < g.ink.Max.X && g.ink.Min.X < h.ink.Max.X {
				return true
			}
		}
		return false
	}
	for _, g := range r.glyphs {
		if g.ink != a.ink && !matched(g, o, b) {
			return false
		}
	}
	for _, g := range o.glyphs {
		if g.ink != b.ink && !matched(g, r, a) {
			return false
		}
	}
	return true
}

// twoDots reports whether cluster c is two marks one above the other with
// a blank gap between them at least as tall as either, as a colon's dots
// are. A "1"'s two bars may stand a gap apart too, but each is far taller
// than the gap.
func twoDots(m bitmap, c blob) bool {
	lit := func(y int) bool {
		for x := c.x0; x <= c.x1; x++ {
			if m.at(x, y) {
				return true
			}
		}
		return false
	}
	var runs []int // heights of the runs of lit and blank rows, in turn
	for y, prev := c.y0, false; y <= c.y1; y++ {
		if l := lit(y); len(runs) == 0 || l != prev {
			runs, prev = append(runs, 1), l
		} else {
			runs[len(runs)-1]++
		}
	}
	return len(runs) == 3 && runs[1] >= max(runs[0], runs[2])
}

// breaksDigit reports whether r broke to pieces a digit that o, the same
// crop at a looser threshold, read whole and surely. At the tight level a
// digit's side bars, its other bars gone or left in specks, each read as a
// "1", and the scores add up, so a digit in pieces outscored it whole: the
// two 8s of an 88 fell apart into 1 3 1 3 (244) and beat the 88 (200), an
// 857 read 1111, and a multimeter's 002.4 at 24 px read 71.12.4. Two of
// r's numerals or more stand within the ink of one of o's digits (not a 1,
// which is one bar; read with every probe agreeing), and
//
//   - none of them is a digit of its own: each is a "1", or a digit r read
//     below UnsureDigit. At a loose threshold a 1 runs into a digit close
//     after it, and the two read as one sure digit (a 57 px 18.5 whose
//     digits stand a fifth of a digit apart read 8.5); there the tight
//     level reads the second digit whole;
//   - o's digit is no wider than another of its sure digits (not a 1),
//     give or take half a stroke (a stroke being a seventh of the digit's
//     height, as in edgeOne): a 1 run into a digit adds a stroke and a gap
//     to it. With no such digit to measure it by, the scores decide.
//
// Only when o is itself a clean reading.
func breaksDigit(r, o reading) bool {
	if !readClean(o) {
		return false
	}
	whole := func(g glyph) bool { return g.numeral() && g.ch != '1' && g.conf >= allProbes }
	width := func(g glyph) float64 {
		x0, x1 := inkColumns(g.ink, o.lean, o.cropH)
		return x1 - x0 + 1
	}
	for i, d := range o.glyphs {
		if !whole(d) {
			continue
		}
		widest := 0.0
		for j, g := range o.glyphs {
			if j != i && whole(g) {
				widest = math.Max(widest, width(g))
			}
		}
		if width(d) > widest+math.Max(1, float64(d.ink.Dy())/14) {
			continue
		}
		pieces, ownDigit := 0, false
		for _, p := range r.glyphs {
			if p.numeral() && p.ink.Min.X >= d.ink.Min.X-1 && p.ink.Max.X <= d.ink.Max.X+1 {
				pieces++
				ownDigit = ownDigit || p.ch != '1' && p.conf >= UnsureDigit
			}
		}
		if pieces >= 2 && !ownDigit {
			return true
		}
	}
	return false
}

// unlitDark reports whether reading r holds a digit read with every probe
// agreeing that is not an 8 or a 1. An LCD's unlit segments, where they
// show at a loose threshold, make every digit an 8, so they don't show in
// r, and an 8 in it is no sign of them (ghostEvidence): a digit broken to
// pieces under a sure 8 of such a reading is taken whole.
func unlitDark(r reading) bool {
	return slices.ContainsFunc(r.glyphs, func(g glyph) bool {
		return g.numeral() && g.ch != '8' && g.ch != '1' && g.conf >= allProbes
	})
}
