package ocr

import (
	"math"
	"sort"
)

// A unit sign over a small digit. Many thermometers and scales print the
// tenths smaller than the rest, standing on the same baseline, with the
// unit ("°C", "g") above them in the room the smaller digit leaves. The
// sign and the digit share columns, so clusterBars, which groups ink by
// columns, folds them into one glyph as tall as the others, and its probes
// read the sign as the digit's top bars: 28.8 read 28.?. splitStacked
// takes such a sign off its digit. A cluster is split at a band of empty
// rows across it when
//
//   - what lies below is a digit of its own: at least tallCellFrac of the
//     row tall, and shaped like the row's full-size digits, no wider for
//     its height than stackAspectRatio times theirs (their median). The lower half of a
//     digit is twice as wide for its height, and read alone it can spell
//     another digit (the lower half of a 4 is a 7, of an 8 a 0);
//   - what lies above is small, at most aboveMarkFrac of the row, and ends
//     clear above the digit;
//   - what lies above is not the digit's own top bar standing a gap
//     above its side bars, as on a thin "7": the digit below has its own
//     bar across its top, or the piece above is not one flat bar over it;
//   - and the cut is what makes a digit of the cluster: read whole it is
//     no digit (or not a sure one), read alone, at its own height and
//     stroke, what lies below is. An italic font's segments leave a band
//     of empty rows across a "3" or a "2" between its upper and lower
//     halves, and those read whole.
//
// The sign goes into the reading's marks (left out, as a degree sign is)
// and the digit is read in a cell of its own height.
//
// A 1 under the sign is too narrow for that test, and a slanted digit under
// it may not read alone, so a cluster right after a decimal point is also
// split where a degree sign plainly stands over a digit (signOver): over a
// 1 the sign is cut off as above (a thermometer's 21.1 read 21.7, the °C
// lighting the 7's top bars). Over anything else that doesn't read whole
// as a sure digit, the sign stays, and where the two are laid out as one
// narrow cell, the cell reads '?' (unread): it reads as a 1 otherwise, and
// 25.7 read 25.1.
func splitStacked(m bitmap, clusters, bars, points []blob, inkH int, wk *work) (_, units, unread []blob) {
	fInk := float64(inkH)
	members := func(c blob) []blob {
		var mem []blob
		for _, b := range bars {
			if b.x0 >= c.x0 && b.x1 <= c.x1 && b.y0 >= c.y0 && b.y1 <= c.y1 {
				mem = append(mem, b)
			}
		}
		return mem
	}
	// The full-size digits' width over height. A cluster that may be a
	// sign over a smaller digit is no measure while another digit is: in a
	// row of two full-size digits and a 1 (21.0) the sign and the tenths
	// under it, narrower than a digit, were half the measure, and judged
	// against themselves the tenths were too wide to come apart. Nor is a
	// cluster wider than a row height, which is digits run together.
	var aspects, stacked []float64
	for _, c := range clusters {
		if float64(c.h()) >= smallDigitFrac*fInk && float64(c.w()) >= wideCellFrac*fInk {
			a := float64(c.w()) / float64(c.h())
			if _, _, ok := stackCut(m, members(c), fInk); ok {
				stacked = append(stacked, a)
			} else if a <= cellMaxAspect {
				aspects = append(aspects, a) // wider is digits run together
			}
		}
	}
	if len(aspects) == 0 {
		aspects = stacked
	}
	if len(aspects) == 0 {
		return clusters, nil, nil // nothing to tell a smaller digit by
	}
	// Digits run together (a pair the glow joined) are no measure: the
	// median is taken over those no wider than runTogetherFrac times the
	// narrowest.
	sort.Float64s(aspects)
	n := 1
	for n < len(aspects) && aspects[n] < runTogetherFrac*aspects[0] {
		n++
	}
	maxAspect := stackAspectRatio * aspects[n/2]
	out := clusters[:0:0]
	stroke := -1
	for _, c := range clusters {
		up, down, ok := stackCut(m, members(c), fInk)
		ok = ok && float64(down.w()) <= maxAspect*float64(down.h())
		if ok {
			if stroke < 0 {
				stroke = strokeEstimate(m, clusters, inkH, wk)
			}
			if ch, conf := trialRead(m, c, stroke); ch >= '0' && ch <= '9' && conf >= confOK {
				ok = false // a digit as it stands
			}
		}
		if ok {
			own := strokeEstimate(m, []blob{down}, down.h(), wk)
			if ch, conf := trialRead(m, down, own); ch < '0' || ch > '9' || conf < confOK {
				ok = false // nor a digit cut
			}
		}
		if !ok && afterPoint(c, clusters, points, fInk) {
			var one bool
			if up, down, one, ok = signOver(m, members(c), fInk, wk); ok && !one {
				ok = false
				if stroke < 0 {
					stroke = strokeEstimate(m, clusters, inkH, wk)
				}
				if ch, conf := trialRead(m, c, stroke); ch < '0' || ch > '9' || conf < confOK {
					unread = append(unread, up)
				}
			}
		}
		if !ok {
			out = append(out, c)
			continue
		}
		out = append(out, down)
		units = append(units, up)
	}
	return out, units, unread
}

