package ocr

import (
	"image"
	"math"
	"slices"
)

// Missed points and short readings. A camera's sub-stream (H.264 at a few
// hundred pixels wide) and a display far from the camera both leave the
// decimal point a pixel or two, and the threshold that reads the digits
// best can lose it: a thermometer's 22.0 with small tenths read a confident
// 220, and 28.8 read 288, a number ten times too big that a watch acts on.
// The same blur can leave the tenths digit itself too faint or too broken
// for a digit, and the reading came back a confident 23 for 23.5. These
// rules settle what the decoder saw there as a '?' (or the point, where
// another threshold saw it) instead of a shorter or pointless number.

// missedPoints puts a doubtful point (glyph.doubt, read '?') between two
// numerals of r that no point or colon stands between where the display
// must have one:
//
//   - a smaller digit right after a full-size one: tenths drawn smaller stand
//     after a point, and a clock's smaller seconds after a colon (a row with
//     a colon before them is left alone). The smaller digit's top stands
//     more than smallTopStrokes strokes under the full one's, it is under
//     smallDigitFrac of its height, and its foot is level with the full
//     one's (a 4 or a 7 of a font whose bars stop short of the corners
//     stops short at the foot too). Blur at a small size can put the
//     smaller digit's foot a pixel or two under a 1's (21.2 read 212 at
//     25 px tall), never a 4's or a 7's above it. A 1 right after a 7
//     whose bars break where the 7's right-hand bars do is full-size
//     (fullOneAfterSeven): neither has a bottom bar, so their feet are
//     level, and where the segments stand apart a full-size 1 starts under
//     the 7's top bar and the gap after it (a Logarex meter's 1 stood 11 px
//     under its 7 at a 6 px stroke, and 0071xx read 007?1xx for as long as
//     it showed).
//   - the last digit standing apart: it is full-size, as is the digit before
//     it, and it stands further from that one than the row's full-size
//     digits stand from each other, by at least a dot (a stroke, two pixels
//     at least). That room is where the point was. Measured on the digits'
//     right edges, where every digit has a bar (a 7 or a 1 has none on its
//     left); a digit on the crop's right edge may be one the box cut, whose
//     edge says nothing. Not on a clock: a row with a colon has no point to
//     lose, and a slanted or rotated one spaces its digits unevenly.
//   - a point run into the foot of the first digit, which kept the two apart
//     (clusterBars and pointApart, joined holds the column where the second
//     one starts): its ink went with the first digit, so no glyph shows it.
//     On a small, rough JPEG it took the '?' the two read as one cell before
//     and left a number with no point (9.99 read 999, 0.5 read 05).
//
// withMissedPoint puts the point itself in instead when another threshold
// saw it there. m is the bitmap r was read from, stroke its stroke
// (decodeBitmap). Sizes are judged on the numerals themselves, not on the
// row's ink, which a mark over a digit can stretch.
func missedPoints(r *reading, m bitmap, stroke int, joined []int) {
	w := m.w
	// The full-size digits: as tall as the row's numerals, by their median
	// (a mark over one of them, a scale's g, can raise the row's ink), with
	// their tops level with the median top.
	var hs, tops []int
	colon := false
	for _, g := range r.glyphs {
		if g.numeral() {
			hs = append(hs, g.ink.Dy())
			tops = append(tops, g.ink.Min.Y)
		}
		colon = colon || g.ch == ':'
	}
	if len(hs) < 2 {
		return
	}
	hRef, topRef := median(hs), median(tops)
	full := func(g glyph) bool {
		return g.numeral() && float64(g.ink.Dy()) >= smallDigitFrac*float64(hRef) &&
			float64(absInt(g.ink.Min.Y-topRef)) <= smallTopStrokes*float64(stroke)
	}
	last := -1 // the last digit cell
	for i, g := range r.glyphs {
		if g.digit() {
			last = i
		}
	}
	// The row's pitch: how far apart two full-size digits side by side
	// stand, the last pair left out (it is the one judged).
	var pitches []int
	for i := 0; i+1 < len(r.glyphs); i++ {
		a, b := r.glyphs[i], r.glyphs[i+1]
		if i+1 != last && full(a) && full(b) {
			pitches = append(pitches, b.ink.Max.X-a.ink.Max.X)
		}
	}
	dot := max(2, stroke)
	colonBefore := false
	for i := 0; i+1 < len(r.glyphs); i++ {
		a, b := r.glyphs[i], r.glyphs[i+1]
		colonBefore = colonBefore || a.ch == ':'
		if !a.numeral() || !b.numeral() {
			continue
		}
		lift := a.ink.Max.Y - b.ink.Max.Y // how far b's foot stands above a's
		smaller := !colonBefore && full(a) && float64(b.ink.Min.Y-a.ink.Min.Y) > smallTopStrokes*float64(stroke) &&
			float64(b.ink.Dy()) < smallDigitFrac*float64(a.ink.Dy()) && lift <= max(1, stroke/2) && -lift <= max(2, stroke) &&
			!(a.ch == '7' && b.ch == '1' && fullOneAfterSeven(m, a, b))
		apart := !colon && i+1 == last && len(pitches) > 0 && full(a) && full(b) && b.ink.Max.X < w &&
			b.ink.Max.X-a.ink.Max.X >= median(pitches)+dot
		ranInto := slices.ContainsFunc(joined, func(x int) bool { return a.x < float64(x) && float64(x) <= b.x })
		if !smaller && !apart && !ranInto {
			continue
		}
		x0, x1 := a.x1+1, b.x0-1
		if x1 < x0 {
			x0 = (a.x1 + b.x0) / 2
			x1 = x0
		}
		foot := max(a.ink.Max.Y, b.ink.Max.Y)
		p := glyph{ch: '.', conf: unsureConf, doubt: true, x0: x0, x1: x1, x: (a.x + b.x) / 2,
			ink: image.Rect(x0, foot-max(1, stroke), x1+1, foot)}
		r.glyphs = slices.Insert(r.glyphs, i+1, p)
		r.score -= doubtCost
		i++
	}
}

