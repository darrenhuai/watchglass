# Sources: where the frames come from

A watch's `source` is where watchglass gets a frame from each time it polls. For the URL your camera uses, see the [camera URL cookbook](recipes/camera-urls.md).

| Source | What it reads | Needs |
|---|---|---|
| `http://…` / `https://…` | a snapshot URL (one JPEG or PNG per request), or an MJPEG stream | nothing |
| `rtsp://…` / `rtsps://…` | an RTSP stream, over TCP | ffmpeg |
| `v4l2:/dev/video0` | a Linux webcam or capture card | ffmpeg |
| `dshow:video=Camera Name` | a Windows webcam or capture card | ffmpeg |
| `ffmpeg:<args>` | anything ffmpeg can open, including your own screen; the args go to ffmpeg as they are | ffmpeg |
| `demo:printer`, `demo:sevenseg`, `demo:meter`, `demo:boiler` | the fake cameras built into watchglass: a 3D printer's screen, a scale, an electricity meter and a boiler | nothing |

A webcam or capture card can be opened by one program at a time, so grabs from the same device take turns: two watches on one webcam, or the detail page's snapshot while a poll is running, wait for each other instead of failing.

Watches with the same `source`, `headers` and `tls_insecure` share a picture when they ask for it at the same moment: the first one fetches it and the others use it. Many cameras serve one client at a time and refuse a second, so five boxes on one camera are one request, not five at once. If the addresses differ at all, even by a `?x=1`, each watch asks for its own.

## Snapshot URLs and MJPEG streams

An `http(s)://` source is fetched once per poll. If the answer is a single image, that's the frame. If it's an MJPEG stream (`multipart/x-mixed-replace`, what an ESP32-CAM's `:81/stream`, OctoPrint's `?action=stream` or IP Webcam's `/video` send), watchglass reads the first frame and closes the connection, so the stream isn't held open between polls. Each fetch has 10 seconds to finish. Reading stops once the whole JPEG or PNG has arrived, so a camera that keeps the connection open after the picture, or sends the next one straight after it, gets a reading on every poll. A header line that isn't one, like the date an Eminent EM6220 sends without its name, is skipped (over `http://`), as browsers do.

Images are recognised by their content, not their extension, so a `.jpg` URL that sends a PNG is fine. watchglass reads JPEG and PNG. When the address sends something else, such as the camera's login page or a WebP image, the watch's page says what came instead.

### Logins

Put the user and password in the URL: `http://user:password@192.168.1.42/snapshot.jpg`.

- **Basic auth** works as it is.
- **Digest auth** works too (Hikvision, Dahua, Amcrest and many others). The very first request to a camera goes out with Basic, because watchglass can't know yet which the camera wants; after the camera answers with a Digest challenge, every request uses Digest and the password isn't sent again. MD5 and SHA-256 are supported.
- **Redirects** are followed, and the login goes along when the camera sends watchglass to another path or to its own https port. A redirect to another host, to a different http port or from https back to http gets no login.
- **A wrong password** isn't tried on every poll. See below.
- **Tokens and API keys** go in `headers:`, one `Name: value` per line, the way `curl -H` takes them:

  ```yaml
  headers:
    - "Authorization: Bearer <TOKEN>"
    - "X-Api-Key: <KEY>"
  ```

  `headers:` only exists in `config.yaml`, not in the web UI.

When the camera turns the login down (HTTP 401 or 403, or ffmpeg reporting either for an RTSP source), watchglass waits before asking it again: 10 seconds after the first refusal, then 30 seconds, 2 minutes, 5 minutes, 15 minutes, and every 30 minutes from then on. Many cameras lock the account after a few wrong tries, often for half an hour, and asking on every poll would keep it locked. The wait covers everything that uses that camera with that login: every watch, the snapshot on the watch's page and its refresh. The watch still goes down after `health_after` polls and sends its one alert, and its page says "HOST turned down the login. Trying again in 1m 40s". Fix the password in `config.yaml` and restart watchglass, or add the watch again with the new URL: a new login is tried at once. A password in the URL's path (`rtsp://camera/user=admin&password=…`) is the exception: the wait doesn't tell two of them apart, so restart watchglass after changing one. If you fixed the account on the camera instead, press **Test this region**: it asks the camera even during the wait, and once the camera takes the login the watch carries on at its next poll. A Test the camera also refuses costs one failed login and starts the current wait again (it doesn't lengthen it), so press it after fixing the password, not before. Test asks at most once every 10 seconds per login, so a button pressed again and again (or a script posting to the Test route) can't lock the account: a press inside that gets the last refusal back and says when Test asks again. The wait lives in memory: restarting watchglass tries the login again at once. That is on purpose, since restarting after fixing the password in `config.yaml` is the quick way to try it, and keeping the wait would mean writing a fingerprint of the password to disk. A camera that is off or unreachable is polled as before.

