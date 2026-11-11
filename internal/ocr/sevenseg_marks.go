package ocr

import (
	"math"
	"slices"
)

// Marks: decimal points, commas and the pieces of a glyph that look like
// them. decodeBitmap reads the row's marks as points where they stand on
// the baseline after a digit (pointsOnRow); these rules settle what that
// leaves wrong.

// twoPoints reads two points side by side as one '?'. No display draws
// '..': a reading that has them read a colon whose upper dot ran into the
// digit after it and a speck under the row (9:39 through Binarize 192
// read a confident 9..39).
func twoPoints(r *reading) {
	for i := 0; i+1 < len(r.glyphs); i++ {
		a, b := r.glyphs[i], r.glyphs[i+1]
		if a.ch != '.' || b.ch != '.' {
			continue
		}
		ink := a.ink.Union(b.ink)
		r.glyphs[i] = glyph{ch: '?', conf: unsureConf, x0: ink.Min.X, x1: ink.Max.X - 1, x: (a.x + b.x) / 2, ink: ink}
		r.glyphs = append(r.glyphs[:i+1], r.glyphs[i+2:]...)
		r.score -= 100
	}
}

// commaSolidFrac: a comma fills at least this share of the box round it.
// Less than a point's dotSolidFrac: its tail is narrower than its head and
// slants down to the left, and the box round a tail twice the head's
// height long is half empty (12,5 on a 45 px LCD read a confident 125).
const commaSolidFrac = 0.4

// commaShape reports whether blob b stands like a decimal comma, a point
// with a tail: narrow and solid (splitBlobs checks), its head on the
// row's baseline (the foot of the blobs at least as big as b), its tail
// running on at least max(2, w/2) px under the row, where no bar of a
// digit goes, and a bar after it: a comma stands between digits.
//
// Two more checks keep a digit's own bar out. The head must be
// point-sized both ways: no wider or taller than dotMaxFrac of the row
// measured from its top to that foot (the row's ink height counts the
// tail). And the tail must reach the lowest ink in the row (inkTop, inkH):
// on a noisy render a 2's lower bars came apart in pieces smaller than
// its lower left bar, the foot measured on the bigger blobs stood at the
// 2's middle bar, and that bar, "under the row", read as a comma: -2.4
// read -?.4, or enlarged a confident -2.
func commaShape(blobs []blob, b blob, inkTop, inkH int) bool {
	foot, top, after := -1, math.MaxInt, false
	for _, o := range blobs {
		if o == b || o.area < b.area {
			continue
		}
		foot, top = max(foot, o.y1), min(top, o.y0)
		after = after || o.x0 > b.x1
	}
	if !after || foot < 0 || b.y0 > foot || b.y0 < foot-2*b.w() || b.y1 < foot+max(2, b.w()/2) {
		return false
	}
	rowH := float64(foot - top + 1)
	if float64(b.w()) > dotMaxFrac*rowH || float64(foot-b.y0+1) > dotMaxFrac*rowH {
		return false
	}
	return b.y1 >= inkTop+inkH-2
}

// footOfL reads an L whose foot came apart from its side bars, with the
// letter table on: a '?' read from a digit's left-hand bars alone
// (glyph.leftBars) with a point hard against their foot. On a font whose
// bars are short, the bottom bar, cut off from the side bars by the gap
// between segments, is as square as a decimal point, and a multimeter's
// .0L read ?0?. A decimal point stands in the gap after its digit, at
// least a gap and a half away; the L's foot is one segment gap from its
// side bar.
//
// Only the left-hand bars alone, never a 1: a 1 with a close decimal
// point (a narrow font, a blurred one) has its point just as hard against
// its foot, and taking those for an L lost 624 of 1,120 reads of a 1 with
// its point 0-3 px away on the probe. So an L whose side bars read as a
// whole 1 still reads 1 with a point: LO may read 1.0.
func footOfL(r *reading, stroke int) {
	for i := 0; i+1 < len(r.glyphs); i++ {
		g, p := r.glyphs[i], r.glyphs[i+1]
		if !g.leftBars || p.ch != '.' {
			continue
		}
		dx := p.ink.Min.X - g.ink.Max.X
		if dx > max(1, stroke/3) || p.ink.Max.Y < g.ink.Max.Y-1 || 3*p.ink.Dy() < 2*stroke {
			continue
		}
		// The bars read '?' only for standing alone: the L is as sure as
		// its foot.
		r.score += p.conf - g.conf
		ink := g.ink.Union(p.ink)
		r.glyphs[i] = glyph{ch: 'L', conf: p.conf, x0: g.x0, x1: max(g.x1, p.ink.Max.X-1), x: float64(ink.Min.X+ink.Max.X) / 2, ink: ink}
		r.glyphs = append(r.glyphs[:i+1], r.glyphs[i+2:]...)
	}
}

// endsAfterPoint ends a reading that ends in a decimal point with a '?'
// when marks were left out a digit's width or less after that point
// (marks is every mark the row had, kept the ones pointsOnRow kept): the
// reading ended short. Tenths drawn under half the digits' height break
// into dot-sized bars, which are no point, and 25.4 read a confident 25.
// Those marks are the digit. A calculator's integer 9. has no ink after
// its point.
func endsAfterPoint(r *reading, marks, kept []blob, rowH float64) {
	n := len(r.glyphs)
	if n == 0 || r.glyphs[n-1].ch != '.' {
		return
	}
	pt := r.glyphs[n-1].ink
	for _, mk := range marks {
		if mk.x0 >= pt.Max.X && float64(mk.x0-pt.Max.X) <= rowH && !slices.Contains(kept, mk) {
			r.glyphs = append(r.glyphs, glyph{ch: '?', conf: unsureConf, x0: mk.x0, x1: mk.x1, x: float64(mk.x0), ink: mk.rect()})
			r.score -= 100
			return
		}
	}
}