// fullOneAfterSeven reports whether a 1 (b) right after a 7 (a) is a
// full-size 1: where the segments stand apart, the 1's two bars break at
// the rows the 7's right-hand bars do, since they are the same two bars. A
// smaller 1 breaks lower, by the share it is smaller: a pixel lower for a
// 1 a twentieth smaller on a digit 60 pixels tall, three for a tenth at
// 50. The breaks are runs of rows with no ink, in the 1 and in the right
// half of the 7, inside each one's ink. The 1's must start and end on the
// 7's rows or a pixel above them, never under (a Logarex meter's 1 broke
// level with its 7 or a pixel higher, at every threshold).
func fullOneAfterSeven(m bitmap, a, b glyph) bool {
	sevens := breaks(m, a.ink.Min.X+a.ink.Dx()/2, a.ink.Max.X, a.ink.Min.Y, a.ink.Max.Y)
	for _, o := range breaks(m, b.ink.Min.X, b.ink.Max.X, b.ink.Min.Y, b.ink.Max.Y) {
		for _, s := range sevens {
			if d0, d1 := o[0]-s[0], o[1]-s[1]; d0 >= -1 && d0 <= 0 && d1 >= -1 && d1 <= 0 {
				return true
			}
		}
	}
	return false
}

// breaks returns the runs of rows y0 to y1-1, between the first and the
// last that have ink in columns x0 to x1-1 of m, that have none there, as
// [first, end) pairs.
func breaks(m bitmap, x0, x1, y0, y1 int) [][2]int {
	var out [][2]int
	start, seen := -1, false
	for y := y0; y < y1; y++ {
		lit := false
		for x := x0; x < x1 && !lit; x++ {
			lit = m.at(x, y)
		}
		switch {
		case lit && start >= 0:
			out = append(out, [2]int{start, y})
			start = -1
		case lit:
			seen = true
		case seen && start < 0:
			start = y
		}
	}
	return out
}

