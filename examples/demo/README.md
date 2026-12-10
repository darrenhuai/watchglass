# watchglass demo rig

## The quick way: `watchglass -demo`

```bash
./watchglass -demo
```

Run it in the folder that holds the watchglass binary. On Windows, Extract
All puts it in a second `watchglass_windows_amd64` folder inside the first.
In cmd, type `.\watchglass -demo`.

That's all it takes: just the binary, with no camera, no Python and no clone. It starts
four fake cameras built into watchglass and a watch on each, then prints
the address to open:

- `demo-printer` reads a 3D printer's LCD (`source: demo:printer`) and
  fires when it says `PRINT COMPLETE`. That needs tesseract. Without it,
  the watch fires when the pixels flip to the inverted "complete" screen.
- `demo-scale` reads a seven-segment readout with the built-in decoder
  (`source: demo:sevenseg`) and fires when it goes above 25.
- `demo-meter` reads an electricity meter's kWh total (`source: demo:meter`)
  and records it as a counter: unit kWh, device class energy, the way a
  meter goes on Home Assistant's Energy dashboard, with a rise limit
  (`max_rise`) that holds back a misread digit. It never sends an alert.
- `demo-boiler` reads a boiler's two-digit panel (`source: demo:boiler`)
  with letters on, and fires when it shows the fault code `E4`.

The printer, the scale and the boiler each play a 40 second loop: five
frames 4 seconds apart, then the last frame held for 20 seconds. Their
watches fire about 25 seconds after the start (the held frame arrives at
20 s, then Confirm needs a reading or two), and again on every loop after
their 30 s cooldown. The meter starts at `04821.3` and climbs 0.1 kWh every
4 seconds, so its counter publishes a higher total every few seconds and
never holds one back. The meter starts again from `04821.3` whenever
watchglass starts. That's fine for `-demo`, which starts with an empty
history, but a counter on `demo:meter` in your own config will hold the
lower number back after a restart until you press **Accept**, as it would
for a real meter that was replaced.

The demo writes its own config and history to a `watchglass-demo` folder
in the temp directory (`watchglass-demo-<uid>` on Linux and macOS, where
that directory is shared) and starts them fresh every time. It never creates or
changes a `config.yaml` in the current directory. Docker works the same way:

```bash
docker run --rm -p 127.0.0.1:8080:8080 -e WATCHGLASS_DEMO=1 ghcr.io/darrenhuai/watchglass
```

With no watches yet, the web UI's empty state also has an **Add a demo
watch** button. It creates `demo-meter` on the built-in electricity meter.
On its page, pick **Meter or logger**, drag a box over the digits and
press **Test this region**.

The rest of this page is the older rig: a fake camera served over HTTP by
a Python script, for testing the HTTP snapshot path end to end. It needs a
clone of the repository, Python and Go. How the demo GIF is recorded is in
[CONTRIBUTING.md](../../CONTRIBUTING.md#record-the-demo-gif-and-screenshots).

## The frames

`internal/demo/frames/printer/frame_0.png` .. `frame_5.png` are six
pre-rendered 640x360 "LCD" screens: `PRINTING 12%` through `PRINTING 94%`,
then `PRINT COMPLETE` in inverted colors. They were generated once with a
throwaway Pillow script (PIL, `ImageFont.truetype` on `consola.ttf`) and
committed as-is. The rig has no runtime image-generation dependency. They
live next to the Go code that embeds them, and `fakecam.py` serves the same
files.

The meter and the boiler come from the same kind of throwaway Pillow
script. The boiler is six frames, `internal/demo/frames/boiler/frame_0.png`
.. `frame_5.png` (640x360): a blue two-digit panel showing `52`, `55`, `58`,
`61`, `63`, then `E4`. The meter is drawn while it runs:
`internal/demo/frames/meter/panel.png` is its face with every digit unlit,
and `digits.png` holds the ten lit digits, which watchglass lays over the
face for the number the meter has reached. Every frame of both reads at
100% with the built-in decoder (`go test ./internal/demo` checks it).

## Run it

Terminal 1, the fake camera:

```bash
python examples/demo/fakecam.py
```

It serves `http://127.0.0.1:8100/snapshot.jpg` and cycles frames every 5s
(`--period` changes that). The `.jpg` path serves PNG bytes on purpose:
watchglass decodes by sniffing content, not by extension, and so do most
real IP cameras that lie about their format.

Terminal 2, watchglass:

```bash
go run ./cmd/watchglass -config examples/demo/printer.yaml -db demo.db -listen 127.0.0.1:8123
```

Open http://127.0.0.1:8123/watch/demo-printer and watch the live readout
change as the frames cycle. `printer.yaml` uses an `ocr_match` trigger, so it
needs tesseract (`sudo apt install tesseract-ocr`, `brew install tesseract`
or `winget install UB-Mannheim.TesseractOCR`), or `engine: rapidocr` with a
Python that has `pip install rapidocr onnxruntime`. Without one of them the
text watch doesn't start, and its page says what to install. The file has a
commented-out `pixel_change` block that needs neither.

## Seven-segment display rig

`internal/demo/frames/sevenseg/frame_0.png` .. `frame_5.png` are six
640x240 frames of a four-position red LED readout climbing `23.5`, `23.7`,
`24.1`, `24.6`, `25.0`, `25.3`, with the leading position unlit. They have
hexagonal bars, real gaps between bars, the unlit ghost segments every LED
display shows, a decimal point, LED glow and soft edges, the way a bench
scale or thermometer looks to a camera. Like the printer frames, they were
generated once with a throwaway Pillow script (palettised to keep them
small) and committed as-is. The script is not part of the repo.

Serve them instead of the printer frames:

```bash
python examples/demo/fakecam.py --frames sevenseg
```

(`--frames` also takes a directory. The old `examples/demo/frames-sevenseg`
path still works too.) Then run watchglass against the matching config:

```bash
go run ./cmd/watchglass -config examples/demo/config-sevenseg.yaml -db demo.db -listen 127.0.0.1:8123
```

`config-sevenseg.yaml` is a `numeric` watch with `engine: sevenseg`, the
built-in seven-segment decoder. It needs no tesseract and no preprocessing.
Open http://127.0.0.1:8123/watch/demo-scale, press **Test this region** to
see the four glyphs and their confidences, and watch the readout climb. The
trigger (`op: gt`, `threshold: 25`) fires when the frames reach `25.3`.

## Cleanup

```bash
rm demo.db
```

Then press Ctrl-C in both terminals. Nothing else here is generated at
runtime.

## Feeding a container

Running watchglass in Docker instead? Start the camera on every interface
and point the watch at the host:

```bash
python examples/demo/fakecam.py --bind 0.0.0.0
```

and use `http://host.docker.internal:8100/snapshot.jpg` as the source (the
compose file maps `host.docker.internal` to the host on Linux too).
