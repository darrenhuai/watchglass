# Configuration

Everything lives in one YAML file, `config.yaml` by default (`-config` picks another). You rarely need to edit it by hand: the web UI creates watches and saves every field on a watch's page. This page is the reference for when you do.

```yaml
# How many days of readings to keep (default 30; -1 keeps them forever).
history_days: 30

auth:                      # optional, see security.md
  username: admin
  password: change-me

mqtt:                      # optional, see home-assistant.md
  broker: tcp://homeassistant.local:1883
  username: watchglass
  password: <PASSWORD>

watches:
  - name: printer
    source: http://192.168.1.50/snapshot.jpg
    interval: 5s
    region: {x: 0.25, y: 0.45, w: 0.5, h: 0.1}
    trigger:
      type: ocr_match
      pattern: "(?i)print complete"
      confirm: 3
      cooldown: 30m
    notify:
      - ntfy://ntfy.sh/<TOPIC>
```

## Watch fields

| Field | Default | Meaning |
|---|---|---|
| `name` | required | Shown everywhere and used in the watch's URL, so no `/`, `?` or `#`. |
| `source` | required | Where frames come from. See [sources.md](sources.md). |
| `interval` | `5s` | Time between polls. At least `1s`. |
| `max_interval` | off | Adaptive polling: back off up to this while nothing changes ([sources.md](sources.md#adaptive-polling)). On a watch with a `gate`, a skipped poll counts as a change ([cycling displays](#a-display-that-cycles-through-values)). A counter with `max_rise` doesn't back off: it always polls at `interval`, because its rise limit is timed in intervals ([rise limit](#rise-limit)). |
| `health_after` | `3` | Failed polls in a row (no frame, or the engine errored) before the watch counts as down and sends one alert. A frame that reads as blank is a normal poll. |
| `stale_after` | off | With no clean reading for this long (a dark or unreadable display, a closed gate, a camera that is down), Home Assistant shows the Value and Reading as unavailable until the next one ([home-assistant.md](home-assistant.md#when-the-value-goes-unavailable)). At least twice `interval`, so one unreadable frame doesn't make the value unavailable. With `max_interval`, at least `max_interval` plus `interval`: polls slow down to `max_interval` while the reading doesn't change, and it is checked at each poll. A counter with `max_rise` never slows down, so twice `interval` is enough for it. Not on `pixel_change`. |
| `region` | required | The box to read, as fractions of the frame: `x` and `y` of the top-left corner, `w` and `h` its size, all 0 to 1. Drawing it in the UI fills these in. |
| `preprocess` | off | Adjustments before reading text (below). |
| `engine` | `tesseract` | How text is read: `tesseract`, `sevenseg` or `rapidocr` (below). |
| `gate` | none | A second box, for a display that cycles through values: the value is read only on frames where the gate's code matches ([below](#a-display-that-cycles-through-values)). |
| `letters` | `false` | `sevenseg` only: read the letters of fault codes and status words (`E4`, `End`, `Err`) instead of `?` ([the letter table](#letters-on-a-seven-segment-display)). |
| `trigger` | required | When the watch fires (below). |
| `notify` | none | Notification URLs, one per line. See [notifications.md](notifications.md). |
| `tls_insecure` | `false` | Accept a self-signed HTTPS certificate, and an old camera's encryption ([sources.md](sources.md#self-signed-certificates)). |
| `headers` | none | Extra request headers for an `http(s)` source, as `"Name: value"` strings. |
| `unit`, `device_class` | none | How a `numeric` or `value` watch's number is described to Home Assistant ([home-assistant.md](home-assistant.md#units-and-device-classes)). |
| `counter` | `false` | The number only goes up, like a meter's total ([below](#counters)). Always on for the `energy`, `water`, `gas` and `volume` device classes. |
| `max_rise` | none | On a counter: the most the number may go up between two readings ([below](#rise-limit)). |
| `check_moves` | `true` | Notice when the picture around the box moves ([below](#when-the-camera-or-the-screen-moves)). `false` turns it off. |
| `move_alert` | `false` | Also send one alert to the `notify` URLs when it does ([below](#when-the-camera-or-the-screen-moves)). |

Durations are written like `30s`, `5m`, `2h` or `1h30m`.

## Triggers

| `type` | Fires when |
|---|---|
| `ocr_match` | the text read matches `pattern`, a regular expression, after it didn't |
| `ocr_changed` | the text changes to a new value and holds there |
| `numeric` | a number read from the text crosses `threshold`: above it with `op: gt`, below it with `op: lt` |
| `pixel_change` | at least `threshold` percent of the region's pixels changed since the previous poll |
| `value` | never: it reads a number and records it, for a meter or a logger ([below](#numbers-over-time)) |

The three text types fire on an edge: when the condition starts to hold, not on every poll while it holds. To fire again, the reading has to leave the condition and come back.

`pattern` is a [Go regular expression](https://pkg.go.dev/regexp/syntax). Plain words work, `(?i)` ignores case, and `a|b` matches either. For `numeric` and `value`, `pattern` is optional: without it the first number in the text is used; with a capture group, the group's text is used (`"FLOW\\s*([0-9.]+)"`).

**`confirm`** (default 3) is how many readings in a row must agree before watchglass believes them, because a filmed screen flickers and a single frame can be misread. The Live panel shows the count as it builds ("1 of 3 readings in a row needed to fire").

- `ocr_match` and `numeric` count readings that meet the condition, so a value that wobbles while staying above the threshold still counts.
- `ocr_changed` counts identical readings.
- `pixel_change` doesn't use it.

On the seven-segment engine, a `numeric` watch holds back a number written another way than the one it settled on, with more or fewer digits before or after the point (`220` after `22.0`). It waits until that number has been read 2 × `confirm` − 1 times in a row, and then counts all of those readings. A number that has just gone past 10, 100 or 1000 counts at once, also on a display that moves its point (`9.99` to `10.1`).

Leaving takes more evidence than entering: once an `ocr_match` or `numeric` condition has been met, it clears only after twice `confirm` readings in a row that don't meet it. With `confirm: 2` or more, a misread frame or two never sends the same alert again. With `confirm: 1`, one misread frame doesn't either, but two in a row clear the condition, and the same alert can go out again.

A reading that says nothing counts on neither side: a `sevenseg` frame with nothing lit, or a `?` reading the watch skips (a blank line from tesseract or rapidocr does count, as the condition clearing). After 15 minutes of nothing but those (or twice the slowest poll interval, if that is longer), the watch starts fresh. A restart during that spell starts the 15 minutes over, so the watch still forgets, just later. After that, a condition that still holds when the display comes back is reported again once any cooldown ends.

**`cooldown`** delays a repeat alert rather than dropping it. A new state that holds through the cooldown still fires once, at the first reading after it ends; one that goes away before then never fires. `pixel_change` has no edge, so a change that persists fires again once per cooldown.

**Restarts don't repeat an alert.** Each watch keeps when it last fired and what it last settled on in the history database, so restarting watchglass, updating it, or pressing **Save & restart watch** doesn't send the same alert again, and a running cooldown still ends on time. What it settled on is only trusted if the watch read the screen within the last 15 minutes (or twice its slowest poll interval, if that is longer); after a longer break, a condition that holds when watchglass comes back is reported as new, once any cooldown that was running ends. An alert that was not sent (a wrong notify URL, or watchglass stopping before it went out) doesn't count: after you fix the URL and save, or on the next start, a condition that still holds is sent again. A camera that is down when watchglass restarts stays down without a second "down" alert, and the first reading after that sends the one "back up" alert. Unlike a fire, that holds even if the "down" alert didn't go out: it isn't sent again. The down state is kept by watch name, so if you point a down watch at another camera in `config.yaml` while watchglass is off, the watch shows the old camera's error until its first reading, and that reading sends a "back up" alert.

A watch starts fresh, and fires once if its condition already holds, when you change what it looks at or looks for: `source` (a new camera password in the URL doesn't count), `region`, `gate`, `engine`, `letters` and `preprocess` (a `pixel_change` watch uses none of the last three), or the trigger's `type`, and its `pattern`, `op` or `threshold` where the type uses them. Changing `notify`, `interval`, `confirm`, `cooldown`, `unit`, `counter`, `max_rise` or anything else keeps what it knew. Renaming a watch makes it a new one, and deleting a watch deletes what it knew.

A new watch on the UI shows four presets above the trigger fields, which fill them in without saving: **Status text** (`ocr_match` on `(?i)complete|done|error`), **Digit display** (`sevenseg` and `numeric`), **Any change** (`pixel_change` at 20%) and **Meter or logger** (`sevenseg` and `value`).

### Picking a pixel_change threshold

A camera never sends exactly the same picture twice. Sensor noise, JPEG compression, a flickering backlight and a mount that shakes all change some pixels when nothing on the screen does. The threshold has to sit above that noise and below the change you want to hear about, so measure both on your own camera:

1. Draw the box and press **Test this region** with the screen left alone. For `pixel_change` it grabs two frames 1 to 3 seconds apart (the watch's interval, kept in that range) and says how much of the region changed, compared the way the running watch compares each frame with the one before. That's a first look at the noise, from one pair of frames.
2. Save the watch with Threshold `100` and its notify list empty while you measure, and leave the screen alone. At 100, noise alone won't fire it. A frame where every pixel in the box changes at once (the lights go out, the camera restarts or changes its picture size) still fires, but with nothing to notify that sends no alert.
3. Watch the Live panel. Each tile says how much changed since the frame before ("4.2% changed"), and the panel keeps the last 10 readings. Look at it now and then over a few minutes, or longer if the room's light changes (lamps, daylight, a camera that switches to night vision). The highest number you see is your camera's noise.
4. Press Test while the screen does what you want to hear about (a light comes on, a page changes, a number moves on), or watch the Live panel as it happens. That's the smallest real change.
5. Set the threshold between the two: above the highest noise you saw, and below the real change. Then put the watch's notify targets back. If the real change isn't clearly bigger than the noise, no threshold will work; see below.

`confirm` doesn't apply to `pixel_change`: one pair of frames over the threshold fires. `cooldown` stops a run of noisy frames from sending an alert each, but it also hides a real change that comes during it.

On an emulated camera with a shake of 1 to 3 pixels, a flickering backlight, passing hands and an IR switch, the frames with nothing changing moved 9% of the box half the time, 22 to 29% once in a hundred frames and up to 99% when a hand passed or the IR light switched. The real change, a counter going from 984 to 1284, moved only 6 to 22%.

A threshold of 5% sent 112 false alerts an hour, and with a 30 s cooldown only 4 of 30 real changes got their own alert. 40% sent 8 false alerts and missed all 30 real changes.

The same camera held to a shake of at most 1 pixel, with no flicker, moved at most 4.4% when still, and the change always moved more than 5%, so 5% separated them.

So a camera that shakes by more than a pixel, or whose picture flickers (auto exposure hunting, an IR light switching on and off, a backlight beating with the camera's frame rate), may have no threshold that works. Then:

- Mount the camera so it can't move: a bracket, not a shelf that a door or a fan shakes.
- Steady the light: fixed exposure if the camera has it, IR or night mode off, a lamp that stays on.
- Draw a smaller box around only the part that changes (a status light rather than the whole panel), so the change is a bigger share of the box.
- Use a text watch if what changes is words or digits. `ocr_changed` or `ocr_match` with `confirm` ignores a picture that moves while the text stays the same.

## Numbers over time

Most screens worth reading show a number you want to keep, not a moment to be told about: a meter's total, a tank level, an instrument's reading. A `value` watch reads that number and records it. It has no `op` or `threshold` and never sends an alert (a camera going down still does, if it has `notify` URLs).

```yaml
watches:
  - name: house-meter
    source: http://192.168.1.70/snapshot.jpg
    interval: 30s
    region: {x: 0.39, y: 0.13, w: 0.19, h: 0.07}
    engine: sevenseg
    unit: kWh
    device_class: energy
    max_rise: 5
    trigger:
      type: value
      confirm: 3
```

The number goes to Home Assistant's Value sensor, into the history with each reading, and out again as a CSV file ([below](#readings-out-as-csv)). **Test this region** shows the number the watch would record.

It settles the way a `numeric` watch's Value does: it is the middle of the last 2 × `confirm` − 1 numbers read, so with the default `confirm: 3` a misread frame or two never shows. A reading with a `?` in it, or with nothing read, publishes nothing.

On the seven-segment engine, a number written another way than the one the watch settled on, with more or fewer digits before or after the point (`220` after `22.0`), publishes nothing until it has been read 2 × `confirm` − 1 times in a row. A number that has just gone past 10, 100 or 1000 is published at once, also on a display that moves its point (`9.99` to `10.1`).

### Counters

A counter is a number that only goes up: kWh, m³ of water or gas, litres through a pump. Set `counter: true`, or give the watch the `energy`, `water`, `gas` or `volume` device class, which are always counters. Home Assistant then gets the Value as a running total (`total_increasing`), which is what its Energy dashboard reads ([home-assistant.md](home-assistant.md#meters-and-the-energy-dashboard)).

A counter never goes down. A value lower than the last one published is held back: it isn't published and isn't recorded as the value, the log says so once, and the Live panel says "Held back: 1234.5 kWh is lower than the last value 1240.1 kWh". When the display shows the last value or more again, the watch carries on. The last value is kept in the history database, so a lower reading just after a restart is still held back.

If the meter really was replaced or reset, press **Accept** under the held value on the watch page. The lower value becomes the counter's new start, and the readings from it up are published. The accept is saved at once, so a restart before the next reading keeps it.

A display that goes back to 0 every day, such as a solar inverter's energy today, is held back after each reset until you press **Accept** or it passes the old value. Use the lifetime total if the display shows one.

### Rise limit

`max_rise`, in the watch's unit, is the most a counter may go up between two readings. It keeps a misread digit out of the total: an 8 read for a 3 is thousands of kWh. Set it well above the most the meter can move between two polls. For a house polled every 30 s, `max_rise: 5` kWh is plenty. Polled once an hour, a house with an electric car needs `max_rise: 25`.

A counter with `max_rise` always polls at `interval` and doesn't back off to `max_interval`, because the limit is timed in intervals: a 15 minute wait at a 30 s interval would let a misread up to 33 × `max_rise` pass for the meter climbing.

A rise above the last value published is judged like this:

- **Up to `max_rise`**: published, as any value is.
- **More than `max_rise`**: held until 2 × `confirm` − 1 readings in a row agree on it (at least 2; 5 with the default `confirm: 3`). A reading agrees when it is within `max_rise` of the one before, no more than 3 × `max_rise` above it, or still climbing at the meter's pace. A digit misread on one frame drops back and doesn't reach Home Assistant. With `confirm: 2` or more, neither does one misread on two frames in a row, or two different misreads in a row. With `confirm: 1`, two readings in a row that agree are enough.
- **Too fast for the meter**: more than 4 × `max_rise` in one `interval` from the meter as last read, plus `max_rise` (or the meter's pace, if faster) for each further interval. This is a misread that stays: glare, a ghost segment, a box nudged onto the wrong digit. It waits for **Accept** however many readings agree.
- **More than 100 × `max_rise`** (500 kWh with `max_rise: 5`, about a month of a home's use): always waits for **Accept**, however long it took. After the accept the limit counts from the accepted value. The first value a watch ever publishes has no limit.

Too fast is timed from the meter as last read: the last reading the watch trusted, one within the limit or one that agreed. A reading below the last value, a misread held back, or one that agreed with nothing doesn't count, so the time runs on from the reading before. When a value was published later than that, as on the first reading after a dark spell, the rise is timed from that value too. It is held if either one says it is too fast.

Right after a restart or a Save with nothing held, the time counts from a little before the last value published, at 4 × `max_rise` per interval.

While a rise is held, a short stop counts as time the meter could climb in, as a dark spell does. After a longer stop, a reading below the held one is timed as right after any restart.

A stop is short when watchglass starts again less than 10 minutes (or three intervals, if longer) after it last saved the hold. It saves the hold at the first poll a minute or more after the last save, so that can be up to a minute and an interval before it stopped. At a 30 s interval, any stop of up to 9 minutes is short; at a 5 minute interval, any stop of up to 10.

While a value is held, the Live panel on the watch page says why, the log says so once, and Home Assistant's Problem sensor is on with the reason. For a rise the panel says one of these:

- "Held back: 5120 kWh is 300 above the last value 4820 kWh in one reading": too fast.
- "... A rise of more than 500 kWh (100 times Max rise) always waits for Accept": too big.
- "... It may be the same misread as before (4845.1 kWh then)": after a long gap (below).
- "... which was read 3 days before it was last published. How fast it rose isn't known": after a dark spell (below).

If the meter really shows the held value, press **Accept** under it. The value is saved at once, published with the next reading, and the limit counts from it. A held rise stays held through an odd frame, a dark spell, a restart, a Save or **Move the box with it**, until you accept it or the meter itself is followed again.

#### When the real meter waits for you

The limit can't always tell the meter from a misread. Then the right value is held too, with Problem on, until you check the meter and press **Accept**. The Energy dashboard adds nothing meanwhile, then the whole rise at once.

- **A camera that froze** on one frame and then shows the meter far ahead in one poll. Nothing tells that from a misread.
- **watchglass was off for weeks** and the meter climbed more than 100 × `max_rise`.
- **A long dark spell or stop while a misread is held.** The counter follows a meter that climbed to the held value only after a short gap: dark or stopped for less than about 10 minutes (or three intervals, if longer), with the reading where the meter's earlier pace puts it. After a longer gap, a reading close to the held value stays held, even the real meter. A house uses less at night, so a misread can land right where the meter is. Close is from `max_rise` below it up to where the meter could have climbed since.
- **A meter that caught up with a held misread.** With a misread 30 kWh above the last value, a meter that climbed 25 kWh or more during such a gap is held: about a day at 1 kW. A held value that stayed put while the meter climbed up to it is held the same way.
- **One misread frame while a real rise is being confirmed.** After a dark night, a camera outage or a stop, or when the meter makes a big step, a rise of more than `max_rise` needs readings that agree. One misread frame among them can leave the right reading held as too fast, even when every later reading is right. It happens less if you light the display, or set `max_rise` above what the meter uses in a night; a higher `max_rise` also lets bigger misreads through.
- **An odd frame, a restart or a Save among the first readings after a dark spell.** The real meter is held if it climbed more than 12 × `max_rise` meanwhile (20 × with `confirm: 5`). The panel says how fast it rose isn't known.
- **A too fast jump while a smaller rise is being agreed on.** The smaller one can be held until you accept it too.
- **`max_rise` set too low.** A meter that climbs faster than `max_rise`, steadily or unevenly (3, then 15, then 3 with `max_rise: 5`), reaches Home Assistant 2 × `confirm` − 1 readings late. If one of those readings is misread, the right reading can stay held until you accept it. If the page keeps showing a rise held back while the meter really is climbing, raise `max_rise`.

#### What can still get through

These sizes come from tests at a 30 s interval with `max_rise: 5` and the default `confirm`, unless it says otherwise. Each needs the readings to agree on the misread.

- **A smaller misread below a held one.** It is timed from the meter as last read, before the first misread, at `max_rise` per interval: up to about 120 kWh after a 10 minute hold. A restart, a Save or a stop of up to 9 minutes adds its time the same way. The first misread showing again after a bigger one took the hold over is judged the same way.
- **The same after a longer stop:** any stop over 10 minutes, and some between 9 and 10 ([how the time is counted](#rise-limit)). The smaller misread is then timed as right after any restart. After +1000 was held 2 minutes and watchglass was stopped 12, up to 500 kWh got through.
- **One right after a restart or a Save,** with nothing held: up to about 16 × `max_rise` (80 kWh) after a Save and about 19 × after a 20 second restart, and about 57 × after a Save at a 5 s interval. The longer watchglass was stopped, the bigger: up to 480 kWh after a 10 minute stop, and 500 after longer.
- **One after a small misread was published.** The counter is then a little ahead of the meter. The right readings below it don't count as reading the meter, so the misread that gets through grows: 120 kWh above the last value after 10 minutes, 320 after 30 minutes and 500 after an hour. A Save or a restart in that time makes it grow four times as fast: about 420 to 430 kWh after 10 minutes, 500 after half an hour. If the page holds the right value back as lower, press **Accept** under it, and the limit counts from there.
- **A misread that flickers:** too high by some amount, then by twice that, then by the first amount again (+30, +60, +30 kWh). It passes for a meter climbing unevenly if the first amount is up to about 30 kWh.
- **Any misread at a 2 s interval,** since the limit grows with every poll. With `confirm: 2`, a smaller misread after a 10 minute hold gets through up to 500 kWh with `max_rise: 5`, and up to 100 with `max_rise: 1` ([the cycling meter recipe](recipes/meter-cycling-obis.md) uses 1). So does one right after any Save or restart, with nothing held.
- **One close to the meter:** up to 4 × `max_rise` (20 kWh) above it in one interval passes for the meter climbing.

On a `numeric` watch that is a counter, a reading the counter holds back doesn't count toward the alert either, so an alert doesn't fire on a number the Live panel calls a misread. Until a lower value is accepted, the alert waits too.

If a wrong high value did get through (no `max_rise`, or a misread close enough to the real value to pass for the meter climbing), the counter then holds back every right reading as lower; [home-assistant.md](home-assistant.md#meters-and-the-energy-dashboard) says how to put it right. Give every meter a `max_rise`.

### A display that cycles through values

Many meters and heat pumps show one number at a time and step through several: the import total, the export total, tariff 1, tariff 2, each for a few seconds with a code beside it (`1.8.0`, `2.8.0`) and often a blank frame between. The numbers look alike, so a pattern can't tell them apart, and two watches would read two different frames. A `gate` is a second box on the same watch, around the code:

```yaml
watches:
  - name: meter-import
    source: http://192.168.1.70/snapshot.jpg
    interval: 2s
    engine: sevenseg
    region: {x: 0.31, y: 0.35, w: 0.56, h: 0.22}
    gate:
      region: {x: 0.15, y: 0.35, w: 0.15, h: 0.12}
      pattern: '^1\.?8\.?0$'
    unit: kWh
    device_class: energy
    max_rise: 1
    trigger:
      type: value
      confirm: 2
```

Every poll reads the gate first, from the same frame as the value. When the gate's reading matches its `pattern`, the value box is read and used as it would be without a gate. When it doesn't (another phase, a blank frame, a flash), the poll is skipped:

- Nothing is published to Home Assistant, settled or recorded in the history. The history has no row for a skipped poll, so `history.csv` holds only the gated phase's readings. The one exception is the watch's health in Home Assistant: a skipped poll still shows it online, so a gate that has never opened doesn't leave that sensor unknown.
- It counts toward neither side of `confirm` or the leave rule: three readings above a threshold with other phases in between are still three in a row.
- It isn't a failed poll. The camera answered and the gate was read, so a gate that never opens doesn't take the watch down, the same as a blank display. Instead the Live panel says how long the gate has been closed and the last code it read. A blank frame between phases doesn't count as a code, nor does the `?` the seven-segment decoder reads on one.
- Once the gate has been closed for `health_after` polls and 5 minutes, the panel says so plainly ("Gate closed for 12 min (last saw '2.8.0')"), the watch list tags it, and the log says it once. The watch list also says "gate closed" beside **No readings yet** for a watch whose gate hasn't opened since it started. That is what a gate box off the code, or a pattern that never matches, looks like.
- A long closed spell is treated like a long blank one. Once nothing has been read for 15 minutes (or twice the slowest poll interval, if that is longer), the watch forgets what it had settled on, so a condition that still holds when the gate opens again is reported again, subject to `cooldown`. The normal cycle, with the phase you want every few seconds to a minute, never gets near that.

A gate that the engine fails to read is a failed read, like a value it fails to read.

`gate` takes:

| Field | Default | Meaning |
|---|---|---|
| `region` | required | The box around the code, as fractions of the frame like `region`. |
| `pattern` | required | A regular expression the gate's reading must match. Anchor it with `^` and `$` when one code is part of another (`2` and `12`). The seven-segment decoder can miss a small dot and read `1.8.0` as `1.80` or `180`, so make the dots optional: `'^1\.?8\.?0$'`. A seven-segment digit the decoder wasn't sure of never opens the gate. |
| `engine` | the watch's | How the code is read, when it is printed differently from the value. Every poll reads the gate, so a slow engine makes every poll slow: rapidocr starts Python for each read and takes seconds, long enough to miss a phase that shows for a few seconds. Use `sevenseg` or `tesseract` when either reads the code. |
| `preprocess` | the watch's | The code's own preprocessing, written like `preprocess`. |

Pick a short `interval`: the watch only sees the phase you want when a poll lands on it. With phases a few seconds long, poll every 1 or 2 seconds. `max_interval` works on a gated watch, but a skipped poll counts as a change and puts it back on `interval`. So a gated watch only backs off while the gate stays open on the same value, and polls that slowed down can't fall out of step with the cycle and miss the phase for minutes. In practice a display that keeps cycling polls at `interval`.

On the watch page:

1. Tick **Use a gate**.
2. Draw the gate box, which is dashed and blue. **Value box** and **Gate box** under the image, or a click inside a box, pick which one you are moving. The first drag after ticking draws the gate box, and after that a drag works on the one picked.
3. Press **Test this region**. It reads both boxes from one frame and says whether the gate was open.

Changing the gate starts the watch fresh, like changing its region. The [cycling meter recipe](recipes/meter-cycling-obis.md) has a tested example.

### Readings out as CSV

Every watch's page links **Download readings (CSV)**, which is `/watch/<name>/history.csv`. Each row is one reading, with these columns:

- `time`: ISO 8601 with the zone (`2026-10-28T14:03:05+01:00`). In the Docker image that is UTC unless you [set `TZ`](install.md#docker-compose).
- `reading`: the text read. A reading that starts with `=`, `+`, `-` or `@` gets a `'` in front, so a spreadsheet shows it as text instead of running it as a formula. A plain number such as `-12.5` is left as it is.
- `value`: the number published with it. It is empty when there was none, and for readings recorded before v0.1.13, which kept only the text.
- `fired`: `true` when the reading fired the watch, `false` otherwise.

Add `?from=` and `?to=` with a date (`2026-10-01`) or a time (`2026-10-01T08:00:00+02:00`) for a range; `to` takes in the whole of a date. The download is behind the same login as the pages, and works under `-base-path` and through the add-on. It is written out as it is read, so a long history doesn't fill memory. If the history can't be read partway through, the download fails rather than stopping short as if that were all.

```bash
curl -u admin:<PASSWORD> -o meter.csv "http://watchglass.local:8080/watch/house-meter/history.csv?from=2026-10-01"
```

## Preprocess

These only affect reading text; `pixel_change` always compares the raw crop. Tune them with **Test this region**, which shows the crop after preprocessing next to what was read.

```yaml
preprocess:
  rotate: 90        # 90, 180 or 270: turn the crop this many degrees clockwise; 0 is off
  grayscale: true
  invert: false     # light text on a dark screen often reads better inverted
  threshold: 128    # 1-255: turn every pixel black or white at this level; 0 is off
  upscale: 2        # 2-4: enlarge small text; 0 or 1 is off
```

`rotate` runs first, then `upscale`, then `grayscale`, `invert` and `threshold`.

For `sevenseg`, leave `threshold` (**Binarize** in the UI) off on a reflective LCD. One threshold for the whole box loses the digits at the dim end when the light is uneven, and the decoder picks its own levels and evens out the light. On 28 photos of reflective LCDs, 17 read right with it off; across five Binarize levels, 17 of 140 tries did.

### A display that is sideways

A phone on its side, an ESP32-CAM screwed in at a right angle, a meter whose LCD faces the wrong way: tesseract, `sevenseg` and rapidocr all need the text upright. `rotate` turns the crop a quarter or half turn before it is read: `90` when the tops of the letters point left in the picture, `270` when they point right, `180` when the display is upside down. In the UI it is **Rotate**, the first control under Preprocess. Try a value and press **Test this region**: the result shows the turned crop.

The region doesn't change. It stays a box on the picture as the camera sends it, and the page keeps showing that picture unturned; only the crop is turned. The crops in the Live panel, the picture attached to an ntfy alert and Home Assistant's snapshot are the turned crop too, so they arrive the right way up.

`rotate` takes those four values and nothing in between. A display that leans a few degrees is a different problem: see the `ffmpeg:` source trick in the [seven_segments recipe](recipes/from-seven-segments.md#setting-by-setting), or straighten the camera.

## OCR engines

| `engine` | Reads | Needs |
|---|---|---|
| `tesseract` (default) | printed text: LCD menus, console output, status lines | the tesseract program ([install.md](install.md#what-to-install-for-reading-text-and-streams)) |
| `sevenseg` | seven-segment digits: scales, meters, thermostats, appliance timers | nothing, it's built in |
| `rapidocr` | printed text tesseract struggles with: low contrast, small or stylised fonts, odd angles, several lines at once; sometimes a [digit display `sevenseg` can't read](#rapidocr-on-digit-displays) | Python with `pip install rapidocr onnxruntime`; not in the Docker image |

tesseract reads the region as **one line of text**. Draw the box around a single line; two watches on the same camera are cheap if you need two lines. rapidocr reads a block of lines, joined with spaces.

A watch that needs an engine this machine doesn't have doesn't start. Its page, the watch list and Home Assistant's Problem sensor say what to install, and the other watches run. Install the engine and restart watchglass. rapidocr gets 15 seconds to answer at start-up. If it takes longer, as it can on a busy machine, its watches wait while watchglass checks again for up to 2 minutes, and start if it answers. A `sevenseg` watch runs on a machine with no tesseract at all.

### How `sevenseg` reads digits

It's a geometry decoder, not a font model: it finds each digit's bars, checks the seven segment positions and returns the digits joined (`23.5`, `-8.0`, `1:23`). It works out the polarity itself, so LEDs and LCDs both read without `preprocess`. A decimal comma reads as a point (`0000,00` reads `0000.00`); two points side by side, which no display draws, read `?`. A colon reads whether its dots sit near the middle or level with the top and bottom bars, and when they lean with italic digits. Smaller digits after the point, as on many thermometers, read too, as do a clock's smaller seconds.

**Light and shadows.** On an unevenly lit LCD, a digit that doesn't read at first is read again with the light evened out, and that second reading is dropped where it lights segments the first saw unlit. Under very uneven light a clean reading is read evened out too, and a digit the two disagree on reads `?`. Last digits that stand apart and come out paler are read again on their own; if they still don't read, the reading usually ends in `?` rather than being a shorter number.

**The edge of the box.** A bar alone at the edge of the box (the window's frame, a reflection) reads `?`, not `1`. So usually does a digit the box cuts through, the left half of a 0 after the point, or the stub of a cut bar. Cut far enough in, a digit can read as another (a 9 cut down the middle as `3`, a 7 as `1`).

A digit wholly outside the box can't be noticed, nor a sliver of a pixel or two at its edge, so leave a margin of about half a digit. A lone `1` needs a box drawn close round it, though, or it looks like the window's edge and reads `?`.

**What `?` means.** A glyph whose bars spell no digit (a letter, a half-lit segment) reads `?`, so `E4` reads `?4` unless the watch has `letters: true` ([below](#letters-on-a-seven-segment-display)). So does a digit read below 40% confidence that could be another digit (a 0 whose middle bar is nearly lit may be an 8). What the triggers do with it:

- `numeric` skips every reading with a `?` (`?5.5` may be 15.5): it doesn't count towards `confirm`, change the watch's state or reach Home Assistant. A frame with no digits at all (a display dark between refreshes) is skipped the same way, so it doesn't start the count over.
- `ocr_match` sees the `?` as text, so a pattern can match it on purpose; a reading with a `?` the pattern doesn't match is skipped. The `?` of a digit read below 40% never matches: a 52 with its 5 half lit by glare, read `?2`, isn't taken for a fault code.
- `ocr_changed` takes a reading with a `?` that fits the last stable text (`?2.5` after `22.5`) as that text read partly, not as a change; one that doesn't fit (`?` after `0:04`, or a blank frame) is a change, so a washer's End and a display going dark still fire. A whole reading that fits a partly read text (`22.5` after `?2.5`) takes its place without firing, and a change that only ever reads with a `?` in the same place (`12:3?` after `12:34`) waits for a frame that reads it whole.
- A `?` reading the watch skips, or takes as its text read partly, doesn't reach Home Assistant's Reading either; one the pattern catches on purpose does.

### Letters on a seven-segment display

A boiler shows `E4`, a washer `End`, a meter `OL` (which reads `0L`, below). With `letters: true` on a `sevenseg` watch (**Letters** on the watch's page, shown while Engine is sevenseg) the decoder reads the letters a seven-segment display can draw, in the case the displays draw them:

| Letter | Lit bars | Letter | Lit bars |
|---|---|---|---|
| `A` | a b c e f g | `n` | c e g |
| `b` | c d e f g | `o` | c d e g |
| `C` | a d e f | `P` | a b e f g |
| `c` | d e g | `r` | e g |
| `d` | b c d e g | `t` | d e f g |
| `E` | a d e f g | `U` | b c d e f |
| `F` | a e f g | `u` | c d e |
| `H` | b c e f g | `y` | b c d f g |
| `h` | c e f g | `-` | g |
| `J` | b c d e | | |
| `L` | d e f | | |

(a is the top bar, b and c the right-hand bars from the top, d the bottom, e and f the left-hand bars from the bottom, g the middle.)

A letter whose bars are a digit's reads as the digit: `O` is `0`, `S` is `5`, `I` is `1`, `Z` is `2`, `g` is `9` and `B` is `8`, so write `L0` in a pattern for a display that shows `LO`. `b` is a `6` without its top bar, which a glancing light often leaves too faint, so it reads `6` and is `b` only beside another letter (`bE`, `Prob`): `b1` reads `61`. `y` and `U` are a `9` and a `0` without the top bar, so they read only when two of the decoder's thresholds agree, or beside another letter (on a crop with `threshold` set, which has one level, only beside another letter).

On a display with thick bars, most often a slanted one, an `L` can read as `1` with a point after it, the end of its foot taken for a decimal point (`LO` read `1.0` and `L1` read `1.1` in our tests, letters on or off). A fault code can't be tested until it shows, so if the display never shows numbers like `1.5`, use a pattern that takes both, such as `^(L|1\.)[0-9]+$`; a `numeric` watch that needs only whole numbers can use the boiler recipe's `^([0-9]{1,3})$`, which skips `1.1`. Where the L's side bars don't read as a whole `1`, the L reads: a multimeter's `.0L` reads `?0L`.

Two dashes or more read as them (`--`, a display standing by); a single dash reads `?`, since a digit eroded to its middle bar looks the same.

Letters are read more carefully than digits, because a digit with a bar missed looks like a letter (a 0 cut along the top is a `U`). A letter reads only at 40% confidence or more, where no other threshold reads a digit, from a glyph as tall as the digits (or a lower-case one in the lower half of the row), off the box's edge, the housing and the window's rim, and not touching ink that spelled nothing (the rest of a digit that came apart); otherwise it is `?`.

The lower-case `c`, `n`, `o`, `r` and `u` read only within a digit's width of a capital letter, or of another lower-case letter that is (`End`, `Err`, `nCr`, `oPEn`), because the lower half of a pale digit looks like a `u`. Smaller tenths and a clock's smaller seconds stay digits.

Off (the default), every watch reads as before this setting existed. Turning it on or off starts the watch fresh, like a change of engine ([triggers](#triggers)), so a fault code already showing alerts once more.

A letter is never part of a number: a `numeric` watch, and its Value in Home Assistant, skip a reading with a letter as they skip one with a `?` (`E4` is never 4, `E1.5` never 1.5).

`ocr_match` and `ocr_changed` see letters as text, so `^E[.]?[0-9]+$` catches a boiler's fault codes and `^End$` a washer's end screen (the [boiler](recipes/heat-pump-boiler-panel.md) and [appliance](recipes/appliance-time-remaining.md) recipes), which a hand or a glare can't fake. The `[.]?` is for `E.4`: on a display that leans left, or a camera turned a few degrees anticlockwise, an E or a C can read with a point after it. Test shows each letter as a chip with its confidence.

**Test this region** shows one chip per glyph with its confidence; below 60 it's shown in red, and that's the digit to worry about. When the reading shows a `?` where the chip shows a digit, the decoder saw that digit below 40% and it could have been another one, so the watch doesn't act on it. To set the watch up:

- Draw the box around the digits with a little room. Leave out units and labels; some of the bezel or housing in the box is fine, and Test shows if it isn't.
- Get the digits about 30 pixels tall in the camera's picture. Smaller ones are enlarged: on clean test images digits down to 10 pixels tall read, but of six real photos with digits under 30 pixels, two did.
- Leave `upscale` off. The decoder's own enlarging is smoother: on the 75 photos of seven-segment displays we test with, `upscale: 2` read fewer of them right (46 against 53, and 11 against 17 of the 28 reflective LCDs).
- Keep the camera close to head-on. The decoder expects upright digits and copes with a mild slant, not a strong one, nor a display on its side ([turn the crop](#a-display-that-is-sideways) for that).

A `numeric` or `value` watch on this engine holds back a number written another way than the one it settled on, with more or fewer digits before or after the point (`220` after `22.0`, `23` after `23.5`). It waits until that number has been read 2 × `confirm` − 1 times in a row. A number that has just gone past 10, 100 or 1000 counts at once, also where the point moves (`9.9` to `10.1`, `99.8` to `101`).

#### What can still be read wrong

Each of these can give a wrong number rather than a `?`, and Test notes only small digits. A wrong digit often comes back in every frame, so a higher `confirm` doesn't help: press Test while the display shows the digits named below, and give a counter a `max_rise` ([rise limit](#rise-limit)). The examples are from our tests, most of them on drawn displays.

- **Small digits.** Under about 18 pixels, where a bar is 2 to 3 pixels thick, a colon or point can be lost or invented, in a tight box too (`1:05` read `105`, `4096` read `40.96`). Test says when the digits it read are under 18 pixels tall, and how tall, or when it read none in a box under 18 pixels tall. Move the camera closer, or check several frames.
- **Digits a little bigger than that.** Test adds no note for these. On photos shrunk to 19 to 22 pixels, a colon or point was still lost now and then (`12:05` read `1205`, `22.5` read `225`), and more rarely a digit read as another (`8.34` as `9.34`). On drawn displays with very thick bars, a colon was invented at 20 pixels (`300` read `3:00`) and a digit read as another up to about 28 pixels (`4096` read `5096`).
- **Slanted digits**, mostly leaning right, the usual italic. A 3 read as 8 at 22 pixels. On bold digits leaning right a 7 read as 3 (`17:28` as `13:28`, `7.1` as `3.1`) from 30 to 108 pixels, less often on bigger digits; its chip was red, but a watch still uses the number.
- **A point that is pale, touching or very close to its digit.** A point much paler than the digits can be missed at any size (`23.45` as `2345`). On digits leaning right, a point touching its digit or a pixel away was lost at every size we tried (`23.5` as `235`, `12.34` as `1234`). A camera's small, compressed sub-stream can lose a point or a last digit at any size. Check on several presses that the point is there.
- **A smaller digit after a point the camera doesn't see.** A smaller 1, 4 or 7, which have no bottom bar, can be left out: `22.4` reads `22`, and `22.7` can read `22-`. Other digits there usually read `?` where the point should be (`22?0`).
- **One digit, or one bar, much paler than the rest** (glare or a shadow along the top of the glass, a worn segment). With one bar about a fifth paler than the others, a digit could read as another at full confidence: a 7 as 1, an 8 as 0, a 9 as 3. A much dimmer digit can be left out, slanted or not (`88.88` as `8.88`).
- **A shadow on an LCD.** Where a shadow's edge falls across the digits, a digit can read as another, most often a 1 as a 7 (`21.1` as `27.7`), and a last 1 in the dark end of a shadow can be left out (`941` as `94`). Light the display evenly, and press Test while the shadow is there.
- **A degree sign straight over smaller digits** can be taken for part of the digit under it, or the point lost: on one thermometer's photo, its digits painted to other readings, `25.7` read `25.1` and `22.1` read `221` at about 36 to 42 pixels. Check while the last digit is a 1, and while it is a 7.
- **An `L`** can read as a `1` and a point (`L1` as `1.1`, [above](#letters-on-a-seven-segment-display)).
- **A colon** can read as a 1 at times made of 1, 4 and 7 (`4:41` as `4141`), also at 30 to 45 pixels. Give a clock's watch a pattern that needs the colon, such as `^([0-9]+):[0-9]{2}$`: a reading without it then gives no Value, though the Reading shows it.

### rapidocr

rapidocr runs the PaddleOCR PP-OCR models through the [RapidOCR](https://github.com/RapidAI/RapidOCR) Python package. watchglass doesn't link it: each read starts Python, hands it the crop and reads the text back, so the binary stays small and static and the engine stays optional. `pip install rapidocr` alone isn't enough; `onnxruntime` is what runs the models. Each read takes about 4 s on a desktop PC, up to 6, and more on a Pi, so give these watches an `interval` of 10 s or more.

watchglass runs rapidocr with its text-direction check off. That check is meant for photographed pages that may be upside down, and it turns digit displays over: with it on, 14 of the 73 digit displays below had some or all of their digits read upside down, with full confidence (`12:05` as `50:21`, `8.34` as `hE8`). With it off, rapidocr no longer turns text that really is upside down. If the display is upside down in the camera's picture (a camera mounted the wrong way up), set `rotate: 180` ([a display that is sideways](#a-display-that-is-sideways)); Test this region shows the turned crop. A rapidocr watch on such a display that read fine on 0.1.12 or earlier needs it now.

#### rapidocr on digit displays

`sevenseg` is the engine for seven-segment digits, and rapidocr is worth a try only on a display `sevenseg` can't read. On 73 photos of real digit displays (clocks, meters, thermostats, pumps, VFDs, scales), each with a box drawn round its digits:

| | read exactly | confidently wrong | unsure or nothing |
|---|---|---|---|
| `sevenseg` | 53 | 0 | 20 |
| rapidocr | 46 | 13 | 14 |

- The 0 counts these photos with those boxes, not every display: small digits can still read wrong ([above](#how-sevenseg-reads-digits)).
- On the 20 displays `sevenseg` couldn't read, rapidocr read 9 exactly and gave a confident wrong reading on 6.
- On the 53 that `sevenseg` read, rapidocr got 7 wrong, so don't switch a display that already reads.
- rapidocr's wrong readings look like readings: `3 14 g` for 314 on a kitchen scale, `9.86 96 044` for 9.8696044 on a calculator. A `numeric` watch takes the first number, so it would act on 3 or 9.86.
- A rapidocr read takes seconds (above); `sevenseg` takes a few hundredths of a second.

So if Test this region gets only `?` or no digits from `sevenseg` whatever you try, switch the Engine to rapidocr and press Test on several frames, including the display's other states. Keep it only if every one reads right, and leave the watch's `confirm` at 3 or more.

## When the camera or the screen moves

A camera gets bumped, a screen slides on its stand, or the camera's switch to night vision shifts the picture. The box then sits partly off the digits, and the watch reads part of the number or the wrong one. watchglass notices, and says so on the watch's page.

**How.** After a watch's first three clean readings (text with no unsure digit, and for `sevenseg` no `?`; any frame for `pixel_change`), it keeps a small grayscale picture of the area around the box: the bezel, the housing, the labels. The box itself is left out, so digits that change don't count. When that area is lines of text (a console, a log), which scroll, it keeps the whole camera view instead, so the bezel, the wall and anything else that stays put decide.

Every 5 seconds it lines the current frame up with that picture by the edges in it, and works out how far the picture has moved. Because it goes by edges, a change of exposure, white balance or night vision doesn't count either. It also tries small turns, up to about 4 degrees, so a camera that was knocked a little crooked is measured at the box rather than across the whole picture.

**What it says.**

- When four checks in a row (about 20 seconds) agree that the picture moved by at least 4.5 pixels, the Live panel says "The picture around this box moved about 14 px right and 3 px down since 14:02. Readings may be wrong until the box is moved." The watch list marks the watch "camera moved", and the log has a line.
- A camera that shakes on its own has to move by more: about 3 times how far its picture usually jumps from one check to the next, if that is more than 4.5 pixels, and never more than 9. A picture that creeps, or gets nudged a few pixels at a time, is reported once it has gone that far in all.
- While the warning is shown, every check measures the offset again, as the average of all the checks of that move. On a camera that shakes, the number gets closer to the truth over the first minute. A further move updates the offset on the page and in the log, without a new alert. A further creep of a pixel or two shows in the offset over a minute or two.
- When nothing lines up for 5 minutes, and the box hasn't read cleanly in that time, the panel says the picture around the box hasn't been in view since then: the lens is covered, or the camera points somewhere else. Reading cleanly means three clean readings in a row. A frame the gate skips doesn't break the row. A `?` from the seven-segment decoder isn't a clean reading, and nor is a lone digit it makes out in the dark.
- The watch list then marks the watch "not in view", unless it already shows "gate closed" for it. On a gated meter a covered lens closes the gate too, and the list, like Home Assistant's Problem sensor, tells that as one cause.
- When the picture comes back still moved, the move warning comes back with it, and that isn't a new move. A screen that shows something else for a while (a menu, a boot screen) while the box still reads isn't reported.
- When the picture moves back, the warning goes away by itself.

**What to do.** The warning has two buttons:

- **Move the box with it** moves the box by the latest measured amount, and the gate box with it on a gated watch. That can be a pixel or two off the number the page showed, as the check keeps measuring. It saves them to `config.yaml` (comments kept, as every save), restarts the watch and takes a new picture of the area around the box. The watch keeps what it knew: a condition that already fired doesn't fire again just because the box followed the camera. That is unlike changing `region` by hand, which starts the watch fresh ([triggers](#triggers)).

  A move can leave the box a pixel off its old place on the picture. When the box read cleanly before the camera moved and its first readings after the button are all unsure, the Live panel says so. Click the snapshot, nudge the box with the arrow keys (hold Alt for steps of 0.1% of the frame), press **Test this region**, and save once it reads.
- **The new position is fine** keeps the box where it is and takes a new picture from the next frame. Press it once the camera shows what it should: a picture of a covered lens is too plain to go by, and the check then waits 5 minutes before it tries again.

Changing the box or the `source` and saving takes a new picture too.

**The alert.** With `move_alert: true`, a move (or a picture that can't be found) also sends one alert to the watch's `notify` URLs, titled `watchglass: <name> (camera moved)` or `watchglass: <name> (box not in view)`, with the same retries as other alerts. It goes out once per move: not again while the picture stays moved, not again after a restart, and not again when a covered lens is uncovered and the picture is still moved (if it moved further while covered, the offset is updated as for any further move). It is off by default because it is a new kind of message that a watch set up before it didn't ask for.

**What it can't notice.**

- A move smaller than its threshold.
- A move bigger than the margin it keeps around the box (60% of the box's longer side), which reads as "can't find" instead.
- Zoom.
- A box with too little around it to go by. One that fills nearly the whole frame gets a note on its page that it leaves too little of the picture around it. One on a plain wall gets a note that the area around it is too plain right now, or changes too much. The check tries again 5 minutes later, and every 5 minutes after that, so a watch started while the lens was covered or the room was dark learns once there is light. The note stays meanwhile.
- Any move of a watch that never reads cleanly: it never takes the picture at all.
- Surroundings that repeat, or whose only edges run one way (a panel's top and bottom and nothing else). They line up as well a few pixels along as where they are, so a check can't say how far they moved. The page says the picture repeats, and checks like that report no move.
- A covered lens on a text watch whose engine makes out a stray letter or two in the dark (tesseract does). That counts as still reading, so it may never be reported as not in view.

On a screen grab or a KVM, where nothing around the box stays put, set `check_moves: false`. Do the same when a console's or a log's text fills the camera's view. With no bezel or wall in the picture to go by, lines moving up look like the camera moving, and the check says the picture moved by a line or more.

**Restarts.** The picture, and what the check last said, is kept in the history database, one small row per watch. A camera bumped while watchglass was off still shows as moved after the restart, and the same move isn't reported twice.

**Accuracy and cost.**

- On 77 freely licensed photos of real displays, moved by 5, 10 and 20 pixels, the measured offset was within 2 pixels of the true one on 460 of 462, and on 148 of 154 turned by 2 degrees.
- With the clock photo the tests use, on a camera that also shakes by a pixel each way between frames (40 runs each of a 5, 10 and 20 pixel move), the first offset reported (the one the alert gives) was within 1.5 pixels in every run, and in 100 more runs of a 5 pixel move with exposure wobbling a little; the one Move the box with it used a minute later was within 1 pixel, about 0.4 on average.
- In a quicker simulation of the same shake, 11 first reports of 9,000 were 1.5 to 2.3 pixels off.
- Changes of exposure (0.65 to 1.45 times) and white balance gave no shift of more than about a pixel.
- Two replays of the first hour of a 73-minute recording of emulated cameras (12 watches polling every 1 to 2 seconds, with shake, exposure steps, night vision, hands in front, a camera reboot and a restart of watchglass) reported no move and no lost picture. The checks measured in that recording, run through the move rule in every stretch of 150 checks, forwards and backwards (316,272 checks in all), gave no move either.
- A check takes about 5 to 25 milliseconds on a desktop PC (about 8 for a box in a console, where it goes by the whole view); most polls skip it. For those 12 watches it added about 2% of one CPU core, compared with the same build without it on the same frames.
- The picture it keeps takes at most 37 KB per watch. Each check makes 3 to 4 MB of short-lived garbage, so the process's memory sat about 1 MB higher most of the time, with peaks 15 to 30 MB higher before Go's garbage collector caught up.

## History

Every reading goes into a SQLite database (`-db`, default `watchglass.db`), with the number it published on a `numeric` or `value` watch; [history.csv](#readings-out-as-csv) takes them out again. `history_days` sets how long readings are kept: 30 days by default, or `-1` to keep everything. Old readings are pruned at start-up and then once a day. The same file keeps one small row per watch with what its trigger knows ([restarts](#triggers)) and a counter's last value; pruning leaves those alone.

Deleting a watch in the web UI drops its readings and those rows with it (a long history takes some seconds to go). A watch removed or renamed by hand in `config.yaml` keeps its readings until `history_days` prunes them, or until a new watch is created under that name in the web UI, which drops them first.

Another program can read the database while watchglass runs, such as a backup or a database browser. Each write waits up to 3 seconds for it to finish, and the watches write one at a time, so with several watches a poll can run some seconds late while the other program holds on. Don't leave a database browser with a transaction open: a reading that can't be written within its 3 seconds is left out of the history.

For sizing: a reading takes about 85 bytes with its indexes when the watch name and the text read are short (a dozen characters each; longer ones take more), and about 95 on a `numeric` or `value` watch, which also keeps the number, so a watch polling every 2 s writes about 4 MB a day, roughly 120 MB over the default 30 days. That scales with the interval (poll half as often, half the size) and with the number of watches, which matters on an SD card.

## Saving from the web UI keeps your file

**Save** merges the change into `config.yaml` instead of rewriting it. Comments, key order, quoting, anchors, line endings and `- ` placement survive, and a save that changes nothing doesn't touch the file. What the first real change can lose: blank lines may be collapsed, end-of-line comments lose their alignment, a comment at the end of a block may shift its indentation, nested blocks in a 4-space file are re-indented, and a URL inside a flow-style list (`[...]`) comes back quoted. Deleting a watch deletes its own comments; a comment block parked above it moves to the next watch. A file that doesn't parse (a hand edit left half done) is never overwritten: Save reports the error and leaves it alone.

Save also checks what it writes: a notification URL that can't work, a unit Home Assistant won't take, or an engine that isn't installed is refused with the reason, and nothing is written. Hand edits to `config.yaml` take effect when watchglass restarts.

[examples/watchglass.yaml](../examples/watchglass.yaml) is a commented example with an `ocr_match`, a `pixel_change` and a `numeric` watch.
