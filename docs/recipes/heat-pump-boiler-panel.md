# Heat pump or boiler panel

Heat pumps, boilers, water heaters and HVAC units often have no API, or one locked behind a cloud account, but their panel shows exactly what you want: the flow temperature, and a fault code when something goes wrong. A camera on the panel turns both into something you can act on:

- the temperature as a Home Assistant sensor you can graph, with an alert when it drops, and
- a push to your phone, with the picture of the panel attached, when a fault code like `E04` appears.

Two kinds of panel are covered: a text LCD, read with tesseract, and a seven-segment display, read with the built-in decoder.

## A text LCD

The sample frames are a heat pump controller running normally ([heat-pump-panel.jpg](samples/heat-pump-panel.jpg), FLOW 52.5°C) and the same panel after a flow fault ([heat-pump-fault.jpg](samples/heat-pump-fault.jpg), FLOW 21.0°C and `E04 LOW FLOW`).

```yaml
watches:
  # The flow temperature, as an HA sensor, with an alert when it drops
  # below 30 °C (the heat pump has stopped heating).
  - name: heat-pump-flow
    source: http://192.168.1.70/snapshot.jpg
    interval: 30s
    region: {x: 0.23125, y: 0.2333, w: 0.54375, h: 0.1489}
    preprocess:
      grayscale: true
      threshold: 110
    trigger:
      type: numeric
      pattern: "FLOW\\s*(-?[0-9]+\\.?[0-9]*)"
      op: lt
      threshold: 30
      confirm: 3
      cooldown: 1h
    unit: "°C"
    device_class: temperature
    notify:
      - ntfy://ntfy.sh/<TOPIC>

  # Fault codes: E or F followed by one to three digits, on the status line.
  - name: heat-pump-fault
    source: http://192.168.1.70/snapshot.jpg
    interval: 30s
    region: {x: 0.23125, y: 0.5444, w: 0.54375, h: 0.1489}
    preprocess:
      grayscale: true
      threshold: 110
    trigger:
      type: ocr_match
      pattern: "(?i)\\b[EF]\\d{1,3}\\b"
      confirm: 2
      cooldown: 1h
    notify:
      - ntfy://ntfy.sh/<TOPIC>
```

<!-- sample-check: heat-pump-flow samples/heat-pump-panel.jpg not-met -->
<!-- sample-check: heat-pump-flow samples/heat-pump-fault.jpg met -->
<!-- sample-check: heat-pump-fault samples/heat-pump-panel.jpg not-met -->
<!-- sample-check: heat-pump-fault samples/heat-pump-fault.jpg met -->

Tested on the fault frame, the flow watch reads 21.0 (below 30) and the fault watch `E04 LOW FLOW`; on the normal frame they read 52.5 and `MODE HEAT` (no code):