The password is masked on the watch's page, in the log, in alerts and in errors: the source line reads `http://user:xxxxx@…`. A camera that takes the login in the query string (Reolink's `?user=admin&password=…`, or `loginuse=admin&loginpas=…`) or in the path (`rtsp://camera/user=admin&password=…&channel=1`, also with `_` between the parts, as Xiongmai cameras and recorders take it) reads `password=xxxxx`, and so does a token in the URL or the value after an `ffmpeg:` source's `-headers`. It is stored in plain text in `config.yaml`, so keep that file private ([security.md](security.md)).

In the URL, write a `/`, `?` or `#` in the password as `%2F`, `%3F` and `%23`, and a `%` as `%25`. Typed as it is, the URL points at another host, and that host's name is part of the password. The watch's error then says what to write instead of quoting it, and the source line masks more than the password rather than less. An `ffmpeg:` source can't have a space in a password either: write it as `%20`. In a password in the query or the path, write `&` as `%26`: in `password=pa&id=1` the `&id=1` reads as the next parameter, to the camera and to the masking.

### Self-signed certificates

Many cameras and KVMs (Reolink, PiKVM, UniFi) serve HTTPS with a certificate they signed themselves. watchglass refuses those by default, and the watch's page says so: "192.168.1.30's certificate isn't trusted". To accept it for one watch, tick **Certificate: Don't check it** under Polling (it shows for `https://` sources, and for an `http://` one that redirects to https once that fails), or set:

```yaml
tls_insecure: true
```

The same setting is for an old camera whose HTTPS only has TLS 1.0 or 1.1, or ciphers that no longer count as safe. Without it the watch's page says "Couldn't agree on https encryption with 192.168.1.30". With it, a newer camera still gets the best encryption it has.

The watch's header then shows a "certificate not checked" chip. The setting only affects that watch. `tls_insecure` and `headers` only apply to `http(s)://` sources.

## RTSP, webcams and other ffmpeg sources

For these, watchglass starts ffmpeg once per poll, grabs a single frame and lets it exit. There is no decoder running between polls, which is why a watch costs almost nothing while it waits: the watchglass process uses about 25 MB of RAM on Linux with a watch polling a 640x360 snapshot every 2 seconds, and needs no GPU. `docker stats` measures the container rather than the process, so it shows a different figure: 10 to 15 MB for that container on Docker 29. The flip side is that each RTSP poll has to connect and wait for a keyframe, so give RTSP watches an interval of 10 s or more. The interval is the pause after each grab, so with a grab of about 5 seconds a 10 s watch reads about every 15 seconds. A grab that takes longer than 20 seconds is stopped.

- An `rtsp://` source always runs over TCP (`-rtsp_transport tcp`), so a busy Wi-Fi link doesn't drop half the frame. For a camera that only streams over UDP, use `ffmpeg:-rtsp_transport udp -i rtsp://user:password@192.168.1.60:554/stream1` as the source instead. Its password is hidden on the page as an `rtsp://` one is, and its grabs take turns, as a webcam's do.
- `rtsps://` works where the camera offers it (UniFi Protect does).
- A refused RTSP login waits between tries the same way as a snapshot URL's ([Logins](#logins)).
- `ffmpeg:` splits its arguments on spaces, so a value can't contain one. `-f gdigrab -i desktop` works; `-i title=My Window` doesn't.
- ffmpeg isn't bundled with the binaries. The Docker image has it. Without it, the watches that need it say so on their pages and every other watch runs; once it is [installed](install.md#what-to-install-for-reading-text-and-streams), they start reading.