// doubtCost is what a doubtful point takes off a reading's score: half a
// '?'. A threshold that shows the point (or one that reads the row
// otherwise as well) wins over one that lost it, and one that lost it
// still wins over one that lost the smaller digit after it too.
const doubtCost = 50

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// pointApart reports whether bar b, a sliver after the cluster whose bars
// are last, stands apart from it because a decimal point stands between
// them: within a digit, bars that close share a corner, and a 1 comes that
// close to the digit after it only through its point. On a slanted display
// whose lean wasn't measured, the top of a 1 leans out over its point to
// within a sliver of the next digit's lower bars, and 21.0 read 2? (the 1,
// the point and the 0 one cell). Two ways:
//
//   - the cluster's ink within reach of b is a dot on the baseline joined
//     to the foot of one of its bars, short and no wider than a big dot: a
//     blurred point that ran into its 1 (004521.8 read 00452?). A bottom
//     bar runs back further, the width of its digit.
//   - the cluster is a 1 (narrower than a digit), the ink of it within
//     reach of b is its upper bar, not at b's rows, and a point (one of
//     points) stands between its lower bar and b. That point is returned:
//     it is no bar of the 1 it stands under (attachDots).
func pointApart(m bitmap, last []blob, b blob, points []blob, join, inkTop, inkH int) (blob, bool) {
	fInk := float64(inkH)
	inkBot := inkTop + inkH - 1
	big := colonDotMaxFrac * fInk
	from := b.x0 - join - 1
	x0 := math.MaxInt
	for _, e := range last {
		x0 = min(x0, e.x0)
	}
	lo, hi := math.MaxInt, math.MinInt
	top := math.MaxInt // the highest top of the bars that ink is in
	var runs, rows []int
	for _, e := range last {
		if e.x1 < from {
			continue
		}
		top = min(top, e.y0)
		for y := e.y0; y <= e.y1; y++ {
			for x := e.x1; x >= max(from, e.x0); x-- {
				if !m.at(x, y) {
					continue
				}
				lo, hi = min(lo, y), max(hi, y)
				rows = append(rows, y)
				run := 0
				for xx := x; xx >= x0 && m.at(xx, y); xx-- {
					run++
				}
				runs = append(runs, run)
				break
			}
		}
	}
	if hi < lo {
		return blob{}, false
	}
	// The corner: b's own ink along its near edge comes within a sliver of
	// that ink's rows. A 1's top leaning out over the next digit's lower
	// bars ends rows above them.
	meets := false
	for y := b.y0; y <= b.y1 && !meets; y++ {
		edge := false
		for x := b.x0; x <= min(b.x1, b.x0+join) && !edge; x++ {
			edge = m.at(x, y)
		}
		if !edge {
			continue
		}
		for _, r := range rows {
			if absInt(r-y) <= join {
				meets = true
				break
			}
		}
	}
	// Joined to its digit's foot: the bar it is in runs on above it, by
	// more than the dot is tall. A mark standing on its own after the digit
	// (the stem of a unit's k) is no point of it.
	if meets && float64(hi-lo+1) <= big && hi >= inkBot-join && float64(lo-inkTop) > 0.5*fInk &&
		float64(median(runs)) <= big && top < lo-(hi-lo+1) {
		return blob{}, true
	}
	// The cluster is a 1 and what reaches out is its upper bar, leaning,
	// in the upper half of the row: not a digit's top bar, whose bottom bar
	// may be the dot (a small 0's bars are no bigger than a point), and not
	// its lower bar, which would stand against b with nothing between.
	x1 := math.MinInt
	for _, e := range last {
		x1 = max(x1, e.x1)
	}
	if float64(x1-x0+1) >= wideCellFrac*fInk || float64(hi-lo+1) < 0.2*fInk || float64(hi-inkTop) > 0.5*fInk {
		return blob{}, false
	}
	for _, p := range points {
		if p.x0 <= x0 || p.x1 >= b.x0 || p.y0 > b.y1+join || p.y1 < b.y0-join || p.y1 < inkBot-join {
			continue
		}
		clear := true
		for _, e := range last {
			if e.y0 <= p.y1 && p.y0 <= e.y1 && p.cx() <= float64(e.x1) {
				clear = false
			}
		}
		if clear {
			return p, true
		}
	}
	return blob{}, false
}

