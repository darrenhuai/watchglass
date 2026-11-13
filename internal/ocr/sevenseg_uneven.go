package ocr

import "sort"

// A clean reading under uneven light. withFlatLight only reads the
// flattened crop when the crop as it is reads with doubt, and most of the
// wrong numbers a reflective LCD gives under a deep light falloff or a
// shadow never get there: the crop as it is reads cleanly, having dropped
// the digits in the dark end (852 read 8), lit the unlit segments there
// (45 read 49) or lost a point (0.39 read 039). So a clean reading of
// dark digits whose light is uneven (unevenRatio) is read flattened as
// well, and where the flattened read surely reads otherwise the clean
// reading gets a '?': doubted, never replaced.
//
// Dark digits only. On a light-on-dark display the strip measure sees the
// lit bars, which differ across any reading, and doubting there lost
// hundreds of exact reads on the probe.

// unevenRatio: the light is uneven when the brightest of four upright
// strips is this many times the darkest. At 2.0 the doubt also took a
// right 23.5 under a diagonal shadow to ?3.5; at 2.5 it lost no exact
// read on the probes.
const unevenRatio = 2.5

// unevenDoubt switches the rule on. A variable, not a constant, so a
// measurement can turn it off: it costs a second, flattened read on every
// uneven crop.
var unevenDoubt = true

// uneven reports whether the crop's light differs across it by
// unevenRatio or more: the 90th percentile of the pixels in each of four
// upright strips, the ground of an LCD, brightest over darkest.
func uneven(g grayImg) bool {
	if g.w < 8 || g.h < 4 {
		return false
	}
	const n = 4
	var hist [n][256]int
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			hist[x*n/g.w][g.pix[y*g.w+x]]++
		}
	}
	lo, hi := 1e9, 0.0
	for i := range hist {
		tot := 0
		for _, c := range hist[i] {
			tot += c
		}
		acc, p := 0, 0
		for v, c := range hist[i] {
			acc += c
			if 10*acc >= 9*tot {
				p = v
				break
			}
		}
		lo, hi = min(lo, float64(p+1)), max(hi, float64(p+1))
	}
	return hi/lo >= unevenRatio
}

// inkOverlapX is overlapX on the glyphs' ink: the columns of a glyph's
// cell are in the frame of the crop it was read in (the display window
// findWindow found, the region withFlatLight flattened), its ink in the
// crop's own (offset, toCrop), so two readings of one crop are compared
// by their ink.
func inkOverlapX(a, b glyph) bool {
	o := min(a.ink.Max.X, b.ink.Max.X) - max(a.ink.Min.X, b.ink.Min.X)
	return o > 0 && 2*o >= min(a.ink.Dx(), b.ink.Dx())
}

// doubtWhereFlatDiffers: best read cleanly, r is the flattened crop's
// reading. Each of best's glyphs that r surely reads otherwise at that
// place turns '?', and a sure digit r reads where best has none, or a
// point or colon best lacks, adds a '?' there: a lost point is a number a
// hundred times off. r's own doubt, or nothing at a place, is no evidence.
func doubtWhereFlatDiffers(r, best reading) reading {
	if len(r.glyphs) == 0 || spelled(r) == spelled(best) {
		return best
	}
	out := best
	out.glyphs = append([]glyph(nil), best.glyphs...)
	for i, b := range out.glyphs {
		other := false
		for _, f := range r.glyphs {
			if inkOverlapX(f, b) && f.ch != '?' && !f.unsure() && f.conf >= confOK {
				if f.ch == b.ch {
					other = false
					break
				}
				other = other || f.digit() == b.digit()
			}
		}
		if other {
			out.glyphs[i].ch, out.glyphs[i].conf, out.glyphs[i].alt = '?', unsureConf, 0
			out.score -= 100 + b.conf
		}
	}
	for _, f := range r.glyphs {
		if f.ch == '?' || f.unsure() || f.conf < confOK {
			continue
		}
		hit := false
		for _, b := range best.glyphs {
			if f.digit() && (inkOverlapX(f, b) || f.ink.Overlaps(b.ink)) {
				hit = true
				break
			}
			if !f.digit() && b.ch == f.ch && f.ink.Inset(-max(2, f.ink.Dx())).Overlaps(b.ink) {
				hit = true
				break
			}
		}
		if !hit {
			out.glyphs = append(out.glyphs, glyph{ch: '?', conf: unsureConf, x0: f.x0, x1: f.x1, x: f.x, ink: f.ink})
			out.score -= 100
		}
	}
	if len(out.glyphs) > len(best.glyphs) {
		// By the ink, which both readings have in the crop's frame.
		sort.SliceStable(out.glyphs, func(i, j int) bool {
			a, b := out.glyphs[i].ink, out.glyphs[j].ink
			return a.Min.X+a.Max.X < b.Min.X+b.Max.X
		})
	}
	return out
}