// trialRead classifies cluster c in a cell of its own, laid out as
// layoutCells lays out a full-width digit: reaching a stroke past its ink
// where it shows no bar across its top or bottom.
func trialRead(m bitmap, c blob, stroke int) (ch byte, conf float64) {
	reach := stroke + max(1, int(math.Round(reachFrac*float64(stroke))))
	k := cell{c: c, x0: c.x0, x1: c.x1, y0: c.y0, y1: c.y1, wide: true, tall: true}
	if !barAcross(m, c, c.y0, min(c.y1, c.y0+max(1, stroke/2)-1)) {
		k.y0 -= reach
	}
	if !barAcross(m, c, max(c.y0, c.y1-max(1, stroke/2)+1), c.y1) {
		k.y1 += reach
	}
	minRun := max(1, int(math.Round(probeMinRunFrac*float64(k.y1-k.y0+1))))
	ch, conf, _, _, blank := classify(m, k, stroke, minRun)
	if blank {
		return '?', 0
	}
	return ch, conf
}

// stackCut finds the lowest band of empty rows across a cluster's bars
// that leaves a small sign above and a digit below (see splitStacked).
func stackCut(m bitmap, mem []blob, fInk float64) (up, down blob, ok bool) {
	if len(mem) < 2 {
		return blob{}, blob{}, false
	}
	sort.Slice(mem, func(i, j int) bool { return mem[i].y0 < mem[j].y0 })
	// Walk down the bars by their tops; a cut lies after bar i when every
	// bar so far ends above the next one's top.
	reach := mem[0].y1
	for i := 1; i < len(mem); i++ {
		if mem[i].y0 <= reach {
			reach = max(reach, mem[i].y1)
			continue
		}
		u, d := mem[0], mem[i]
		for _, b := range mem[1:i] {
			u = u.merge(b)
		}
		for _, b := range mem[i+1:] {
			d = d.merge(b)
		}
		reach = max(reach, mem[i].y1)
		if float64(u.h()) > aboveMarkFrac*fInk || float64(d.h()) < tallCellFrac*fInk ||
			float64(d.w()) < wideCellFrac*min(fInk, float64(d.h())/smallDigitFrac) {
			continue
		}
		// The digit's own top bar, a gap above its side bars: one flat
		// piece over the digit's columns, with no bar across the top of
		// what is below.
		topBar := i == 1 && u.w() >= 2*u.h() && 2*(min(u.x1, d.x1)-max(u.x0, d.x0)+1) >= d.w()
		if topBar && !barAcross(m, d, d.y0, min(d.y1, d.y0+max(1, u.h())-1)) {
			continue
		}
		up, down, ok = u, d, true
	}
	return up, down, ok
}

// smallDigitFrac: a cluster shorter than this share of the row's ink is a
// smaller digit (a thermometer's tenths, a superscript unit digit), judged
// wide or narrow against its own height rather than the row's. A "1" of a
// fat font, a stroke short of the row at either end, is still taller.
const smallDigitFrac = 0.8

// stackAspectRatio: a smaller digit under a unit sign is at most this many
// times as wide for its height as the row's full-size digits (the median of
// them). Drawn smaller, a digit keeps its shape.
const stackAspectRatio = 1.25

