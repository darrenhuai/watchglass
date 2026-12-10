// Package demo is the fake camera built into the binary, so watchglass can
// be tried with no camera, no Python and no clone: `watchglass -demo`, or a
// watch whose source is demo:printer, demo:sevenseg, demo:meter or
// demo:boiler.
//
// The printer, sevenseg and boiler scenes are six pre-rendered frames
// each (the same PNGs examples/demo's fakecam.py serves). Such a scene
// plays a 40 second loop: frames 0-4 for 4 seconds each, then the last
// frame held for 20 seconds, which is long enough for a watch polling
// every 2 seconds with confirm 2 to believe it and fire. The meter scene
// is no loop: it is an electricity meter whose total climbs 0.1 kWh every
// 4 seconds from 4821.3 kWh and never goes down, drawn from embedded digit
// pictures (meter.go). Both are pure functions of the time since the
// process started, so every watch and every snapshot request sees the same
// frame at the same moment, and a fresh start reaches the last frame 20
// seconds in rather than wherever a wall-clock loop happens to be.
package demo

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"image"
	"image/png"
	"strings"
	"sync"
	"time"
)

//go:embed frames/printer/*.png frames/sevenseg/*.png frames/boiler/*.png frames/meter/*.png
var frameFiles embed.FS

// Prefix starts every demo source: demo:printer, demo:sevenseg, demo:meter,
// demo:boiler.
const Prefix = "demo:"

const (
	// Printer is a 3D printer's status LCD: "PRINTING 12%" up to
	// "PRINTING 94%", then "PRINT COMPLETE" in inverted colours.
	Printer = "printer"
	// SevenSeg is a red four-digit LED readout climbing 23.5, 23.7, 24.1,
	// 24.6, 25.0 and holding 25.3.
	SevenSeg = "sevenseg"
	// Meter is an electricity meter's amber six-digit kWh total,
	// 04821.3 at the start and 0.1 higher every MeterStep.
	Meter = "meter"
	// Boiler is a boiler's blue two-digit panel: the flow temperature
	// 52, 55, 58, 61, 63, then the fault code E4 held.
	Boiler = "boiler"
)

// Scenes lists the scene names in the order the UI mentions them.
var Scenes = []string{Printer, SevenSeg, Meter, Boiler}

// looped reports whether scene plays the 40 second loop of six frames.
func looped(scene string) bool { return scene != Meter && Valid(scene) }

const (
	frameCount = 6
	step       = 4 * time.Second
	hold       = 20 * time.Second
	// Cycle is one full loop: five 4 s frames and the 20 s hold.
	Cycle = (frameCount-1)*step + hold
)

// Valid reports whether scene names a built-in scene.
func Valid(scene string) bool {
	for _, s := range Scenes {
		if s == scene {
			return true
		}
	}
	return false
}

// FrameIndex is the frame shown elapsed after the loop started.
func FrameIndex(elapsed time.Duration) int {
	if elapsed < 0 {
		elapsed = 0
	}
	t := elapsed % Cycle
	if i := int(t / step); i < frameCount-1 {
		return i
	}
	return frameCount - 1
}

// FramePNG is frame i of a looped scene as the embedded PNG bytes.
func FramePNG(scene string, i int) ([]byte, error) {
	if !looped(scene) {
		if Valid(scene) {
			return nil, fmt.Errorf("demo scene %q is drawn, not a loop of frames", scene)
		}
		return nil, fmt.Errorf("unknown demo scene %q", scene)
	}
	if i < 0 || i >= frameCount {
		return nil, fmt.Errorf("demo frame %d out of range", i)
	}
	return frameFiles.ReadFile(fmt.Sprintf("frames/%s/frame_%d.png", scene, i))
}

type decoded struct {
	once   sync.Once
	frames []image.Image
	err    error
}

var cache = map[string]*decoded{Printer: {}, SevenSeg: {}, Boiler: {}}

// Frames is a looped scene's frames, decoded once and shared. Callers must
// treat the images as read-only (imgproc.Crop copies before anything is
// drawn).
func Frames(scene string) ([]image.Image, error) {
	d, ok := cache[scene]
	if !ok {
		return nil, fmt.Errorf("unknown demo scene %q", scene)
	}
	d.once.Do(func() {
		for i := 0; i < frameCount; i++ {
			raw, err := FramePNG(scene, i)
			if err != nil {
				d.err = err
				return
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				d.err = fmt.Errorf("demo frame %s/%d: %w", scene, i, err)
				return
			}
			d.frames = append(d.frames, img)
		}
	})
	return d.frames, d.err
}

// epoch is when the loop started: process start, so a fresh `-demo` run
// shows the finished print about 20 seconds in.
var epoch = time.Now()

// Source is a demo camera. It satisfies source.Source.
type Source struct {
	scene string
	// Start is when the loop began (process start); Now is the clock.
	// Tests replace both.
	Start time.Time
	Now   func() time.Time
}

// NewSource returns the camera for a demo:<scene> source's scene name.
func NewSource(scene string) (*Source, error) {
	scene = strings.TrimSpace(scene)
	if !Valid(scene) {
		return nil, fmt.Errorf("demo source %q: expected %s", Prefix+scene, Names())
	}
	return &Source{scene: scene, Start: epoch, Now: time.Now}, nil
}

// Grab returns the frame the scene is showing now.
func (s *Source) Grab(ctx context.Context) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.scene == Meter {
		return MeterFrame(MeterTenths(s.Now().Sub(s.Start)))
	}
	frames, err := Frames(s.scene)
	if err != nil {
		return nil, err
	}
	return frames[FrameIndex(s.Now().Sub(s.Start))], nil
}

// Names spells the valid sources for an error message:
// "demo:printer, demo:sevenseg, demo:meter or demo:boiler".
func Names() string {
	out := make([]string, len(Scenes))
	for i, s := range Scenes {
		out[i] = Prefix + s
	}
	if len(out) < 2 {
		return strings.Join(out, "")
	}
	return strings.Join(out[:len(out)-1], ", ") + " or " + out[len(out)-1]
}