![Test this region on the fault frame: the crop of the panel's bottom line, Read E04 LOW FLOW, and the verdict that the text matches the pattern](img/heat-pump-fault-test.png)

Why it's set up this way:

- **One watch per line.** tesseract reads the region as a single line of text, so the temperature and the status line get a box each. Two watches on one camera that poll at the same moment share one snapshot request.
- **`grayscale` and `threshold: 110`.** Without them, tesseract read this panel's `52.5°C` as `525-6`: the decimal point and the degree sign got lost in the green backlight. Turning the crop black and white fixed it. Tune the number with Test this region on your own panel; the crop preview shows what tesseract gets.
- **The pattern's capture group** picks the number after `FLOW`, whatever the rest of the line reads. The degree sign can come back as `°`, `o` or nothing, and the pattern doesn't care.
- **`confirm: 3` and a 30 s interval.** A temperature that's still falling isn't an emergency, so the alert waits for three readings in a row below 30. The Value sensor in HA is the median of the last five readings, so a misread on one or two frames never makes a spike in the graph. One that tesseract repeats on most frames does, so check the reading with Test this region.
- **`\b[EF]\d{1,3}\b`** matches `E04`, `F28` or `e1` as a word on its own, and not the E in `HEAT` or `FLOW`. If your manual lists codes in another shape (`ER 04`, `A-12`), change the pattern and test it. OCR sometimes reads a `0` as `O` or `@`; if Test this region shows that, widen the digits: `[EF][0-9O@]{1,3}`.

## A seven-segment display

Many boilers show the water temperature on a two-digit LED display and the fault code on the same digits. The built-in `sevenseg` decoder reads the digits, and with `letters: true` the letters a seven-segment display can draw, so `E4` comes back as `E4`. Samples: [boiler-seven-segment-temp.jpg](samples/boiler-seven-segment-temp.jpg) (52) and [boiler-seven-segment-fault.jpg](samples/boiler-seven-segment-fault.jpg) (E4).

```yaml
watches:
  - name: boiler-temp
    source: http://192.168.1.71/snapshot.jpg
    interval: 30s
    region: {x: 0.3875, y: 0.3111, w: 0.225, h: 0.3111}
    engine: sevenseg
    letters: true
    trigger:
      type: numeric
      # One to three digits and nothing else. A reading with a letter or
      # a "?" in it, like "E4", is skipped and never counts as 4 °C.
      pattern: "^([0-9]{1,3})$"
      op: lt
      threshold: 40
      confirm: 3
      cooldown: 1h
    unit: "°C"
    device_class: temperature
    notify:
      - ntfy://ntfy.sh/<TOPIC>

  - name: boiler-fault
    source: http://192.168.1.71/snapshot.jpg
    interval: 30s
    region: {x: 0.3875, y: 0.3111, w: 0.225, h: 0.3111}
    engine: sevenseg
    letters: true
    trigger:
      type: ocr_match
      # E or F, then digits: the shape of E4, F28 on this kind of display.
      pattern: "^[EF][.]?[0-9]+$"
      confirm: 3
      cooldown: 1h
    notify:
      - ntfy://ntfy.sh/<TOPIC>
```

<!-- sample-check: boiler-temp samples/boiler-seven-segment-temp.jpg not-met reads=52 -->
<!-- sample-check: boiler-temp samples/boiler-seven-segment-fault.jpg skipped reads=E4 -->
<!-- sample-check: boiler-fault samples/boiler-seven-segment-temp.jpg not-met reads=52 -->
<!-- sample-check: boiler-fault samples/boiler-seven-segment-fault.jpg met reads=E4 -->

On the sample frames, `boiler-temp` reads `52`, and on the E4 frame it skips `E4`: a `numeric` watch ignores every reading with a letter in it, the way it ignores one with a `?`, so a fault code never counts as a temperature. `boiler-fault` matches `E4`. Test this region checks the pattern against the reading as it was read, just as the running watch does:

![Test this region on the E4 frame: the crop of the two blue digits, Read E4 with the E and the 4 each at 100% confidence, and the verdict Condition met: the text matches the pattern](img/boiler-fault-test.png)

Why `letters: true` and not a pattern that matches `?`: a `?` also shows up when a digit is caught half-lit, behind a reflection or under a hand, so `^\?[0-9]+$` would take a hand over the display for a fault. With letters on, a glyph that spells a letter reads as that letter and a half-lit digit still reads `?`, which the fault pattern doesn't match.

A letter read below 40% confidence reads `?` too, and the watch skips such a reading rather than take it for a code. Without `letters`, every letter reads `?` (`E4` as `?4`) and the pattern to use is `^\?[0-9]+$`, with the hand-over-the-display cost above.

A letters watch is far less often fooled, not never: something that hides just the right-hand bars of an 8, a 6 or a 0 leaves an `E`. So the fault watch still wants three readings in a row, and once the code has shown it takes six temperature readings in a row (twice `confirm`) to clear the watch, so a few half-read frames don't send the same alert again.

The alert tells you a code is showing; the photo attached to the ntfy push tells you which. A fault code that shares its digits with the temperature needs this `ocr_match` watch rather than an `ocr_changed` one, which would also fire on every change of temperature.

The pattern takes codes that start with `E` or `F`, like the sample's. Other boilers use other letters (`H1`, `A1`): add the ones yours shows to the class, as in `^[EFHA][.]?[0-9]+$`, or take any capital letter with `^[A-Z][.]?[0-9]+$`.

If the display leans to the left, or the camera is turned a few degrees so that it looks that way, an E or a C can read with a point after it (`E.4`). The `[.]?` in the pattern allows for that. Keep the camera level if you can.

## Mounting the camera

- **Glare** is the main enemy. A glossy panel reflects windows and ceiling lights, and a reflection across a digit reads as a different digit. Angle the camera 10-20° off square, so reflections go past it, and check the view with the room lights on and off, and in daylight.
- **Angle**: keep it as close to head-on as the glare allows. tesseract copes with a little perspective; `sevenseg` expects upright digits and loses side bars on a strong slant. If the camera only fits on its side, that is fine: set `preprocess: {rotate: 90}` (or `270`) and the crop is turned before it is read ([configuration.md](../configuration.md#a-display-that-is-sideways)).
- **Backlight timeout**: many panels turn the backlight off after a minute. A dark LCD reads as nothing, and the poll counts as a normal one:
  - Both watches skip it and keep their state, and no alert goes out.
  - `boiler-fault`'s Reading in Home Assistant goes blank once it has read nothing `confirm` times.
  - `boiler-temp`'s Reading and Value keep their last number (add `stale_after: 5m` to show them as unavailable instead, [below](#in-home-assistant)).
  - Dark for longer than 15 minutes (or twice the poll interval, if that is longer), both watches start fresh, so a fault still showing when the backlight comes back on is reported again.
  - The text LCD's fault watch reads a dark panel as an empty line, which counts as the code clearing: a fault still showing when the backlight comes back on is reported again, once the hour's cooldown is over.

  watchglass doesn't alert on a blank display today; "down" is only for a camera that stops delivering frames. If your panel always goes dark, look for a setting that keeps it on, or watch the one indicator that stays lit (a fault LED) with `pixel_change`. To be told when the backlight goes off, an `ocr_changed` watch on the same box fires when the reading changes, blank included, but also on every other change.
- **Night**: a camera with IR night vision may wash out an LCD. Most panels are lit anyway; turn the camera's IR off if it helps.

## In Home Assistant

With an [`mqtt:` block](../home-assistant.md), `heat-pump-flow` and `boiler-temp` each get a **Value** sensor in °C with the temperature device class, so HA graphs them and keeps long-term statistics. The fault watches' **Motion** entity turns on when a code appears, which an automation can use to switch the heat pump's supply off, for example.

A panel whose backlight goes off leaves the last temperature in Home Assistant. To show a gap instead, give `boiler-temp` a `stale_after` a little longer than the backlight's dark spells, like `stale_after: 5m`: with no clean reading for that long, its Value and Reading show as unavailable and its **Problem** sensor turns on with "no reading for 5 min", until the next reading ([home-assistant.md](../home-assistant.md#when-the-value-goes-unavailable)).
