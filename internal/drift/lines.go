package drift

import (
	"image"
	"math"
	"sort"
)

// linePitch is the pitch, in frame pixels, of lines of text in area: rows
// of characters with gaps between them, as a console or a log shows. It
// is 0 when the rows aren't regular lines.
//
// Each row's mean horizontal-gradient energy (text has many vertical
// strokes; the gap between lines has none) gives a profile down the area.
// Less its slow trend (the display's own shape, light falloff), that
// profile repeats at the line pitch: its autocorrelation has a clear peak
// there, and the second and third periods line up too. Half a period away
// a line and a gap are opposite, so the profile is uncorrelated or
// opposite there; a JPEG's 8 px block grid repeats at every lag that is a
// multiple of 8, the half period of a 16 px pitch included, and is turned
// down by that test. Round 6's 75 seven-segment photos give no pitch.
func linePitch(img image.Image, area image.Rectangle) float64 {
	w, h := area.Dx(), area.Dy()
	if w < 16 || h < 32 {
		return 0
	}
	g, _ := grayGrid(img, area.Min, 1, w, h)
	p := make([]float64, h)
	for j := 0; j < h; j++ {
		var s float64
		n := 0
		for i := 0; i+1 < w; i++ {
			a, b := g[j*w+i], g[j*w+i+1]
			if isNaN(a) || isNaN(b) {
				continue
			}
			s += math.Abs(float64(b - a))
			n++
		}
		if n > 0 {
			p[j] = s / float64(n)
		}
	}
	pitch := profilePitch(p)
	// Lines close together, with a gap of a few pixels between them (a
	// small font, or one seen from afar): each line's own energy, long
	// line or short, outweighs the gaps, and the profile's period is lost,
	// or found only at three lines. With the profile clipped at its median
	// every line is as strong as the next and the gaps stand out. Only
	// taken when the plain profile found nothing, or a multiple of it:
	// clipped, lines far apart (where text is under half the rows) lose
	// their period instead. On round 6's 99 photos the clipped profile
	// finds no pitch at all.
	if c := profilePitch(clipAtMedian(p)); c > 0 && (pitch == 0 || multipleOf(pitch, c)) {
		return c
	}
	return pitch
}

// clipAtMedian is p with every value over its median brought down to it.
func clipAtMedian(p []float64) []float64 {
	s := append([]float64(nil), p...)
	sort.Float64s(s)
	m := s[len(s)/2]
	q := make([]float64, len(p))
	for j, v := range p {
		q[j] = math.Min(v, m)
	}
	return q
}

// multipleOf says whether pitch is two or three times c, give or take
// half a pixel each time.
func multipleOf(pitch, c float64) bool {
	for k := 2.0; k <= 3; k++ {
		if math.Abs(pitch-k*c) <= 0.5*k {
			return true
		}
	}
	return false
}

// profilePitch is the period of a profile (see linePitch), or 0.
func profilePitch(p []float64) float64 {
	h := len(p)
	// The slow trend out: each value less the mean of those around it.
	hw := min(100, h/3)
	q := make([]float64, h)
	for j := range p {
		a, b := max(0, j-hw), min(h-1, j+hw)
		var m float64
		for k := a; k <= b; k++ {
			m += p[k]
		}
		q[j] = p[j] - m/float64(b-a+1)
	}
	p = q
	var den float64
	for j := range p {
		den += p[j] * p[j]
	}
	if den == 0 {
		return 0
	}
	ac := func(lag int) float64 {
		var s float64
		for j := 0; j+lag < h; j++ {
			s += p[j] * p[j+lag]
		}
		return s / den * float64(h) / float64(h-lag)
	}
	maxL := min(h/4, 80)
	if maxL < 7 {
		return 0
	}
	r := make([]float64, maxL+2)
	for lag := 1; lag <= maxL+1 && lag < h; lag++ {
		r[lag] = ac(lag)
	}
	best, bl := 0.0, 0
	for lag := 10; lag <= maxL; lag++ {
		if r[lag] > r[lag-1] && r[lag] >= r[lag+1] && r[lag] > best {
			best, bl = r[lag], lag
		}
	}
	if bl == 0 || best < 0.45 {
		return 0
	}
	// The fundamental: the smallest local peak nearly as high.
	for lag := 10; lag < bl; lag++ {
		if r[lag] > r[lag-1] && r[lag] >= r[lag+1] && r[lag] >= 0.85*best {
			bl, best = lag, r[lag]
			break
		}
	}
	// Lines repeat: the second and third periods line up too.
	if 3*bl > maxL+1 {
		r = append(r, make([]float64, 3*bl+2-len(r))...)
		for lag := maxL + 2; lag <= 3*bl+1 && lag < h; lag++ {
			r[lag] = ac(lag)
		}
	}
	if 3*bl >= h || r[2*bl] < 0.3 || r[3*bl] < 0.2 {
		return 0
	}
	// Half a period away, a line and a gap: not alike.
	if r[(bl+1)/2] > 0.5*best || r[bl/2] > 0.5*best {
		return 0
	}
	den2 := r[bl-1] - 2*r[bl] + r[bl+1]
	f := 0.0
	if den2 < 0 {
		f = math.Max(-0.5, math.Min(0.5, 0.5*(r[bl-1]-r[bl+1])/den2))
	}
	return float64(bl) + f
}
