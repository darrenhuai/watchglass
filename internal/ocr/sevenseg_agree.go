package ocr

// Two thresholds of one polarity, compared glyph by glyph rather than
// reading by reading. pick ranks whole readings; these two rules look at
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