// tailPieceFrac: ink after the last digit at least this share of the
// digits' height, standing on their baseline, is a digit the threshold
// broke: the smallest digit after a point (smallTenthsMinFrac). Under
// smallDigitFrac of it: ink as tall as the digits that the row dropped is
// a line (the rim of the window), not a digit.
const tailPieceFrac = smallTenthsMinFrac

// tailGapFrac: and it starts no further than this share of the digits'
// height after the last of them: a space between digits with a point in
// it.
const tailGapFrac = 0.5

// tailRow measures a reading's row for withTailPiece and withTailCell: the
// right edge of its ink, and its digits' median height, baseline and the
// space between one digit's ink and the next one's. A 1 lights only its
// right bars, so the space before it is the width of a digit's left half
// too, and a pair ending in a 1 is left out of that space: the seiko's
// 21.1, small, stood 9 pixels between the 2 and the 1 and 7 between the 1
// and its tenths, a point between them.
func tailRow(glyphs []glyph) (right, h, bot, gap int) {
	var hs, bots, gaps []int
	right = math.MinInt
	prev := -1
	for i, gl := range glyphs {
		right = max(right, gl.ink.Max.X)
		if gl.numeral() {
			hs = append(hs, gl.ink.Dy())
			bots = append(bots, gl.ink.Max.Y)
			if prev >= 0 && prev == i-1 && gl.ch != '1' {
				gaps = append(gaps, gl.ink.Min.X-glyphs[prev].ink.Max.X)
			}
			prev = i
		}
	}
	return right, median(hs), median(bots), median(gaps)
}

// withTailPiece ends best with a '?' when a piece of ink the row dropped
// stands right after its last digit, on the digits' baseline, at least
// tailPieceFrac of their height and under smallDigitFrac: a smaller digit
// too broken or too faint for one (the tenths of 23.5 on a camera's
// sub-stream, blurred into one blob), which dropped would leave a confident
// shorter number (23). It stands at least as far off as the digits stand
// from each other (a point stood between): a unit's letters printed
// after a meter's digits stand closer (000000kWh), or higher (°C), or
// further off. A speck is shorter; a sliver (a line, the edge of the
// window) is thinner than a fifth of its height. What lies on the box's
// right edge is what the box cut, which withCutEdges judges; w is the
// crop's width.
func withTailPiece(best reading, w int) reading {
	n := len(best.glyphs)
	if n == 0 || !best.glyphs[n-1].numeral() {
		return best
	}
	right, h, bot, gap := tailRow(best.glyphs)
	if h <= 0 {
		return best
	}
	foot := max(2, int(math.Round(0.1*float64(h))))
	for _, d := range best.dropped {
		if d.Min.X-right < gap || float64(d.Min.X-right) > tailGapFrac*float64(h) || d.Max.X >= w-cutSliverPx ||
			float64(d.Dy()) < tailPieceFrac*float64(h) || float64(d.Dy()) >= smallDigitFrac*float64(h) ||
			d.Dx() < 2 || 5*d.Dx() < d.Dy() || absInt(d.Max.Y-bot) > foot {
			continue
		}
		best.glyphs = append(best.glyphs, glyph{ch: '?', conf: unsureConf, x0: d.Min.X, x1: d.Max.X - 1, x: float64(d.Min.X+d.Max.X) / 2, ink: d})
		best.score -= 100
		return best
	}
	return best
}