// sizeRef is the height cluster c's width is judged against: the row's ink
// height, or a smaller digit's own height over smallDigitFrac. A cluster
// at least wideCellFrac of it wide is a full-width digit, narrower a "1".
// The digit's height is its ink's plus reach where it shows no bar across
// its top or bottom, as its cell is laid out: a "4" or a "7" of a fat font
// stops a stroke short of the row and is no smaller digit. A cluster too
// short for a digit (a minus, a speck) is judged against the row.
//
// A "1" is judged against the row too: a single bar (loneBar) at least
// fullOneFrac of the row tall that stops short of the row's top and of its
// foot by no more than a "1" does (smallTopStrokes). Across the middle
// columns of its top and bottom rows is its own bar, which barAcross takes
// for a top and a bottom bar: such a "1" counted as a smaller digit, two
// thirds of the row. On a slanted display the lean widens its bar's box past
// wideCellFrac of that, and laid out as a full-width digit with no left
// side, the top of the leaning bar lit the top bar's probes: 12.3 read 72.3.
// A smaller "1" stands on the baseline with its top well under the row's,
// and is judged as before.
func sizeRef(m bitmap, c blob, inkTop, inkH, stroke, reach int) float64 {
	fInk := float64(inkH)
	if float64(c.h()) < tallCellFrac*fInk {
		return fInk
	}
	short := smallTopStrokes * float64(stroke)
	if float64(c.h()) >= fullOneFrac*fInk && float64(c.y0-inkTop) <= short && float64(inkTop+inkH-1-c.y1) <= short && loneBar(m, c, stroke) {
		return fInk
	}
	h := c.h()
	if !barAcross(m, c, c.y0, min(c.y1, c.y0+max(1, stroke/2)-1)) {
		h += reach
	}
	if !barAcross(m, c, max(c.y0, c.y1-max(1, stroke/2)+1), c.y1) {
		h += reach
	}
	return min(fInk, float64(h)/smallDigitFrac)
}

// fullOneFrac: a full-size "1" runs the row's height less a stroke and a
// gap at either end, two thirds of it or more. A colon whose dots glowed
// into one blob at a loose threshold is a single bar too, about half the
// row tall, and read as a "1" it took the colon's place (1:15 read 1115.).
const fullOneFrac = 0.6

// loneBarStep: from one row of a lone bar to the next, either end of its
// ink moves at most this many px or half a stroke, whichever is more,
// besides what the steepest lean the decoder corrects (shearMax) moves it
// over the rows between them. Blur and noise leave a bar's edges a pixel or
// so ragged and round its ends off (by more pixels in an enlarged crop). A
// digit's top, middle or bottom bar reaches half a digit's width past the
// side bar it meets.
const loneBarStep = 2

// loneBarOdd: a lone bar may break the rule on this share of its rows, one
// row at least. A speck of noise beside the bar, or in the gap between its
// two bars, is a second run of ink or an end that jumps on a row or two:
// 123 under heavy noise read 723. Every other digit breaks it on far more
// rows: a 7 on every row under its top bar, a 4 on every row its two upper
// side bars cross.
const loneBarOdd = 0.1

