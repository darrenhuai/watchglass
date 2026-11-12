package drift

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A picture that stays moved for 20 minutes on a camera that shakes by up
// to 2 px each way per frame. The "moved on" test used to go by the mean
// of the window of four checks alone, which on this shake strays past a
// third of the threshold from the offset every few minutes: the offset
// then started again from those four checks, and "Move the box with it"
// could leave the box up to 3.5 px off (901 restarts in 500 runs, 11 to 16
// runs more than 2 px off at any time). It now averages the move's last
// eight trusted checks.
func TestShakeOfTwoPixelsKeepsTheMovedOffset(t *testing.T) {
	region := config.Region{X: 0.4, Y: 0.3, W: 0.2, H: 0.3}
	restarts, over2, samples := 0, 0, 0
	const runs = 200
	for seed := int64(1); seed <= runs; seed++ {
		rng := rand.New(rand.NewSource(seed*13 + 2))
		tr := NewBoard().Tracker(config.Watch{Name: "c", Region: region}, nil, func(string, ...any) {})
		tr.ref = &Reference{FrameW: 800, FrameH: 450, W: 10, H: 10, Scale: 1}
		at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
		news := 0
		check := func(x, y float64) {
			at = at.Add(checkEvery)
			r := Result{DX: x + float64(rng.Intn(5)-2) + rng.NormFloat64()*0.15, DY: y + float64(rng.Intn(5)-2) + rng.NormFloat64()*0.15,
				Score: 0.9, Local: 0.9, Found: true}
			if _, ok := tr.judge(r, at); ok {
				news++
			}
		}
		for i := 0; i < 40; i++ {
			check(0, 0)
		}
		a := rng.Float64() * 2 * math.Pi
		mx, my := 14*math.Cos(a), 14*math.Sin(a)
		prevN := 0
		for k := 1; k <= 240; k++ {
			check(mx, my)
			if tr.st.State == Moved && tr.mvN < prevN {
				restarts++
			}
			prevN = tr.mvN
			if k%30 == 0 {
				samples++
				if tr.st.State != Moved || math.Hypot(tr.st.FX-mx, tr.st.FY-my) > 2 {
					over2++
				}
			}
		}
		if news != 1 {
			t.Fatalf("seed %d: %d news, want the one move report", seed, news)
		}
	}
	t.Logf("%d runs: %d restarts of the move's mean; %d of %d samples more than 2 px off", runs, restarts, over2, samples)
	if restarts > runs/5 {
		t.Errorf("the move's mean started again %d times in %d runs on shake alone, want at most %d", restarts, runs, runs/5)
	}
	if over2 > samples/200 {
		t.Errorf("%d of %d samples more than 2 px off, want at most %d", over2, samples, samples/200)
	}
}

// A real step while moved still starts the offset again at once: the
// window of four is more than agree off, whatever the longer mean says.
func TestAStepWhileMovedStartsAgainAtOnce(t *testing.T) {
	tr := NewBoard().Tracker(config.Watch{Name: "c", Region: config.Region{X: 0.4, Y: 0.3, W: 0.2, H: 0.3}}, nil, func(string, ...any) {})
	tr.ref = &Reference{FrameW: 800, FrameH: 450, W: 10, H: 10, Scale: 1}
	at := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	check := func(x, y float64) {
		at = at.Add(checkEvery)
		tr.judge(Result{DX: x, DY: y, Score: 0.9, Local: 0.9, Found: true}, at)
	}
	for i := 0; i < 20; i++ {
		check(0, 0)
	}
	for i := 0; i < 20; i++ {
		check(10, 0)
	}
	if st := tr.Status(); st.State != Moved || st.DX != 10 {
		t.Fatalf("after the move: %+v", st)
	}
	// 4 px more: the window of four is 4 px off after its fourth check,
	// the mean of the last eight only 2 px.
	for i := 0; i < window; i++ {
		check(14, 0)
	}
	if st := tr.Status(); st.State != Moved || math.Abs(st.FX-14) > 0.01 {
		t.Errorf("four checks after a further 4 px step: %+v, want the offset at 14 px", st)
	}
}