// withTailCell ends cur, the reading a threshold level won with, with a
// '?' when another level of the same polarity read a cell (a digit or a
// '?') right after cur's last digit where cur read nothing: standing on
// the digits' baseline, at least tailPieceFrac of their height, and as far
// after the last digit as withTailPiece's piece. A small, blurred display
// leaves its tenths digit too faint for the tight threshold that reads the
// big digits best (a thermometer's 22.3 read a confident 22 there, and the
// loose threshold, which ran the big digits together, read the 3), or
// runs it into a unit stacked over it into a blob as tall as the digits
// (22.0 under a °C read 22). w is the crop's width; a cell on the box's
// right edge is what the box cut (withCutEdges).
func withTailCell(cur reading, levels []reading, w int) reading {
	n := len(cur.glyphs)
	if n == 0 || !cur.glyphs[n-1].numeral() {
		return cur
	}
	right, h, bot, gap := tailRow(cur.glyphs)
	if h <= 0 {
		return cur
	}
	foot := max(2, int(math.Round(0.1*float64(h))))
	for _, l := range levels {
		for _, o := range l.glyphs {
			d := o.ink
			if o.ch != '?' && !o.numeral() || d.Min.X-right < max(0, gap) || float64(d.Min.X-right) > tailGapFrac*float64(h) ||
				d.Max.X >= w || float64(d.Dy()) < tailPieceFrac*float64(h) ||
				d.Dx() < 2 || 5*d.Dx() < d.Dy() || absInt(d.Max.Y-bot) > foot {
				continue
			}
			cur.glyphs = append(slices.Clone(cur.glyphs), glyph{ch: '?', conf: unsureConf, x0: o.x0, x1: o.x1, x: o.x, ink: d})
			cur.score -= 100
			cur.tail = d
			return cur
		}
	}
	return cur
}

// keepTail ends best with withTailCell's '?' again when a reading that
// replaced the one it was found in (the flattened crop's, a window's)
// ends in a digit before tail, the cell's ink, and read nothing there.
// That reading's levels didn't show the cell, which says nothing against
// the level that did: a flattened read of a thermometer's 22.3 lost the
// small 3 as the tight threshold had.
func keepTail(best reading, tail image.Rectangle) reading {
	n := len(best.glyphs)
	if tail.Empty() || n == 0 || !best.glyphs[n-1].numeral() {
		return best
	}
	for _, gl := range best.glyphs {
		if gl.ink.Max.X > tail.Min.X {
			return best
		}
	}
	best.glyphs = append(slices.Clone(best.glyphs), glyph{ch: '?', conf: unsureConf, x0: tail.Min.X, x1: tail.Max.X - 1, x: float64(tail.Min.X+tail.Max.X) / 2, ink: tail})
	best.score -= 100
	return best
}

