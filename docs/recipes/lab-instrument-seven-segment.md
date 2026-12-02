# Lab instrument seven-segment readout

Bench scales, multimeters, thermometers, older gauges: a lot of lab and
shop instruments still show their reading on a seven-segment LED or LCD
display: digits built from a handful of straight bars rather than a normal
font's continuous strokes. Tesseract reads those badly (a "0" is six
disconnected bars with gaps, not a solid loop), which is why watchglass has
a decoder built for them: set `engine: sevenseg` on the watch and the
digits are read by geometry (find the bars, check the seven segment
positions of each cell) with no font model, no external binary, and no
preprocessing to tune. This recipe is that setup.

## What the decoder does

- Works out the polarity itself: lit red/green/blue digits on a dark face
  and dark digits on a light LCD both read as-is. Leave `preprocess` off
  unless a test shows you need it.
- Copes with the gaps real displays leave between bars, with glow around
  lit LEDs, with the unlit "ghost" segments most displays show, with a
  reflective LCD lit unevenly, with tenths drawn smaller than the rest, and
  with digits from about 30 px tall in the frame up (40 if the picture is
  soft or grainy). Smaller digits are enlarged first but read less often.
- Reads `0`-`9`, a leading `-`, the decimal point and a colon, joined into
  one string: `23.5`, `-8.0`, `1234`, `1:23`. A glyph whose bars spell no
  digit comes back as `?`, unless the watch has `letters: true`: then the
  letters of fault codes and status words read too (`E4`, `End`, `Err`; the
  [table](../configuration.md#letters-on-a-seven-segment-display)), and a
  `numeric` watch skips any reading with one in it.
- **Test this region** shows one chip per glyph with its confidence (how
  far every segment sat from the on/off line): a clean read scores near
  100, a glyph with a half-lit or half-hidden bar scores low. Anything
  below 60 shows red: that's the digit to worry about. Below 40%, when the
  half-lit bar would make another digit (a 0 or an 8, a 1 or a 7), the
  reading itself shows `?` in that place, and the chip shows what the
  decoder saw.

## Set it up in the web UI

1. Add the watch, open it, and drag a rectangle around *just the digits*.
   Leave out units, labels and the decimal-point-only annunciators some
   meters have. A few pixels of the bezel or housing round the display
   window are fine; a bright frame edge that runs through the digits can
   look like a bar (standing alone it reads `?`, not `1`). Include the
   whole height of the digits with a little margin; a crop that clips the
   top or bottom bar changes what the digits look like.
2. In the Trigger fieldset set **Engine** to `sevenseg` and the Type to
   `numeric` (or `ocr_changed` if you just want to know the reading moved).
3. Hit **Test this region**. You should see the reading and one chip per
   glyph. If a digit reads `?` or scores low, the usual causes are in
   [Caveats](#caveats) below.
4. Set Pattern, Compare (above/below) and Threshold, and **Save**.

## Watches config

```yaml
watches:
  # Primary: read the number, fire above a limit.
  - name: lab-scale-reading
    source: http://192.168.1.80/snapshot.jpg
    interval: 5s
    region: {x: 0.40, y: 0.35, w: 0.22, h: 0.10}
    engine: sevenseg
    trigger:
      type: numeric
      pattern: "([0-9.]+)"   # the reading, sign dropped; use "(-?[0-9.]+)" for a signed one
      op: gt
      threshold: 500
      confirm: 2
      cooldown: 1m
    notify:
      - ntfy://ntfy.sh/<TOPIC>

  # Fallback: skip reading entirely, just detect that the display changed.
  - name: lab-scale-any-change
    source: http://192.168.1.80/snapshot.jpg
    interval: 5s
    region: {x: 0.40, y: 0.35, w: 0.22, h: 0.10}
    trigger:
      type: pixel_change
      threshold: 5
      cooldown: 30s
    notify:
      - ntfy://ntfy.sh/<TOPIC>
```

A watch with no `engine:` line still uses tesseract; nothing changes for
your other watches. A sevenseg watch also starts on a box that has no
tesseract installed.

## Tuning notes

`pattern: "([0-9.]+)"` takes the digits and decimal point and ignores a
leading `-`. If you need the sign, use `"(-?[0-9.]+)"`.

A `?` in the reading is a glyph the decoder couldn't make a digit of, or
a digit it read below 40% confidence that could be another digit. A
`numeric` watch on `sevenseg` skips every reading with a `?` in it,
wherever the `?` is: `?2.5`, `2?.5` and `??.0` might be 22.5, 23.5 and
71.0, so none of them counts towards `confirm` on either side of the
threshold, none changes whether the watch is above or below it, and none
reaches Home Assistant's Value. The watch carries on from its last whole
reading. A frame with no digits on it at all (the display caught dark
between refreshes, or behind a glare) is skipped the same way. Test this
region says "Reading skipped" for such a reading, and the watch list and
Live mark it skipped. If it says that every time, the box or Binarize
needs work: a watch that only ever reads a `?` never fires. Once the
watch is above (or below) the threshold, it takes twice `confirm` whole
readings in a row on the other side to bring it back, so a run of
misread frames doesn't send the same alert twice.

`confirm: 2` is a reasonable default here where the printed-text recipes
go higher: the decoder is deterministic, so a display that isn't changing
produces the same reading poll after poll, and two readings in a row above
the threshold are enough to rule out a frame caught mid-refresh.

For a `numeric` watch `confirm` counts readings that meet the condition,
not identical ones, so a scale that wobbles between 512.3 and 512.4 still
fires. With an `mqtt:` block, the watch's Value sensor in Home Assistant is
the median of the last 2 × `confirm` − 1 readings, so a digit misread on one
frame never reaches the graph. A digit the decoder misreads the same way on
most frames does, so check the reading with Test this region.

Leave `preprocess` alone to start. The decoder binarizes the crop itself
and picks the polarity, so `invert` and `threshold` add nothing on a clean
display. One slider can still help: `threshold`, when the display is so
washed out (direct sunlight, an overexposed camera) that the automatic
split lands in the wrong place. Not on a reflective LCD in uneven light,
though: one threshold for the whole box loses the dim end, and the decoder
evens out the light itself.

Leave `upscale` off too: the decoder enlarges small digits itself, more
smoothly, and at `upscale: 2` some displays read worse. Digits under about
30 px tall still read less often, so move the camera closer instead. Watch
the crop preview: you want crisp bars and a dark (or light) empty face,
nothing in between.

## Caveats

- **Slant.** Many seven-segment fonts are italic, and a camera off to the
  side skews the digits further. The decoder expects upright bars; a mild
  slant usually reads, but it can now and then read a wrong digit, or lose
  the decimal point, where upright digits read right, so check the reading
  against the display with Test this region while it shows a 7. A strong
  slant starts losing the side segments. Mount the camera as close to
  head-on as you can: for these displays a bar can go fully invisible
  off-axis, not just blurry.
- **Neighbouring marks.** A colon between two digit groups is read and
  kept in the reading (a clock reads `12:34`, so a `numeric` watch needs a
  capture group such as `"([0-9]+):"` for the hours, or use `ocr_changed`),
  but degree signs, unit annunciators (`kg`, `°C`, `HOLD`) and the small
  "battery" glyphs many meters show inside the digit row are not: the
  decoder returns `?` for some and ignores others. Crop what you can. A
  `°C` straight over smaller tenths, which no box can leave out, can be
  read as part of the digit (`25.7` as `25.1`;
  [more](../configuration.md#what-can-still-be-read-wrong)).
- **Blank leading digits** are simply absent: a four-position display
  showing ` 23.5` reads `23.5`, and the unlit ghost segments in the empty
  position are ignored. A display that shows leading zeros reads them
  (`023.5`), which `numeric` parses fine.
- **Segment fonts vary.** `6`, `7` and `9` come with and without their
  optional bar and both spellings read; a `1` is placed at the right of
  its cell; a `4` with an open top reads as `4`. A font with unusual
  proportions (very fat bars, or digits wider than they are tall) is
  outside what the decoder expects and will show up as low confidence or
  `?` in the test panel.
- **Fired on what the pattern extracted.** As with every `numeric` watch,
  the value it compares is whatever the capture group produced, not what
  the display physically shows. Watch the reading strip against the real
  display for a while after any change to the region or pattern before
  trusting a threshold near the values you care about.