### Your own screen

ffmpeg can capture the screen of the machine watchglass runs on:

| System | Source |
|---|---|
| Windows | `ffmpeg:-f gdigrab -i desktop` |
| Linux (X11) | `ffmpeg:-f x11grab -i :0.0` |
| macOS | `ffmpeg:-f avfoundation -i 1` (the screen's device number; `ffmpeg -f avfoundation -list_devices true -i ""` lists them) |

To capture part of a big screen, add `-offset_x 0 -offset_y 0 -video_size 1280x720` before `-i` (gdigrab and x11grab). On Windows this only works while someone is logged in to that desktop, so not from a service. On macOS the terminal or app running watchglass needs Screen Recording permission. Wayland desktops don't allow x11grab. A watch on a screen grab wants `check_moves: false`: what is around the box on a screen scrolls and changes, and watchglass would take that for the camera moving ([when the camera or the screen moves](configuration.md#when-the-camera-or-the-screen-moves)).

### Cameras watchglass can't read directly

HomeKit, Nest, Ring and other WebRTC-only cameras: run [go2rtc](https://github.com/AlexxIT/go2rtc) next to watchglass and use its snapshot URL, `http://go2rtc-host:1984/api/frame.jpeg?src=cam1`. A camera that's already in Home Assistant can be read through HA's camera proxy (see the [cookbook](recipes/camera-urls.md)).

## My display is sideways

watchglass never turns the frame itself, so a camera mounted on its side shows a sideways picture on the watch's page. That is fine: draw the box on the picture as it is, then set **Rotate** under Preprocess (`preprocess: {rotate: 90}`, or `180` or `270`) and the crop is turned before it is read. It works with every kind of source. [configuration.md](configuration.md#a-display-that-is-sideways) says which value is which.

## When a stream dies

After `health_after` failed polls in a row (3 by default), whether the grab failed or the engine errored on the frame, a watch sends one "down" notification quoting the error, and one more when it comes back. It never repeats while the camera stays down, and it keeps polling the whole time. A frame that arrives and reads as blank (a dark display) is a normal poll with an empty reading, not a failure. The verdict survives a save: a watch that was down stays down until a poll produces a reading again, and recovers exactly once.

The alert titles are `watchglass: <name> (down)` and `watchglass: <name> (healthy)`, with bodies like `<name>: no reading for 3 consecutive polls: …` and `<name>: stream recovered`.

A watch whose polls keep failing logs the error at the first one, again when the error changes, and every 10 minutes while it lasts. A grab that runs out of time counts as the same error whatever ffmpeg printed in it.

A stream ffmpeg can't decode (H.264 or H.265 without the settings it needs, no keyframe, scrambled video) makes it print a line for every frame, tens of KB on each poll. The log and the alert get the first two and the last two different lines of that. When the grab runs out of time like this, the watch's page says something like "HOST sent video ffmpeg couldn't decode within 20s", not that it timed out reaching the camera: the camera did answer.

On Windows, ffmpeg can't always tell a camera that refuses the connection from one that doesn't answer. When it can't, the page says "Couldn't connect to HOST: refused, or no answer".

## When the camera moves

A bumped camera or a screen that slid on its stand puts the box partly off the digits, and the readings go wrong without the stream failing. watchglass notices when the picture around the box moves, says so on the watch's page and offers to move the box with it. See [When the camera or the screen moves](configuration.md#when-the-camera-or-the-screen-moves).

## Adaptive polling

Set `max_interval` above `interval` and a watch doubles its gap between polls while nothing changes, up to `max_interval`, and goes back to `interval` as soon as something does. It's off unless you set it. Backing off also stretches how long `confirm` takes in real time. A failed poll puts the watch straight back on its base interval, so noticing a dead stream is never delayed. A counter with `max_rise` doesn't back off at all: its rise limit is timed in intervals ([rise limit](configuration.md#rise-limit)).
