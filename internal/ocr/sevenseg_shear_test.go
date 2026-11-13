package ocr

import (
	"image"
	_ "image/jpeg"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// shearEstimateRef is shearEstimate as v0.1.13 wrote it: every pass walks
// all the ink and divides each pixel's index by the width. The rewrite
// must give the same answer, bit for bit, on any bitmap: the decoder's
// readings depend on it.
func shearEstimateRef(m bitmap, wk *work) float64 {
	// v0.1.13 kept the lit pixels' indices in a work slice of their own;
	// litX stands in for it, so the benchmark compares like with like.
	lit := wk.litX[:0]
	for i, on := range m.on {
		if on {
			lit = append(lit, int32(i))
		}
	}
	wk.litX = lit
	if len(lit) < 2 {
		return 0
	}
	span := int(math.Ceil(shearMax*float64(m.h))) + 1
	if n := m.w + 2*span; cap(wk.counts) < n {
		wk.counts = make([]int, n)
	}
	if cap(wk.shifts) < m.h {
		wk.shifts = make([]int, m.h)
	}
	counts, shifts := wk.counts[:m.w+2*span], wk.shifts[:m.h]
	yc := m.h / 2
	sharp := func(s float64, step, ylo, yhi int) float64 {
		clear(counts)
		for y := range shifts {
			shifts[y] = min(2*span, max(0, int(math.Round(s*float64(y-yc)))+span))
		}
		for i := 0; i < len(lit); i += step {
			idx := int(lit[i])
			if y := idx / m.w; y < ylo || y > yhi {
				continue
			}
			counts[idx%m.w+shifts[idx/m.w]]++
		}
		var sum float64
		for _, c := range counts {
			sum += float64(c) * float64(c)
		}
		return sum
	}
	best := func(ylo, yhi int) float64 {
		step := max(1, len(lit)/20000)
		base := sharp(0, step, ylo, yhi)
		bestS, bestV := 0.0, base
		for s := -shearMax; s <= shearMax+1e-9; s += shearStep {
			if math.Abs(s) < shearStep/2 {
				continue
			}
			if v := sharp(s, step, ylo, yhi); v > bestV {
				bestV, bestS = v, s
			}
		}
		if bestS == 0 {
			return 0
		}
		base, bestV = sharp(0, 1, ylo, yhi), sharp(bestS, 1, ylo, yhi)
		for s := bestS - shearStep; s <= min(shearMax, bestS+shearStep)+1e-9; s += shearStep / 4 {
			if s < -shearMax-1e-9 {
				continue
			}
			if v := sharp(s, 1, ylo, yhi); v > bestV {
				bestV, bestS = v, s
			}
		}
		if bestV < base*(1+shearMinGain) {
			return 0
		}
		return bestS
	}
	whole := best(0, m.h-1)
	if whole == 0 {
		return 0
	}
	top, bottom := best(0, yc), best(yc+1, m.h-1)
	if top == 0 || bottom == 0 || (top > 0) != (bottom > 0) || math.Abs(top-bottom) > 2*shearStep {
		return 0
	}
	return whole
}

// shearCase makes the i-th bitmap of the equivalence test. The kinds cover
// what the walk over rows could get wrong: no ink, one pixel, every pixel
// lit, noise at any density, more than 20,000 lit pixels (the coarse
// search then samples every step-th one, and a half of the crop must see
// the same sample as the whole), and digits leaning at or near ±shearMax,
// where the refinement stops at the cap.
func shearCase(rng *rand.Rand, i int) (bitmap, string) {
	size := func(maxW, maxH int) (int, int) {
		return 1 + rng.IntN(maxW), 1 + rng.IntN(maxH)
	}
	var w, h int
	switch r := i % 100; {
	case r < 50:
		w, h = size(64, 48)
	case r < 85:
		w, h = size(300, 160)
	case r < 97:
		w, h = size(600, 300)
	default:
		w, h = size(1200, 600)
	}
	if i%997 == 0 {
		w, h = 1200, 600 // the widest and tallest
	}
	m := bitmap{w: w, h: h, on: make([]bool, w*h)}
	kind := (i / 10) % 7
	switch kind {
	case 0: // empty
		return m, "empty"
	case 1: // one pixel
		m.on[rng.IntN(w*h)] = true
		return m, "pixel"
	case 2: // all lit
		if i%50 != 20 {
			w, h = max(1, w/2), max(1, h/2)
			m = bitmap{w: w, h: h, on: make([]bool, w*h)}
		}
		for j := range m.on {
			m.on[j] = true
		}
		return m, "all"
	case 3, 4: // noise, but one in three of kind 4 is dense (below)
		if kind == 4 && i%3 == 0 {
			break
		}
		p := rng.Float64() * rng.Float64()
		for j := range m.on {
			m.on[j] = rng.Float64() < p
		}
		return m, "noise"
	}
	if kind == 4 { // dense: more than 20,000 lit pixels, so the search samples
		if i%50 != 40 {
			w, h = 220+rng.IntN(80), 120+rng.IntN(40)
			m = bitmap{w: w, h: h, on: make([]bool, w*h)}
		}
		p := 0.8 + 0.2*rng.Float64()
		for j := range m.on {
			m.on[j] = rng.Float64() < p
		}
		return m, "dense"
	}
	// Leaning digits: vertical bars sheared by s, horizontal bars across
	// them, a few specks.
	var s float64
	switch rng.IntN(4) {
	case 0:
		s = shearMax
	case 1:
		s = shearMax - rng.Float64()*3*shearStep
	case 2:
		s = shearMax + rng.Float64()*2*shearStep // past the cap
	default:
		s = rng.Float64() * shearMax
	}
	if rng.IntN(2) == 0 {
		s = -s
	}
	stroke := 1 + rng.IntN(max(1, h/8))
	pitch := max(stroke+2, h/2+rng.IntN(max(1, h/2)))
	yc := h / 2
	for x0 := rng.IntN(pitch); x0 < w; x0 += pitch {
		for y := 0; y < h; y++ {
			if rng.IntN(13) == 0 {
				continue // a break in the bar
			}
			x := x0 + int(math.Round(s*float64(yc-y)))
			for dx := 0; dx < stroke; dx++ {
				if xx := x + dx; xx >= 0 && xx < w {
					m.on[y*w+xx] = true
				}
			}
		}
		for _, yb := range []int{0, yc, h - stroke} {
			for y := max(0, yb); y < min(h, yb+stroke); y++ {
				x := x0 + int(math.Round(s*float64(yc-y)))
				for xx := max(0, x); xx < min(w, x+pitch*2/3); xx++ {
					m.on[y*w+xx] = true
				}
			}
		}
	}
	for range rng.IntN(20) {
		m.on[rng.IntN(w*h)] = true
	}
	return m, "lean"
}

// TestShearEstimateMatchesReference checks the rewrite against v0.1.13's
// shearEstimate on 10,500 bitmaps from 1x1 to 1200x600.
func TestShearEstimateMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 2))
	wk, ref := &work{}, &work{}
	kinds := map[string]int{}
	leaned, sampled := 0, 0
	maxW, maxH := 0, 0
	for i := range 10500 {
		m, kind := shearCase(rng, i)
		kinds[kind]++
		maxW, maxH = max(maxW, m.w), max(maxH, m.h)
		lit := 0
		for _, on := range m.on {
			if on {
				lit++
			}
		}
		if lit > 20000 {
			sampled++
		}
		want := shearEstimateRef(m, ref)
		got := shearEstimate(m, wk)
		if math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("case %d (%s, %dx%d, %d lit): shearEstimate %v, v0.1.13's %v", i, kind, m.w, m.h, lit, got, want)
		}
		if want != 0 {
			leaned++
		}
	}
	t.Logf("kinds %v; %d with a lean found, %d with more than 20,000 lit, largest %dx%d", kinds, leaned, sampled, maxW, maxH)
	// The cases must reach the paths they are there for.
	if leaned < 500 || sampled < 300 || maxW != 1200 || maxH != 600 || kinds["pixel"] == 0 || kinds["all"] == 0 {
		t.Fatalf("the cases miss a path: %d leaned, %d sampled, largest %dx%d, kinds %v", leaned, sampled, maxW, maxH, kinds)
	}
}

