# Contributing to watchglass

Thanks for looking. The most useful thing you can bring is a screen: a device you want watched, and a frame of it.

## Ask for a recipe

[Open a recipe request](https://github.com/darrenhuai/watchglass/issues/new?template=recipe.yml) with the device, what's on its screen, how you're capturing it and what should trigger an alert. Attach a frame: a snapshot from your camera, or a phone photo of the panel. Crop out anything personal. A real frame makes the difference between a recipe that works on your device and one that works on a drawing of it.

The camera URLs in the [cookbook](docs/recipes/camera-urls.md) marked "from vendor docs" haven't been run against the real device. If you have one, a comment saying it works (or what does) helps everyone after you.

## Report a bug

[Open a bug report](https://github.com/darrenhuai/watchglass/issues/new?template=bug.yml). The form asks for the output of `watchglass -version`, how you installed it, and the log around the problem. Take passwords and tokens out of the log and config first. watchglass hides camera passwords on its pages, but `config.yaml` and your own shell history don't.

Security problems: see [docs/security.md](docs/security.md#reporting-a-security-problem).

## Develop

You need Go 1.21 or newer. A Go older than the one `go.mod` asks for downloads that Go and builds with it, unless `GOTOOLCHAIN` is `local` (some Linux packages set it), where it stops and says which Go it needs; run `export GOTOOLCHAIN=auto` first to let it download that Go. ffmpeg and tesseract are optional; the tests that need them skip when they're missing.

```bash
git clone https://github.com/darrenhuai/watchglass && cd watchglass
go build ./... && go vet ./... && test -z "$(gofmt -l .)" && go test -timeout 20m ./...
go run ./cmd/watchglass -demo
```

CI runs the same checks on Linux and the tests again on Windows, both with `CGO_ENABLED=0`. Keep them passing.

How the code is laid out:

- `cmd/watchglass`: flags, start-up, the demo.
- `internal/source`: getting a frame (HTTP, MJPEG, ffmpeg, the demo cameras).
- `internal/imgproc`, `internal/ocr`: cropping, preprocessing, tesseract, the seven-segment decoder, rapidocr.
- `internal/trigger`, `internal/runner`, `internal/supervisor`: deciding when a watch fires, and running the watches.
- `internal/notify`, `internal/hass`: notifications and MQTT.
- `internal/web`: the web UI. Go `html/template` templates, one hand-written `style.css`, and plain JavaScript in `app.js` and `index.js`. No framework, no build step, nothing loaded from a CDN.

A few rules the project keeps:

- The standard library first. A new dependency needs a good reason.
- The tests assert the rendered HTML and the exact wording. When you change what a page says, change the test on purpose to the new text.
- Tests that read a file from the checkout must cope with CRLF line endings, because Windows CI checks files out that way.
- Never put a real-looking webhook URL or token in a test or a doc, not even a vendor's example: GitHub's push protection blocks the push. Build them at run time in tests (`"hooks.slack" + ".com/..."`), and write `<TOKEN>` in docs.
- Text the UI shows should read like a person wrote it: plain and specific.

## Add or change a recipe

Recipes live in [docs/recipes](docs/recipes/). Each one has:

1. A complete config in a ```` ```yaml ```` block starting with `watches:`. `go test ./internal/docscheck` loads every such block the way `watchglass -config` does.
2. A sample frame in [docs/recipes/samples](docs/recipes/samples/). Only frames you have the right to share, of devices, with nothing personal in view. No photos of people.
3. A check that ties them together, as an HTML comment next to the config:

   ```html
   <!-- sample-check: heat-pump-fault samples/heat-pump-fault.jpg met -->
   ```

   The test crops the frame to the watch's region, reads it with the watch's engine, and checks that Test this region says `met` ("Condition met"), `not-met` ("Condition not met") or `skipped` ("Reading skipped", for a `numeric` watch on `sevenseg` reading a `?`). Add `reads=<text>` to check the exact text (only for `sevenseg`, whose output doesn't depend on the tesseract version). Checks for tesseract skip when it isn't installed, and rapidocr checks skip without Python.
4. A screenshot of Test this region on the sample, in `docs/recipes/img/`.

Point the watch at the frame to take the screenshot: run watchglass from the repository folder with a watch whose source is `ffmpeg:-i docs/recipes/samples/<frame>`.

The same test checks every relative link and `#anchor` in the docs, that no doc uses an indented code block (they get no copy button on GitHub), and that links from the web UI into the docs point at files that exist.

## Record the demo GIF and screenshots

`docs/demo.gif` and the stills in `docs/img/` are recorded from the real UI. Re-record them when the UI changes what they show. The current set shows a meter becoming a kWh counter (the GIF), the watch list (`dashboard.png`), a boiler's E4 with Letters on (`fault-code.png`), a counter holding back a misread (`held-back.png`), the camera-moved warning (`camera-moved.png`), the printer (`region-editor.png`), the scale (`sevenseg.png`), Home Assistant's device page with the Problem sensor on (`ha-device.png`), the add-on open from Home Assistant's sidebar (`addon-sidebar.png`) and the social preview.

- **Use the demo cameras.** `demo:meter` is an electricity meter that climbs 0.1 kWh every 4 seconds from 04821.3 kWh. `demo:printer`, `demo:sevenseg` and `demo:boiler` each play a 40-second loop that holds its last frame (PRINT COMPLETE, 25.3, E4) from 20 s to 40 s after watchglass starts, and again in every loop after.
- **One normal config for the stills and the GIF**, not `-demo`, so there's no demo banner with the temp folder in it: `printer` on `demo:printer` (ocr_match `(?i)print complete`), `bench-scale` on `demo:sevenseg` (numeric above 25, unit kg), `house-meter` on `demo:meter` (value, unit kWh, device class energy, max_rise 1) and `boiler` on `demo:boiler` (sevenseg, letters on, ocr_match `^E4$`), each polled every 2s. Give it an `mqtt:` block pointing at a local broker (mosquitto in Docker will do), so the top bar says "Home Assistant: connected". If you do record with `-demo`, point `TMP` and `TEMP` (Windows) or `TMPDIR` at a neutral folder like `C:\Temp` first.
- **The GIF.** A headless Edge or Chrome (Playwright works) in the dark colour scheme at 960x640, one screenshot per step. Create `electricity-meter` on `demo:meter` with Add a watch, then on its page: Meter or logger, drag a box over the six digits, Test this region (every digit at 100%), Unit kWh, Device class energy (that makes it a counter), Max rise 1, Save & restart watch, and wait for the Live panel's "Counter ... kWh published". That takes 2 × Confirm − 1 readings, five with the preset's Confirm 3: about 25 s at the 5 s interval a new watch starts with (about 10 s if you set Interval to 2s first). Leave the wait out of the GIF. Headless screenshots have no mouse pointer, so draw one in.
- **Watch the two clocks.** The camera image and the Live reading refresh on their own timers, so either can show the new screen first. For `fault-code.png` and `sevenseg.png`, press Test this region about 25 s into a loop, when both the image and Live show E4 or 25.3, so the image still shows it when the screenshot is taken.
- **Held back and camera moved.** Point two counter watches (like `house-meter`) at `examples/demo/fakecam.py --hold 0 --frames <folder>`, one camera each, with a folder of six copies of one meter frame (save one from a `demo:meter` watch's `/watch/<name>/snapshot`). Once the counter has published, restart one camera on copies with the top digit one higher (05821.3): the counter holds it back as too big a jump, with its Accept button. Restart the other on copies moved 16 px right and 7 px down: about 20 seconds later the Live panel says the picture moved, with "Move the box with it" and "The new position is fine". Crop both to the left column, the camera image and the Live panel.
- **ha-device.png.** Home Assistant and mosquitto in Docker, the stills config's broker, and `house-meter` with `stale_after: 1m` on such a camera. Switch the camera to a dark frame (the display off): a minute later Home Assistant's device page shows Value unavailable and Problem on. Take it at 1024 wide in the light theme.
- **addon-sidebar.png** needs a real Supervisor. Run Home Assistant's add-on devcontainer (`ghcr.io/home-assistant/devcontainer:apps`) privileged in Docker with `SUPERVISOR_CHANNEL=stable`, start it with `supervisor_run` inside, and publish the container's port 80 (under a Supervisor, Home Assistant listens on 80 and 8123 only redirects). Load an image built from your checkout into the devcontainer's own Docker as `ghcr.io/darrenhuai/watchglass:<add-on version>` and copy `addon/` to `/mnt/supervisor/apps/local/watchglass`. The Supervisor's install builds with `--pull`, so it fetches the released image: after installing, rebuild `local/amd64-addon-watchglass:<version>` from the same folder with `--pull=false`. Install the Mosquitto add-on, put the stills config (broker `tcp://core-mosquitto:1883`) in `/mnt/supervisor/app_configs/local_watchglass/config.yaml`, turn on Show in sidebar and start the add-on. Take it at 1280 wide in the dark theme once the printer and the boiler have fired, cropped below the watch list.
- **Show a real notification.** If a shot shows a notification, send it to a local receiver, not a public ntfy topic. A few lines of Python's `http.server` that answer 200 to POST and PUT will do. To show a realistic URL like `ntfy+http://ntfy.lan/printer-done`, start watchglass with `HTTP_PROXY` pointing at the receiver: Go sends any non-loopback host through the proxy without resolving it.
- **Make the GIF with ffmpeg**, from the numbered frames, at 10 fps with a single palette:

  ```bash
  ffmpeg -framerate 10 -i s%04d.png -vf palettegen=max_colors=192:stats_mode=full palette.png
  ffmpeg -framerate 10 -i s%04d.png -i palette.png -lavfi paletteuse=dither=none:diff_mode=rectangle -loop 0 demo.gif
  ```

  Keep it under about 16 seconds and 600 KB. Held frames are duplicates, which the rectangle diff makes nearly free. 192 colours look the same as 256 on this UI and save about 10 KB.
- **Stills**: take them at 1440x900 in the dark theme, then crop to the content column plus 24 px each side (about 1200 px wide, so GitHub shows them at a readable scale) and quantize to 256 colours with no dither. Keep each under about 150 KB. Update the alt text in the README to say what the new picture shows.
- **The social preview** (`docs/img/social-preview.png`, 2560x1280, under 1 MB) is a small HTML page screenshotted at 1280x640 and scale 2: the name, a line and some chips on the left, and on the right the Test this region result of a `demo:meter` watch, screenshotted at scale 2. GitHub doesn't take it from the repository: upload it under the repository's Settings, Social preview.
- **Check every frame you keep.** Run tesseract over each still and each GIF frame and look for a path, a user or host name, or a token, then look at each one yourself.

## Roadmap

Roughly in order. If you want to work on one, open an issue first so we can agree on the shape.

- The Home Assistant add-on in the official store (it installs as a custom repository today).
- Template matching triggers ("this icon appeared").
- Several regions in one condition ("A says DONE and B is above 200").
- An optional vision-model engine, off by default and clearly labelled.