// doubtElsewhere turns into '?' the last digit of cur, the reading a
// threshold level won with, when it read it below UnsureDigit with nothing
// else it could be (so the text would show it) and another level of the
// same polarity saw it as more than one thing: two cells or more inside its
// ink, one of them a digit read surely; or, for a digit other than a 1
// narrower than the rest (a small tenths), a '?' or another digit over at
// least half of its ink. A digit
// that weak is the one shape a smudge of bars came nearest. The seiko's 1
// run into its small tenths read a 6 at 11 where the tight level read the 1
// at 100 and the tenths apart (21.6 read 26); a thermometer's small 0 run
// into the °C over it read a 6 at 33 and a 7 at 11 where the other level
// read '?' (22.0 read 22.6 and 22.7). A full-size digit another level reads
// '?' is left as read: a meter's last 0 at 11 was right (74590). So is a
// weak digit before the last: on the probes a glare or a shadow over one
// digit of a row (the 3 of 1234, the 0 of 0.39) left it weak and right,
// where the other level read it '?'; the ones these rules are for end the
// reading.
//
// The digit turns '?' and nothing else changes: the score the level won
// with stands, since a reading that lost to it can be further off. And
// only for dark digits on a light ground: on an LED, glow at the loose
// level reads cells the tight one doesn't, and the probes lost dozens of
// right readings to it.
func doubtElsewhere(cur reading, levels []reading) reading {
	if !cur.dark {
		return cur
	}
	wide := 0
	for _, g := range cur.glyphs {
		if g.numeral() && g.ch != '1' && g.conf >= UnsureDigit {
			wide = max(wide, g.ink.Dx())
		}
	}
	i := len(cur.glyphs) - 1
	if i < 0 {
		return cur
	}
	g := cur.glyphs[i]
	if !g.numeral() || g.conf >= UnsureDigit || g.unsure() {
		return cur
	}
	narrow := g.ch != '1' && float64(g.ink.Dx()) < smallDigitFrac*float64(wide)
	for _, l := range levels {
		inside, sure, other := 0, false, false
		for _, o := range l.glyphs {
			if !o.digit() {
				continue
			}
			if o.ink.Min.X >= g.ink.Min.X-1 && o.ink.Max.X <= g.ink.Max.X+1 {
				inside++
				sure = sure || o.numeral() && o.conf >= confOK && !o.unsure()
			}
			// Over at least half of g's ink or of its own, and no wider
			// than two of g: a cell run across the row says nothing
			// about one digit in it.
			ov := min(o.ink.Max.X, g.ink.Max.X) - max(o.ink.Min.X, g.ink.Min.X)
			if o.ch != g.ch && 2*ov >= min(o.ink.Dx(), g.ink.Dx()) && o.ink.Dx() < 2*g.ink.Dx() {
				other = true
			}
		}
		if !(inside >= 2 && sure) && !(narrow && other) {
			continue
		}
		cur.glyphs = slices.Clone(cur.glyphs)
		cur.glyphs[i].ch, cur.glyphs[i].conf, cur.glyphs[i].alt, cur.glyphs[i].doubted = '?', unsureConf, 0, true
		return cur
	}
	return cur
}

// withEdgeJoined turns into '?' the last digit of best when its ink runs
// into the box's right edge, reaches under the row's foot by a stroke or
// more, and is wider than any other digit but a 1 by a stroke or more: a
// digit run together with what lies past it at the box's edge (the rim of
// the window), read as the digit their bars come nearest. A VW odometer's
// 6 at the box's edge, joined to the window's rim beside and under it,
// read an 8 (105616 read 105618). A digit the box is only tight on is as
// wide as the rest. One joined to something over it is left as read: a
// multimeter's 6, run into the glare over it at the box's corner, still
// read right (4.96), and a mark over a cell lights no bar inside it. w is
// the crop's width.
func withEdgeJoined(best reading, w int) reading {
	last := -1
	var bots, hs []int
	wide := 0
	for i, gl := range best.glyphs {
		if gl.numeral() {
			if last >= 0 {
				p := best.glyphs[last]
				bots, hs = append(bots, p.ink.Max.Y), append(hs, p.ink.Dy())
				if p.ch != '1' {
					wide = max(wide, p.ink.Dx())
				}
			}
			last = i
		}
	}
	if last < 0 || len(hs) == 0 || wide == 0 || best.glyphs[last].ink.Max.X < w {
		return best
	}
	d := best.glyphs[last].ink
	stroke := max(2, median(hs)/7)
	if d.Dx() < wide+stroke || d.Max.Y < median(bots)+stroke {
		return best
	}
	best.score -= 100 + best.glyphs[last].conf
	best.glyphs = slices.Clone(best.glyphs)
	best.glyphs[last].ch, best.glyphs[last].conf, best.glyphs[last].alt = '?', unsureConf, 0
	return best
}
