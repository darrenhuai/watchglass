package demo

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strconv"
	"sync"
	"time"
)

// The meter scene: an electricity meter whose kWh total only climbs. A
// looped scene goes back to its first frame every 40 seconds, which a
// counter would hold back as a misread every loop, so the meter is drawn
// from the time instead: panel.png is the meter's face with every digit
// unlit (and the decimal point, which never moves, lit), and digits.png
// holds the ten lit digits side by side, each drawn on the window's colour
// with its glow. A frame is the panel with each digit's picture laid over
// its place, keeping the brighter of the two at every pixel, so the glow
// of one digit never blacks out the point or the next digit's edge.
const (
	// MeterStart is the reading at the start, in tenths of a kWh: 4821.3.
	MeterStart = 48213
	// MeterStep is how long the meter takes to climb 0.1 kWh.
	MeterStep = 4 * time.Second
	// meterMax is the most six digits show, 99999.9 kWh; the meter stops
	// there (after about 40 days) rather than roll over to 0.
	meterMax = 999999

	meterDigits = 6
	// Where the digits sit on panel.png (640x240): the top left of the
	// first digit, the distance from one digit to the next, a digit's size,
	// and the glow margin round each picture in digits.png.
	meterX0, meterY0 = 44, 62
	meterPitch       = 82
	meterDigitW      = 62
	meterDigitH      = 116
	meterGlow        = 9
)

// MeterTenths is the meter's reading elapsed after the process started,
// in tenths of a kWh: it never goes down.
func MeterTenths(elapsed time.Duration) int {
	if elapsed < 0 {
		elapsed = 0
	}
	n := int64(MeterStart) + int64(elapsed/MeterStep)
	if n > meterMax {
		n = meterMax
	}
	return int(n)
}

// MeterText is the reading the meter shows for tenths, as the built-in
// decoder reads it: six digits with the leading zeros, "04821.3".
func MeterText(tenths int) string {
	s := fmt.Sprintf("%0*d", meterDigits, tenths)
	return s[:meterDigits-1] + "." + s[meterDigits-1:]
}

var meterArt struct {
	once          sync.Once
	panel, digits *image.RGBA
	err           error
}

func loadMeterArt() (panel, digits *image.RGBA, err error) {
	meterArt.once.Do(func() {
		load := func(name string) (*image.RGBA, error) {
			raw, err := frameFiles.ReadFile("frames/meter/" + name)
			if err != nil {
				return nil, err
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				return nil, fmt.Errorf("demo meter %s: %w", name, err)
			}
			rgba := image.NewRGBA(img.Bounds())
			draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
			return rgba, nil
		}
		if meterArt.panel, meterArt.err = load("panel.png"); meterArt.err != nil {
			return
		}
		meterArt.digits, meterArt.err = load("digits.png")
		if meterArt.err == nil && meterArt.digits.Bounds().Dx() != 10*(meterDigitW+2*meterGlow) {
			meterArt.err = fmt.Errorf("demo meter digits.png is %v, want ten digits", meterArt.digits.Bounds())
		}
	})
	return meterArt.panel, meterArt.digits, meterArt.err
}

// meterLast is the frame drawn last: the reading changes every 4 seconds
// and every watch and snapshot in between asks for the same one.
var meterLast struct {
	sync.Mutex
	tenths int
	img    image.Image
}

// MeterFrame is the meter showing tenths. The image is shared: callers
// must treat it as read-only, like Frames.
func MeterFrame(tenths int) (image.Image, error) {
	if tenths < 0 || tenths > meterMax {
		return nil, fmt.Errorf("demo meter reading %d out of range", tenths)
	}
	meterLast.Lock()
	defer meterLast.Unlock()
	if meterLast.img != nil && meterLast.tenths == tenths {
		return meterLast.img, nil
	}
	panel, digits, err := loadMeterArt()
	if err != nil {
		return nil, err
	}
	out := image.NewRGBA(panel.Bounds())
	copy(out.Pix, panel.Pix)
	sw, sh := meterDigitW+2*meterGlow, meterDigitH+2*meterGlow
	s := strconv.Itoa(tenths)
	for len(s) < meterDigits {
		s = "0" + s
	}
	for i := 0; i < meterDigits; i++ {
		d := int(s[i] - '0')
		x0, y0 := meterX0+i*meterPitch-meterGlow, meterY0-meterGlow
		for y := 0; y < sh; y++ {
			dst := out.Pix[out.PixOffset(x0, y0+y):]
			src := digits.Pix[digits.PixOffset(d*sw, y):]
			for x := 0; x < 4*sw; x++ {
				if src[x] > dst[x] {
					dst[x] = src[x]
				}
			}
		}
	}
	meterLast.tenths, meterLast.img = tenths, out
	return out, nil
}
