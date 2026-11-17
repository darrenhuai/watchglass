package demo

import "strings"

// PrinterRegion, ScaleRegion, MeterRegion and BoilerRegion frame the
// status line of the printer LCD, the four digits of the scale's readout,
// the meter's six digits and the boiler's two, as fractions of the frame
// (640x360, 640x240, 640x240 and 640x360). The meter's and the boiler's
// boxes stay inside the display's window, with a margin round the digits.
const (
	PrinterRegion = "{x: 0.0312, y: 0.4167, w: 0.9375, h: 0.2222}"
	ScaleRegion   = "{x: 0.14, y: 0.14, w: 0.72, h: 0.72}"
	MeterRegion   = "{x: 0.04, y: 0.18, w: 0.795, h: 0.64}"
	BoilerRegion  = "{x: 0.356, y: 0.289, w: 0.288, h: 0.378}"
	// ScaleThreshold is above every reading but the held one: the frames
	// read 23.5, 23.7, 24.1, 24.6, 25.0, then hold 25.3.
	ScaleThreshold = "25"
	// MeterMaxRise is demo-meter's rise limit in kWh: the meter climbs
	// 0.1 every 4 seconds, so it never rises more than 0.1 between polls.
	MeterMaxRise = "1"
	// BoilerPattern is demo-boiler's fault code: the panel shows the flow
	// temperature, then E4 held.
	BoilerPattern = "^E4$"
)

// Watches is how many watches Config has.
const Watches = 4

// Config is the config file `watchglass -demo` starts from: demo-printer,
// which fires when the LCD says PRINT COMPLETE; demo-scale, which fires
// when the readout goes above 25; demo-meter, a counter that records the
// meter's kWh total; and demo-boiler, which fires when the boiler shows
// the fault code E4. readText is whether an engine that reads printed text
// (tesseract) is available; without one, demo-printer watches for the
// pixels changing instead, which still fires when the LCD flips to the
// inverted PRINT COMPLETE screen. The other three read seven-segment
// digits with the built-in decoder, which needs nothing installed.
func Config(readText bool) []byte {
	printerTrigger := `    trigger:
      type: ocr_match
      pattern: "(?i)print complete"
      confirm: 2
      cooldown: 30s
`
	if !readText {
		printerTrigger = `    # tesseract isn't installed, so this watches pixels instead of reading
    # the text. Install tesseract and restart the demo to see ocr_match.
    trigger:
      type: pixel_change
      threshold: 20
      cooldown: 30s
`
	}
	var b strings.Builder
	b.WriteString(`# watchglass demo. This file is written fresh every time watchglass starts
# with -demo (or WATCHGLASS_DEMO=1); edits made in the web UI last until the
# next start. The sources are the fake cameras built into watchglass. The
# printer, the scale and the boiler each play a 40 second loop, five frames
# 4 seconds apart and then the last frame held for 20 seconds. The meter's
# total climbs 0.1 kWh every 4 seconds and never goes down.
watches:
  - name: demo-printer
    source: demo:printer
    interval: 2s
    region: ` + PrinterRegion + `
`)
	b.WriteString(printerTrigger)
	b.WriteString(`    notify: []
  - name: demo-scale
    source: demo:sevenseg
    interval: 2s
    region: ` + ScaleRegion + `
    engine: sevenseg
    trigger:
      type: numeric
      pattern: "([0-9.]+)"
      op: gt
      threshold: ` + ScaleThreshold + `
      confirm: 2
      cooldown: 30s
    notify: []
  # A counter: the meter's total goes to Home Assistant as energy in kWh,
  # the way its Energy dashboard reads a meter. A value watch records the
  # number and never sends an alert.
  - name: demo-meter
    source: demo:meter
    interval: 2s
    region: ` + MeterRegion + `
    engine: sevenseg
    unit: kWh
    device_class: energy
    max_rise: ` + MeterMaxRise + `
    trigger:
      type: value
      confirm: 3
  # A fault code: with letters on, the decoder reads the E of E4 instead
  # of a ?.
  - name: demo-boiler
    source: demo:boiler
    interval: 2s
    region: ` + BoilerRegion + `
    engine: sevenseg
    letters: true
    trigger:
      type: ocr_match
      pattern: "` + BoilerPattern + `"
      confirm: 2
      cooldown: 30s
    notify: []
`)
	return []byte(b.String())
}
