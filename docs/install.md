# Installing watchglass

watchglass is one program with a web UI. Run it in Docker, as the Home Assistant add-on, or as a plain binary. Every way reads the same `config.yaml`, so you can move between them.

- [Docker Compose](#docker-compose)
- [docker run](#docker-run)
- [Home Assistant add-on](#home-assistant-add-on)
- [Binaries](#binaries)
  - [Checking the download](#checking-the-download)
- [What to install for reading text and streams](#what-to-install-for-reading-text-and-streams)
- [Run it as a service (systemd)](#run-it-as-a-service-systemd)
- [On a Raspberry Pi](#on-a-raspberry-pi)
- [go install and building from source](#go-install-and-building-from-source)
- [Updating](#updating)
- [Command-line flags](#command-line-flags)

## Docker Compose

```bash
mkdir -p watchglass/config && cd watchglass
curl -fsSLO https://raw.githubusercontent.com/darrenhuai/watchglass/master/docker-compose.yml
PUID=$(id -u) PGID=$(id -g) docker compose up -d
```

Open http://127.0.0.1:8080 and add a watch.

This needs Docker's Compose plugin. If `docker compose version` says `unknown command` (and `docker compose up -d` complains about an unknown flag `-d`), install it: Ubuntu's own `docker.io` package leaves it out, so `sudo apt install docker-compose-v2`; Docker's own packages call it `docker-compose-plugin`.

- **The image** is `ghcr.io/darrenhuai/watchglass`, built for linux/amd64, linux/arm64 and linux/arm/v7 (about a 238 MB download on amd64; about 610 MB of files once unpacked; `docker images` can report more, because Docker's image store keeps the download as well). It includes ffmpeg and tesseract. It doesn't include Python, so `engine: rapidocr` isn't available in it. `:latest` is the newest release, and every release also has its own tag: the version number from the [releases page](https://github.com/darrenhuai/watchglass/releases) without the `v`. Pin one of those if you'd rather update on purpose.
- **Your files** live in `./config`: `config.yaml` and the history database `watchglass.db`. A missing `config.yaml` is created on first start, with no watches.
- **PUID and PGID** make the container run as you, so it can write to `./config`. Without them it runs as uid 1000, which is fine if that's you. On a NAS (Synology, Unraid, TrueNAS) your uid is often something else, and you'd get a "permission denied" naming the uid it runs as. `docker compose up -d` still says Started when that happens, so if the page doesn't open, run `docker compose logs`.
- **The port** is bound to `127.0.0.1` only. Before you change the `ports:` line to reach it from other machines, add an [`auth:` block](security.md).
- **A camera on the Docker host itself**: inside the container, `127.0.0.1` is the container. Use `http://host.docker.internal:<port>/...` instead. The compose file maps that name on Linux too.
- **A USB webcam or capture card** (`v4l2:/dev/video0`) needs the device passed in and the right to open it. Uncomment the `devices:` and `group_add:` lines in the compose file, or add `--device /dev/video0 --group-add video` to `docker run`. Without the device, the watch's page shows ffmpeg's `No such file or directory`; without the group, `Permission denied`. If it still says `Permission denied`, the host's video group has another number than the container's: put the number `stat -c %g /dev/video0` prints in place of `video`.
- **Try the demo** in the same setup: uncomment the `WATCHGLASS_DEMO=1` lines in the compose file. The demo keeps its files in the container's `/tmp` and leaves `./config` alone.
- **Time zone**: the container runs in UTC, so the times watchglass writes are UTC: in the log, in `history.csv` (where they end in `Z`), in a camera-moved alert, and in the hover text for a moved camera or a failed alert. Add `TZ=<your zone>` (for example `TZ=Europe/Berlin`) under `environment:` in the compose file, or `-e TZ=<your zone>` to `docker run`, to use yours.
- **Health**: the image's `HEALTHCHECK` runs `watchglass -healthcheck`, which checks `127.0.0.1:8080` inside the container. If you change the listen port in the container's command, pass the same `-listen` to the check with `--health-cmd` (or `healthcheck:` in compose), or Docker will call it unhealthy.
- **Updating**: `docker compose pull && docker compose up -d`. `docker compose up -d` alone keeps the image you already have; see [Updating](#updating).

To build the image yourself from a clone instead, comment out `image:` and uncomment `build: .` in the compose file, or run `docker build -t watchglass .`.

## docker run

```bash
mkdir -p watchglass/config
docker run -d --name watchglass --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v "$PWD/watchglass/config:/config" \
  --add-host host.docker.internal:host-gateway \
  --user "$(id -u):$(id -g)" ghcr.io/darrenhuai/watchglass:latest
```

The demo, with nothing to clean up afterwards:

```bash
docker run --rm --pull always -p 127.0.0.1:8080:8080 -e WATCHGLASS_DEMO=1 ghcr.io/darrenhuai/watchglass
```

`--pull always` makes Docker check for a newer image before it starts. Without it, `docker run` uses whatever image it downloaded the first time. To update the long-running container above, see [Updating](#updating).

In a container the start-up line prints the address inside the container (`http://127.0.0.1:8080/`). Which port you open on your machine is decided by `-p`, so keep it `8080:8080` unless you have a reason not to.

## Home Assistant add-on

[![Add the watchglass add-on repository to your Home Assistant](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fdarrenhuai%2Fwatchglass)

Or add `https://github.com/darrenhuai/watchglass` under **Settings → Apps → Install app → ⋮ → Repositories → Add** (**Settings → Add-ons → Add-on Store → ⋮ → Repositories** on Home Assistant versions from before add-ons were renamed apps), then install **watchglass**, start it and turn on **Show in sidebar**. The add-on is experimental: it builds a small layer on the same image on amd64 and aarch64 and opens from the Home Assistant sidebar (ingress), behind Home Assistant's login, with no port open on your network. It was checked on Home Assistant 2026.10.0 with Supervisor 2026.09.3, not yet on Home Assistant OS or a Raspberry Pi. If you want to reach the dashboard directly as well, [addon/DOCS.md](../addon/DOCS.md) says how to map the port and why to add a password first.

## Binaries

Each release has an archive per system. The names don't change between releases, so these links always fetch the newest one:

| System | Archive |
|---|---|
| Linux x86-64 | [watchglass_linux_amd64.tar.gz](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_amd64.tar.gz) |
| Linux ARM64 (Raspberry Pi 4/5 on a 64-bit OS) | [watchglass_linux_arm64.tar.gz](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_arm64.tar.gz) |
| Linux ARMv7 (32-bit Raspberry Pi OS) | [watchglass_linux_armv7.tar.gz](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_armv7.tar.gz) |
| macOS Apple silicon | [watchglass_darwin_arm64.tar.gz](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_darwin_arm64.tar.gz) |
| macOS Intel | [watchglass_darwin_amd64.tar.gz](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_darwin_amd64.tar.gz) |
| Windows x86-64 | [watchglass_windows_amd64.zip](https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_windows_amd64.zip) |

Each unpacks into a folder of the same name, holding the binary, `LICENSE` and `README.md` (and `watchglass.service` on Linux).

On Linux, in one line:

```bash
curl -fsSL https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_amd64.tar.gz | tar xz && ./watchglass_linux_amd64/watchglass
```

That needs curl. Minimal systems such as the `ubuntu` container image have neither curl nor wget, and the line then fails with `curl: command not found` followed by `gzip: stdin: unexpected end of file`. Install curl (`sudo apt install curl`; in a container, `apt update && apt install curl`), or use wget if you have it:

```bash
wget -qO- https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_amd64.tar.gz | tar xz && ./watchglass_linux_amd64/watchglass
```

On first run watchglass creates an empty `config.yaml` in the current folder, then logs a line like `watchglass <version> ready: open http://127.0.0.1:8080/`. Add `-demo` to try it on the built-in cameras first; the demo keeps its own config in the temp folder and never touches `config.yaml`.

### Checking the download

`checksums.txt` on the release page has the SHA-256 sum of every archive. The one-line install doesn't keep the archive, so to check it, download both into one folder and run `sha256sum`:

```bash
curl -fsSLO https://github.com/darrenhuai/watchglass/releases/latest/download/watchglass_linux_amd64.tar.gz
curl -fsSLO https://github.com/darrenhuai/watchglass/releases/latest/download/checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

It prints `watchglass_linux_amd64.tar.gz: OK` for the archive you have and skips the ones you don't. macOS has no `sha256sum`; run `shasum -a 256 --ignore-missing -c checksums.txt` instead. On Windows, in PowerShell, with both files in the current folder, this prints `True` when the sums match:

```powershell
(Get-FileHash watchglass_windows_amd64.zip).Hash -eq (-split (Select-String -SimpleMatch watchglass_windows_amd64.zip checksums.txt).Line)[0]
```

**Windows.** Double-click `watchglass.exe`. It creates `config.yaml` next to itself and opens the web UI in your browser; closing its window stops it. Double-click it again while it runs and it just opens the browser. The exe isn't code-signed, so Windows asks first. If it says "Windows protected your PC", click **More info → Run anyway**. If it says "The publisher could not be verified", click **Run**. From a terminal, stop it with Ctrl+C. Task Manager and `taskkill /F` end it at once. Nothing it has saved is lost. A match or number alert it was still sending goes out again after the next start if its condition still holds; any other alert still waiting is dropped.

To start it at boot on Windows, add a task in Task Scheduler that runs `watchglass.exe` at startup or at log on, and set "Start in" to the folder that holds it: watchglass keeps `config.yaml` and `watchglass.db` in the folder it starts in, and a task starts in `C:\Windows\System32` unless told otherwise. The task's End button ends watchglass at once, as Task Manager does, which is safe. A task started at log on behaves like a double-click: it opens the web UI in your browser and keeps its window open, and closing that window stops it.

**macOS.** A binary downloaded with a browser is quarantined and macOS refuses to open it. `curl` downloads aren't. To clear the flag: `xattr -d com.apple.quarantine ./watchglass`.

**Which version is this?** `watchglass -version`.

## What to install for reading text and streams

| You want to | Install |
|---|---|
| Read text (`engine: tesseract`, the default) | tesseract: `sudo apt install tesseract-ocr`, `brew install tesseract`, or `winget install UB-Mannheim.TesseractOCR` |
| Read seven-segment digits (`engine: sevenseg`) | nothing, it's built in |
| Read hard text better (`engine: rapidocr`) | Python with `pip install rapidocr onnxruntime` |
| Use `rtsp://`, `v4l2:`, `dshow:` or `ffmpeg:` sources | ffmpeg: `sudo apt install ffmpeg`, `brew install ffmpeg`, or `winget install Gyan.FFmpeg` |
| Use `http(s)://` snapshot and MJPEG sources | nothing |

watchglass looks for tesseract on PATH first. The Windows installer puts it in `C:\Program Files\Tesseract-OCR` without adding it to PATH, so watchglass also looks in `%ProgramFiles%`, `%ProgramFiles(x86)%` and `%LOCALAPPDATA%\Programs` (each `\Tesseract-OCR\tesseract.exe`), and on macOS in `/opt/homebrew/bin` and `/usr/local/bin`. Anywhere else, pass `-tesseract /path/to/tesseract`. Restart watchglass after installing an engine. It looks when it starts and logs what it found in one line:

```text
engines: tesseract=C:\Program Files\Tesseract-OCR\tesseract.exe, sevenseg=built-in, rapidocr=not installed
```

For rapidocr, watchglass tries `python3` and then `python`, and keeps the first that can import `rapidocr` and `onnxruntime`. `-python /path/to/venv/bin/python` picks one. Each read starts Python and loads the models (about 4 s on a desktop PC, up to 6, more on a Pi), so give rapidocr watches an interval of 10 s or more. If Python takes more than 15 s to answer when watchglass starts, the line says rapidocr "didn't answer within 15s, checking again in the background". Its watches wait for that second check, which gets up to 2 minutes, and start if rapidocr answers. If it doesn't answer then either, they stay stopped until watchglass restarts.

ffmpeg is looked up on every poll: on PATH, then where winget, Chocolatey and Homebrew put it. Installed one of those ways, it needs no restart. Until it is there, the watches that use it show an error and the rest run.

## Run it as a service (systemd)

The Linux archives include `watchglass.service`. As root, from the unpacked folder:

```bash
install -m 0755 watchglass /usr/local/bin/watchglass
useradd --system --home-dir /var/lib/watchglass --shell /usr/sbin/nologin watchglass
usermod -aG video watchglass   # only for v4l2: (USB camera or capture card) sources
install -m 0644 watchglass.service /etc/systemd/system/watchglass.service
systemctl daemon-reload && systemctl enable --now watchglass
```

The config is created at `/var/lib/watchglass/config.yaml`. Follow the log with `journalctl -u watchglass -f`. The unit listens on `127.0.0.1:8080`; to reach it from other machines, add an `auth:` block first, then change `-listen` in the unit (see [security.md](security.md)). The unit is also in the repo as [examples/watchglass.service](../examples/watchglass.service).

## On a Raspberry Pi

watchglass reads every snapshot itself, so the CPU sets how often a watch can poll. On a desktop PC, a seven-segment watch on a 1280x720 snapshot took about 45 to 85 ms of CPU per poll, and a big box that only reads `?` about 200 ms. The figures were the same with the PC busy or quiet. On a quiet PC with a 640x240 snapshot it took about 30 ms.

A Pi 4 is roughly 10 times slower, and a Pi 3 or Zero 2 W 20 to 50 times. So on a Pi 4, keep intervals at 2 s or more and the watches to a handful; on a Pi 3 or Zero 2 W, use 5 s or more.

If the camera has a smaller snapshot, use it: the cost grows with the size of the picture. The Pi figures are estimates scaled from benchmarks, because watchglass hasn't been measured on a Pi yet. When five polls in a row take longer than the interval, the log and the watch's page say so.

## go install and building from source

You need Go 1.21 or newer. A Go older than the one watchglass's `go.mod` asks for downloads that Go and builds with it. If `GOTOOLCHAIN` is `local` (some Linux packages set it), it stops instead and says which Go it needs; put `GOTOOLCHAIN=auto` in front of the command to let it download that Go:

```bash
go install github.com/darrenhuai/watchglass/cmd/watchglass@latest
```

That puts `watchglass` in `$(go env GOPATH)/bin`. From a clone:

```bash
git clone https://github.com/darrenhuai/watchglass && cd watchglass
go build ./cmd/watchglass
go test -timeout 20m ./...
```

The build needs no C compiler (`CGO_ENABLED=0` works); the SQLite driver is pure Go. To run it from the clone without building: `go run ./cmd/watchglass -demo`.

## Updating

Every way below keeps your `config.yaml` and history. The [releases page](https://github.com/darrenhuai/watchglass/releases) says what changed; `watchglass -version`, or the `ready` line in the log, says which version you are running.

**Docker.** Docker downloads an image once and then keeps using it. The `:latest` on your machine stays the version you first pulled, however many releases come out after it, until you pull again; `docker run` and `docker compose up -d` don't check. With Compose:

```bash
docker compose pull && docker compose up -d
```

With `docker run`, pull the new image, remove the container and start it again with the same command as before (your files are in the mounted folder, not in the container):

```bash
docker pull ghcr.io/darrenhuai/watchglass:latest
docker rm -f watchglass
```

If you pinned a version tag instead of `:latest`, nothing changes until you edit the tag: put the new version from the releases page in its place and do the same.

**The Home Assistant add-on.** When a new version is out, Home Assistant shows the update at the top of **Settings** and on the add-on's page; press **Update**. It rebuilds the add-on on the new image and starts it again. Home Assistant looks for new versions on its own schedule; **Check for updates** in the ⋮ menu of the store (**Settings → Apps → Install app**) looks now. More in [addon/DOCS.md](../addon/DOCS.md#updating).

**The binary.** The download links above always fetch the newest release, so download and unpack the archive again, stop watchglass and put the new binary where the old one was. For the systemd service, from the unpacked folder:

```bash
systemctl stop watchglass
install -m 0755 watchglass /usr/local/bin/watchglass
systemctl start watchglass
```

With `go install`, run the same `go install` line again.

**Going back to an older version.** Put back the `config.yaml` you had before you updated (keep a copy of it when you update). The history database works with both versions. What changes:

- An older version doesn't know the newer settings: it won't start with some of them and ignores the rest without a word. The versions before the `value` watch won't start with that watch type, or with the newer device classes and units, in `config.yaml`.
- Those versions ignore `gate`, `letters`, `counter`, `max_rise`, `stale_after` and the other newer settings. So a gated meter reads every register, a counter becomes a plain measurement in Home Assistant, and a letters watch reads `?` again and stops matching.
- A watch starts fresh, so an alert whose condition still holds goes out once more, if you gave it a `gate` or `letters` after updating, or changed its camera, box, engine, pattern or another of the settings that [start a watch fresh](configuration.md#triggers).
- A version from before the Problem sensor neither updates nor removes it, so Home Assistant keeps each watch's Problem sensor at its last state, even after you delete the watch.

To remove a leftover Problem sensor, publish an empty retained message to `homeassistant/binary_sensor/watchglass-<watch>/problem/config` (with your `discovery_prefix` in place of `homeassistant` if you changed it), for example with `mosquitto_pub -r -n -t <topic>`.

`<watch>` is the watch's name in lower case, with each run of characters other than a to z, 0 to 9, `_` and `-` written as one `-`, and no `-` at either end: `Boiler (main)` is `boiler-main`. For a name with none of those characters, such as 电表, `<watch>` is `watch-` and eight letters and digits; the Problem sensor's MQTT info in Home Assistant shows its topic.

## Command-line flags

| Flag | Default | What it does |
|---|---|---|
| `-config` | `config.yaml` | The config file. Created, with no watches, if it doesn't exist. |
| `-db` | `watchglass.db` | The SQLite history database. Created if missing. |
| `-listen` | `127.0.0.1:8080` | Where the web UI listens. See [security.md](security.md) before widening it. |
| `-base-path` | none | A URL prefix, for a reverse proxy that serves watchglass under a path. See [security.md](security.md#behind-a-reverse-proxy). |
| `-ingress` | off | Home Assistant ingress mode, which the add-on turns on with `WATCHGLASS_INGRESS=1`. Requests from the Supervisor get its `X-Ingress-Path` prefix on every link and skip the `auth:` login; off, the header is ignored. See [security.md](security.md#home-assistant-ingress). |
| `-ingress-from` | `172.30.32.2` | The one address ingress requests come from (the Supervisor's). Only change it to test against a stand-in proxy. |
| `-tesseract` | found automatically | The tesseract binary, when it isn't on PATH or in the usual install folders. |
| `-python` | `python3`, then `python` | The Python that has rapidocr. |
| `-demo` | off | Run the built-in demo: four fake cameras (a printer, a scale, an electricity meter and a boiler) and a watch on each, with their own config in the temp folder, reset on every start. `-config` and `-db` are ignored. The environment variable `WATCHGLASS_DEMO=1` does the same. |
| `-healthcheck` | | Exit 0 if a watchglass answers on `-listen`, 1 if not. For container health checks. |
| `-version` | | Print the version and exit. |

If the port is taken, watchglass says so and suggests another port to start it on from a terminal, for example `-listen 127.0.0.1:8081`.