// TestShearEstimateHalvesSampleTheWhole pins the one subtle part of the
// rewrite. Over 20,000 lit pixels the coarse search takes every step-th
// one, counted over the whole crop; the search on the lower half starts
// part way through that count and must keep its phase. Here the step is 2
// and the upper half holds an odd count of pixels, and each lower row has
// two pixels: the left one leaning against the upper half's lean, the
// right one (the one the whole crop's sample takes) leaning with it.
// Taking the left ones instead, the halves disagree and no lean is found.
func TestShearEstimateHalvesSampleTheWhole(t *testing.T) {
	for _, s := range []float64{0.26, -0.26, 0.1, -0.18} {
		const w, h = 1200, 600
		yc := h / 2
		m := bitmap{w: w, h: h, on: make([]bool, w*h)}
		for y := 0; y <= yc; y++ {
			for k := range 5 {
				x0 := 150 + 200*k + int(math.Round(s*float64(yc-y)))
				for dx := range 30 {
					m.on[y*w+x0+dx] = true
				}
			}
		}
		m.on[5] = true // the upper half's count is odd
		for y := yc + 1; y < h; y++ {
			d := float64(yc - y)
			m.on[y*w+200+int(math.Round(-s*d))] = true
			m.on[y*w+1000+int(math.Round(s*d))] = true
		}
		want := shearEstimateRef(m, &work{})
		if want == 0 {
			t.Fatalf("lean %v: v0.1.13's shearEstimate finds no lean; the case tests nothing", s)
		}
		if got := shearEstimate(m, &work{}); math.Float64bits(got) != math.Float64bits(want) {
			t.Errorf("lean %v: shearEstimate %v, v0.1.13's %v", s, got, want)
		}
	}
}