// loneBar reports whether cluster c is a single bar, upright or leaning,
// as the two bars of a "1" are, a gap of blank rows between them or not:
//   - no row holds a run of ink wider than two strokes;
//   - each row holds one run, whose ends follow those of the last such row
//     above it (loneBarStep). Where a bar ends (a row next to a blank row
//     or the box's edge) it may be rounded off, narrower than a stroke, and
//     the row next to it wider by the difference. So may the last row of a
//     1's upper bar and the next row past the gap under it, both ends of a
//     bar: flattened under heavy noise, a 1's upper bar tapered to a pixel
//     over the gap, the row past it was a step and a half off, and 2713
//     read 2773;
//   - the middles of its rows stand on one straight line (below).
//
// Every other digit has rows with two runs of ink (its side bars), a top,
// middle or bottom bar wider than a bar is thick, or rows where such a bar
// ends well clear of the side bar it meets. A few odd rows are noise
// (loneBarOdd), and don't move where the next row is expected.
func loneBar(m bitmap, c blob, stroke int) bool {
	type run struct{ y, x0, x1, n int }
	var rows []run
	maxRun := 2*stroke + loneBarStep
	for y := c.y0; y <= c.y1; y++ {
		r := run{y: y, x0: 0, x1: -1} // the row's widest run, and how many
		for x := c.x0; x <= c.x1; {
			if !m.at(x, y) {
				x++
				continue
			}
			x0 := x
			for x <= c.x1 && m.at(x, y) {
				x++
			}
			if x-x0 > maxRun {
				// A top, middle or bottom bar: no noise is that wide.
				return false
			}
			if r.n++; x-1-x0 > r.x1-r.x0 {
				r.x0, r.x1 = x0, x-1
			}
		}
		if r.n == 0 {
			continue
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return false
	}
	// A bar is about as wide on every row, narrower only where its ends
	// are rounded off. A small 7 whose top bar blurred into its side bar
	// is one run a row too, its rows stepping along it, but on the top
	// bar's rows half again as wide as the bar or more (the 7 of 498873 at
	// 22 px, upright, read '?'). More such rows than noise makes (loneBarOdd)
	// are a digit's bar.
	var ws []int
	for _, r := range rows {
		if r.n == 1 {
			ws = append(ws, r.x1-r.x0+1)
		}
	}
	if len(ws) > 0 {
		bar, wide := median(ws), 0
		for _, w := range ws {
			if 2*w > 3*bar+2 {
				wide++
			}
		}
		if wide > max(1, int(loneBarOdd*float64(c.h()))) {
			return false
		}
	}
	first := func(i int) bool { return i == 0 || rows[i-1].y < rows[i].y-1 }
	last := func(i int) bool { return i == len(rows)-1 || rows[i+1].y > rows[i].y+1 }
	step := math.Max(loneBarStep, float64(stroke)/2)
	odd := max(1, int(loneBarOdd*float64(c.h())))
	prev := -1
	for i, r := range rows {
		ok := r.n == 1
		if ok && prev >= 0 {
			p := rows[prev]
			w, pw := r.x1-r.x0+1, p.x1-p.x0+1
			tip := 0
			if r.y == p.y+1 && (w < pw && last(i) || pw < w && first(prev)) || r.y > p.y+1 && last(prev) {
				tip = max(0, stroke-min(w, pw))
			}
			tol := step + shearMax*float64(r.y-p.y) + float64(tip)
			ok = math.Abs(float64(r.x0-p.x0)) <= tol && math.Abs(float64(r.x1-p.x1)) <= tol
		}
		if !ok {
			if odd--; odd < 0 {
				return false
			}
			continue
		}
		prev = i
	}
	if prev < 0 {
		return false
	}
	// The middles of the bar's rows stand on one straight line, at some
	// lean the decoder corrects, all but a few odd rows within a step of
	// it. A small, blurred 3, 5 or 8 is one run a row too, each row a
	// pixel or two off the one above, but its rows swing right along the
	// side bars and back left along the top, middle and bottom bars (the
	// leading 3 of 318139 at 22 px; a thermometer's small tenths 3 in a
	// photo, enlarged; a small 3 after the point in a fat font at 60 px).
	var ys, mids []float64
	for _, r := range rows {
		if r.n == 1 {
			ys = append(ys, float64(r.y))
			mids = append(mids, float64(r.x0+r.x1)/2)
		}
	}
	keep := len(mids) - max(1, int(loneBarOdd*float64(c.h())))
	if keep < 2 {
		return true
	}
	res := make([]float64, len(mids))
	for k := -loneBarLeans; k <= loneBarLeans; k++ {
		lean := shearMax * float64(k) / loneBarLeans
		for i := range mids {
			res[i] = mids[i] - lean*ys[i]
		}
		sort.Float64s(res)
		for i := 0; i+keep-1 < len(res); i++ {
			if res[i+keep-1]-res[i] <= step {
				return true
			}
		}
	}
	return false
}

// loneBarLeans: loneBar tries this many leans either side of upright, up
// to shearMax, for the line its rows' middles stand on.
const loneBarLeans = 15

// inkBesideCluster reports whether cell k holds more ink outside its
// cluster's box than a speck of half a stroke square: a bar the clustering
// left out of the digit (a 3 whose top, middle and bottom bars the
// threshold cut off from its side bars), which the probes rightly find lit.
func inkBesideCluster(m bitmap, k cell, stroke int) bool {
	limit := max(1, stroke*stroke/4)
	n := 0
	for y := max(0, k.y0); y <= min(m.h-1, k.y1); y++ {
		for x := max(0, k.x0); x <= min(m.w-1, k.x1); x++ {
			if m.at(x, y) && (x < k.c.x0 || x > k.c.x1 || y < k.c.y0 || y > k.c.y1) {
				if n++; n > limit {
					return true
				}
			}
		}
	}
	return false
}

// fullDigits reports whether the row shows a full-size digit: a cluster at
// least smallDigitFrac of the row tall and wideCellFrac of it wide. Only
// then is a shorter one a smaller digit; with none, the row's height is set
// by whatever is in the box, and a speck as tall as half of it is no digit.
func fullDigits(clusters []blob, fInk float64) bool {
	for _, c := range clusters {
		if float64(c.h()) >= smallDigitFrac*fInk && float64(c.w()) >= wideCellFrac*fInk {
			return true
		}
	}
	return false
}

// cellAspect is a cell's ink width against its size (see sizeRef): what
// tells digits run together from one digit, whatever size the digit is
// drawn. For full-size digits it is their width against the row's.
func cellAspect(k cell) float64 {
	return float64(k.c.w()) / math.Max(1, k.sizeRef)
}

// Two digits a sliver apart. clusterBars keeps two digits apart by their
// facing sides, but a "2" faces the digit after it with its upper right bar
// and that digit faces back with its lower left one ("22" on a small
// thermometer): no rows in common, so the pair, a sliver apart, was one
// glyph, read '?'. splitPairs splits a cluster that is as wide for its
// height as two digits at an empty column that leaves a digit's width on
// either side of it.
const (
	// pairMinAspect: a cluster at least this wide for its height may be
	// two digits; one digit, even a fat "0", is narrower.
	pairMinAspect = 0.85
	// pairPartMin, pairPartMax: each side of the cut is a full-width
	// digit, this wide for the cluster's height (a "1" is narrower, and
	// "10" run together stays one '?').
	pairPartMin = 0.35
	pairPartMax = 0.75
)

func splitPairs(m bitmap, clusters []blob) []blob {
	out := clusters[:0:0]
	for _, c := range clusters {
		h := float64(c.h())
		if float64(c.w()) < pairMinAspect*h {
			out = append(out, c)
			continue
		}
		// The empty column nearest the middle that leaves a digit on
		// either side.
		cut, best := -1, math.Inf(1)
		for x := c.x0 + 1; x < c.x1; x++ {
			empty := true
			for y := c.y0; y <= c.y1 && empty; y++ {
				empty = !m.at(x, y)
			}
			l, r := float64(x-c.x0), float64(c.x1-x)
			if !empty || l < pairPartMin*h || r < pairPartMin*h || l > pairPartMax*h || r > pairPartMax*h {
				continue
			}
			if d := math.Abs(float64(x) - c.cx()); d < best {
				cut, best = x, d
			}
		}
		if cut < 0 {
			out = append(out, c)
			continue
		}
		// Both sides as tall as the pair: two digits of the row. A piece
		// shorter than that is a bar or a mark run into one digit.
		// (An empty side has no height: its bounds are still the
		// sentinels inkIn starts from, which h() would wrap round.)
		l, r := inkIn(m, c, c.x0, cut-1), inkIn(m, c, cut+1, c.x1)
		if l.area == 0 || r.area == 0 || float64(l.h()) < smallDigitFrac*h || float64(r.h()) < smallDigitFrac*h {
			out = append(out, c)
			continue
		}
		out = append(out, l, r)
	}
	return out
}

// inkIn is the ink of cluster c between columns x0 and x1, as a blob.
func inkIn(m bitmap, c blob, x0, x1 int) blob {
	b := blob{x0: math.MaxInt, y0: math.MaxInt, x1: math.MinInt, y1: math.MinInt}
	for y := c.y0; y <= c.y1; y++ {
		for x := x0; x <= x1; x++ {
			if m.at(x, y) {
				if b.area == 0 {
					b.seed = y*m.w + x
				}
				b.x0, b.y0, b.x1, b.y1 = min(b.x0, x), min(b.y0, y), max(b.x1, x), max(b.y1, y)
				b.area++
			}
		}
	}
	return b
}

// signMinFrac, signGapFrac: the degree sign signOver takes off a digit is
// at least signMinFrac of the row tall, and a band of empty rows at least
// signGapFrac of the row (2 px at least) lies between it and the digit.
// A °C on the thermometers this was measured on (the Seiko, TFA and Hama
// photos) stands 25 to 40% of the row tall (aboveMarkFrac, 40%, is the
// most). Without the two limits the pieces of a small, broken digit stood
// over the rest of it like a sign: at 28 px 1:05 read 1:07 and 88.8 read
// 138.8.
const (
	signMinFrac = 0.25
	signGapFrac = 0.04
)

// signOver finds a degree sign over a smaller digit: a band of empty rows
// across the cluster's bars (mem) with, above it, a sign of two pieces side
// by side or more (a ring and a C), between signMinFrac and aboveMarkFrac of
// the row tall and two of the digit's strokes or more, and below it a
// digit's height of ink. A piece of the sign must enclose blank pixels, as
// the ring of a ° does (ringIn): cut off at its gap, the top half of an 8 or
// a 6 stood over the rest like a sign, two pieces side by side, and 386 read
// 311. one reports whether the ink below is a lone bar: a 1.
func signOver(m bitmap, mem []blob, fInk float64, wk *work) (up, down blob, one, ok bool) {
	if len(mem) < 3 {
		return blob{}, blob{}, false, false
	}
	sort.Slice(mem, func(i, j int) bool { return mem[i].y0 < mem[j].y0 })
	reach := mem[0].y1
	for i := 1; i < len(mem); i++ {
		if mem[i].y0 <= reach {
			reach = max(reach, mem[i].y1)
			continue
		}
		reach = max(reach, mem[i].y1)
		u, d := mem[0], mem[i]
		for _, b := range mem[1:i] {
			u = u.merge(b)
		}
		for _, b := range mem[i+1:] {
			d = d.merge(b)
		}
		if i < 2 || float64(u.h()) > aboveMarkFrac*fInk || float64(d.h()) < tallCellFrac*fInk {
			continue
		}
		if float64(u.h()) < signMinFrac*fInk || float64(d.y0-u.y1-1) < math.Max(2, signGapFrac*fInk) || !twoPieces(mem[:i]) {
			continue
		}
		own := strokeEstimate(m, []blob{d}, d.h(), wk)
		if u.h() < 2*own || !ringIn(m, mem[:i]) {
			continue
		}
		up, down, one, ok = u, d, loneBar(m, d, own), true
	}
	return up, down, one, ok
}

// afterPoint reports whether a lone point stands between cluster c and a
// full-size digit before it, at most pointGapFrac of the row from either:
// c is the digit after a decimal point. Only there is a sign taken off a
// digit by its shape alone; elsewhere the pieces of a slanted digit can
// look like one.
func afterPoint(c blob, clusters, points []blob, fInk float64) bool {
	for _, p := range points {
		if p.x1 >= c.x0 || float64(c.x0-p.x1) > pointGapFrac*fInk {
			continue
		}
		for _, o := range clusters {
			if o.x0 < p.x0 && float64(o.h()) >= smallDigitFrac*fInk && float64(p.x0-o.x1) <= pointGapFrac*fInk {
				return true
			}
		}
	}
	return false
}

// twoPieces reports whether the bars come apart side by side into two or
// more pieces, as the ring and the letter of a degree sign do: one piece
// with every other piece either right of it or no further right.
func twoPieces(mem []blob) bool {
	for _, a := range mem {
		left, right := true, false
		for _, b := range mem {
			if b.x0 > a.x1+1 {
				right = true
			} else if b.x1 > a.x1 {
				left = false
			}
		}
		if left && right {
			return true
		}
	}
	return false
}

// ringIn reports whether one of the pieces (blobs of m) encloses unlit
// pixels, as the ring of a degree sign does: blank pixels in its box that
// no path of blank pixels joins to the box's edge.
func ringIn(m bitmap, pieces []blob) bool {
	for _, b := range pieces {
		w, h := b.w(), b.h()
		if w < 3 || h < 3 {
			continue
		}
		seen := make([]bool, w*h)
		var stack []int
		push := func(x, y int) {
			if x < 0 || y < 0 || x >= w || y >= h || seen[y*w+x] || m.at(b.x0+x, b.y0+y) {
				return
			}
			seen[y*w+x] = true
			stack = append(stack, y*w+x)
		}
		for x := range w {
			push(x, 0)
			push(x, h-1)
		}
		for y := range h {
			push(0, y)
			push(w-1, y)
		}
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := p%w, p/w
			push(x+1, y)
			push(x-1, y)
			push(x, y+1)
			push(x, y-1)
		}
		for y := 1; y < h-1; y++ {
			for x := 1; x < w-1; x++ {
				if !seen[y*w+x] && !m.at(b.x0+x, b.y0+y) {
					return true
				}
			}
		}
	}
	return false
}