// fixtureBitmaps is every bitmap the decoder's first pass hands
// shearEstimate on the seven-segment fixtures in testdata: each photo
// whole, at each threshold level in both polarities, binarized and cleaned
// the way readAt does it.
func fixtureBitmaps(b testing.TB) []bitmap {
	b.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "photos", "*.jpg"))
	if err != nil {
		b.Fatal(err)
	}
	files = append(files, filepath.Join("testdata", "sevenseg-23.5.png"))
	var out []bitmap
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			b.Fatal(err)
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			b.Fatalf("%s: %v", file, err)
		}
		g := enlargeSmall(toGray(img))
		thr, primary, ok := thresholdLevels(g)
		if !ok {
			continue
		}
		d := newDecoder(g, thr, primary)
		for level := range thr {
			for _, bright := range []bool{true, false} {
				m := binarize(d.g, d.thr[level], bright, d.wk.bufs[0])
				m = denoise(m, d.wk.bufs[1])
				d.wk.erased = d.wk.erased[:0]
				blobs := dropFrameDebris(m, components(m, d.wk), d.cut, d.wk)
				blobs = dropBezels(m, blobs, d.wk)
				blobs = dropRims(m, blobs, d.wk)
				dropEdgeStrips(m, blobs, d.wk)
				out = append(out, bitmap{w: m.w, h: m.h, on: append([]bool(nil), m.on...), letters: m.letters})
			}
		}
		d.release()
	}
	if len(out) == 0 {
		b.Fatal("no fixtures")
	}
	return out
}

// TestShearEstimateFixtures is the equivalence check on real ink: the
// bitmaps the benchmark times.
func TestShearEstimateFixtures(t *testing.T) {
	wk, ref := &work{}, &work{}
	for i, m := range fixtureBitmaps(t) {
		if got, want := shearEstimate(m, wk), shearEstimateRef(m, ref); math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("bitmap %d (%dx%d): shearEstimate %v, v0.1.13's %v", i, m.w, m.h, got, want)
		}
	}
}

// BenchmarkShearEstimate times the lean measurement on the fixtures'
// bitmaps, as shipped and as v0.1.13 wrote it (reference). One op is the
// whole set.
func BenchmarkShearEstimate(b *testing.B) {
	ms := fixtureBitmaps(b)
	for _, bc := range []struct {
		name string
		fn   func(bitmap, *work) float64
	}{{"current", shearEstimate}, {"reference", shearEstimateRef}} {
		b.Run(bc.name, func(b *testing.B) {
			wk := &work{}
			for b.Loop() {
				for _, m := range ms {
					bc.fn(m, wk)
				}
			}
		})
	}
}
