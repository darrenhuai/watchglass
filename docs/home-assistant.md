# Home Assistant

watchglass talks to Home Assistant over MQTT, using HA's [MQTT discovery](https://www.home-assistant.io/integrations/mqtt/#mqtt-discovery). Add an `mqtt:` block to `config.yaml` and every watch shows up in HA as a device, with nothing to configure on the HA side. This page was last checked against Home Assistant 2026.11.1 with a Mosquitto broker.

```yaml
mqtt:
  broker: tcp://homeassistant.local:1883
  username: watchglass
  password: <PASSWORD>
```

With the Mosquitto broker add-on, the broker is `tcp://core-mosquitto:1883` from the watchglass add-on, or `tcp://<home-assistant-host>:1883` from anywhere else; create an HA user for watchglass and use its login. Other brokers work too: `tcp://`, `ssl://`, `mqtt://`, `mqtts://` and `ws://` are accepted.

Optional keys: `client_id` (default `watchglass`), `base_topic` (default `watchglass`) and `discovery_prefix` (default `homeassistant`).

Running more than one watchglass on one broker? Give each its own `client_id` and `base_topic`, and give their watches different names:

- Two with the same `client_id` keep knocking each other off the broker.
- Two with the same `base_topic` share one availability topic, so when either stops, HA shows both as unavailable. watchglass logs a warning when it sees another one on its `base_topic`, and leaves that one's devices alone.
- A watch name used on two of them becomes one device in HA, even with separate `base_topic`s, and HA shows the readings of whichever one started last. So do two names that differ only in case, spaces or punctuation, like `House Meter` and `house-meter`. Name watches for where they are, such as `basement-meter` and `garage-meter`.

When two of them share a watch name, each logs a warning and shows it after "Home Assistant: connected" at the top of the page until one of them renames its watch. Deleting or renaming the watch on one of them leaves the device to the other. To spot a shared name, each one reads the other's `<base_topic>/status` and `<base_topic>/.owners/+`. If your broker only lets a watchglass read its own `base_topic` (see below), give it read access to those two topics of the other one as well, or only one of them may warn.

watchglass publishes its discovery configs under `homeassistant/` (your `discovery_prefix`) and reads there too. It reads its own old discovery messages, so it can remove the devices of watches that are gone, and HA's status on `homeassistant/status`, so it knows when HA starts and stops. It keeps a list of its watches on `<base_topic>/.owners/<client_id>`, so another watchglass on the broker never takes them for leftovers.

If your broker limits what each user may do, give the watchglass user read and write access to both `homeassistant/#` and `<base_topic>/#`. Without that read access everything else works, but a device can be left behind in HA after a watch is deleted or renamed. For the shared-name warning above, also give it read access to every other watchglass's `<base_topic>/status` and `<base_topic>/.owners/+`.

Changed `client_id`? The list under the old one stays on the broker. watchglass deletes it on start when it names any of the current watches. If every watch was renamed at the same time, it can't tell, and logs a warning about "another watchglass" on every start: delete the retained message on `<base_topic>/.owners/<old client_id>` yourself, for example with `mosquitto_pub -r -n -t <topic>`.

Changes to the `mqtt:` block take effect after a restart. The broker password is stored in plain text, like every password in `config.yaml`; watchglass writes the file readable only by its owner on Linux and macOS.

## The entities

Each watch becomes a device named `watchglass <watch name>` with these entities:

| Entity | Type | What it shows |
|---|---|---|
| Reading | sensor | The text read, once it has held (below). HA keeps 255 characters, so a longer reading is cut and ends in `…`. |
| Value | sensor | `numeric` and `value` watches only: the number, which HA can graph and keep statistics for. |
| Health | binary sensor (connectivity) | Online while frames are read, offline once the watch counts as down, or while it isn't running (below). Online from the first frame read. |
| Problem | binary sensor (problem) | On while the value can't be trusted: a counter is holding a value back, the gate has been closed for 5 minutes or more, the camera moved or the box is out of view, the reading is stale (`stale_after`, below), or the display reads again after a stale spell but the Value isn't back yet ("reading again after no reading for 15 min"), or the watch isn't running (below). Its `reason` attribute says why in a few words, like "gate closed 15 min" or "held: 4790 kWh is lower than 4815 kWh", and `since` says when it started. The time in a reason counts in steps (each minute up to 5, then 10, 15, 20, 30 and 45 minutes, then hours), so HA's history gets a dozen rows in the first hour, not sixty. Off otherwise, with `since` saying when it went off, or, after watchglass starts, when it first said so. |
| Motion | binary sensor (motion) | On for 30 seconds each time the trigger fires. A `value` watch never fires, so it has none. |
| Snapshot | camera | The cropped region from the last fire, turned upright if the watch uses `rotate`. Empty until the watch first fires. A `value` watch never fires, so it has none. |

HA puts the device name in front, so the Value of a watch called `boiler` is "watchglass boiler Value", with the entity ID `sensor.watchglass_boiler_value`.

watchglass makes each device's ID from the watch name: lower case, with a to z, 0 to 9, `_` and `-` kept, every other run of characters turned into one `-`, and no `-` at either end (a name with none of those characters gets an ID of its own). When two names give the same ID, like `Boiler (main)` and `boiler main`, only the first watch in `config.yaml` is sent, and the other's page says so. If you delete or rename the first one, the second takes over its device in Home Assistant, history and Energy statistics included, so rename the second one.

![A meter watch's device page in Home Assistant while its display is dark: Health connected, Problem on, Reading and Value unavailable, and beside it the Problem sensor's details with the reason no reading for 3 min](img/ha-device.png)

State is published with the retain flag, so it survives an HA restart. watchglass announces its own availability with an MQTT last-will message, so its entities go unavailable if it stops. It only publishes changes.

### When the Value goes unavailable

Every entity is unavailable while watchglass is stopped. The Value and the Reading are also unavailable while their watch is down (Health is off), while it isn't running (below), and while the reading is stale when the watch has `stale_after`. Each has its own availability topic, `<base_topic>/<watch>/available`, besides `<base_topic>/status`, and HA shows it only when both say online. The other entities stay available, so Health and Problem can still say what is wrong.

A watch that isn't running because it couldn't start, at boot or after a Save or Move the box, polls nothing. A watch whose engine isn't installed is one of them. Its page and the watch list say Stopped and why. In HA its Value and Reading are unavailable, Health is off, and Problem is on with "not running: " and the same reason, like "not running: notify line 1 (ntfy://ntfy.sh) can't be used: no topic: add a topic name after the slash, for example ntfy://ntfy.sh/my-topic". That holds through a broker restart and a restart of watchglass, for as long as the start fails. Once it starts, its first poll brings the Value back, and its first frame turns Health on. A watch with `stale_after` waits for a fresh reading, with Problem on as "no reading since it started" until then. A watch that only stops for the moment of a Save that works shows nothing of this in HA.

A display that goes dark keeps its last number in HA unless you say otherwise. A heat pump showing 9 W while it is off is worse than no number, so give such a watch `stale_after`. Once no clean reading has come for that long, the Value shows as unavailable and Problem turns on with "no reading for 15 min". A `?`, a letter on a number, a blank frame, a closed gate and a failed grab all count as no reading. It is checked at each poll.

When the display reads again, the Value comes back once the number in force was read after the dark spell. With `confirm: 3` that takes up to five readings, so HA never shows the old number as current. A counter comes back with the first clean reading, since its last total is still right. A rise of more than `max_rise` while it was dark is published once the readings agree on it, as any rise is ([rise limit](configuration.md#rise-limit)); until then HA shows the total from before the dark spell.

The heat pump's watch:

```yaml
watches:
  - name: heat-pump
    source: http://192.168.1.61/snapshot.jpg
    region: {x: 0.42, y: 0.31, w: 0.2, h: 0.08}
    engine: sevenseg
    unit: W
    device_class: power
    stale_after: 15m   # longer than the panel's normal dark spells
    trigger:
      type: value
```

watchglass keeps the last value all the same: a counter goes on from it, and HA gets it again when the watch comes back. Set `stale_after` longer than the display's longest normal dark spell, on the watch's page under **Polling** or in `config.yaml`.

After watchglass restarts, a watch with `stale_after` leaves HA as it was until it has a value read since the restart, or until it has had no clean reading for `stale_after`. So a display that was dark before the restart isn't shown as fresh in between. After a short stop (a Save, an update, a reboot: up to 15 minutes), that time counts from the last clean reading before the stop, so a display that is still dark stays unavailable and Problem keeps its `since`. After a longer stop it counts from the restart: the time watchglass was off isn't time without a reading.

In the Energy dashboard, a gap counts no energy. While a counter's Value is unavailable, HA adds nothing for those hours; when it comes back, the rise since the last value HA had is added in the hour it comes back.

Delete a watch and its device goes from HA too, unless another watch's name gives the same ID (above). A watch renamed in `config.yaml` is a new device with new entity IDs, so automations that used the old ones need the new ones; the old device goes away when watchglass starts again. If HA is stopped or away from the broker at that moment, the device goes when HA is back, as long as watchglass is still running then.

A device left behind anyway can be deleted from its page in HA. If the broker lost its retained messages while watchglass was stopped (a broker without persistence that restarted), watchglass can't see a device it no longer has a watch for. The device stays in HA, and can go on showing its last value as current, until you delete it there.

### Readings that don't flap

The Reading entity only changes when a reading has held for `confirm` polls in a row. With `confirm: 2` or more, a frame misread through glare never reaches HA. With `confirm: 1` it can, for one poll.

- For a `numeric` or `value` watch, the Value is the middle (median) of the last 2 × `confirm` − 1 numbers read. With `confirm: 2` or more, a digit misread on one frame never reaches the history graph. A digit misread the same way on most frames does, so check the reading with Test this region. With `confirm: 1`, every number read is sent. A value that changes on every poll, like power draw, is still followed, one reading behind.
- On those watches, the Reading is the text that number came from, or what the panel shows instead of a number (`Err`, `OFF`) once that has held. A seven-segment reading with a `?` anywhere in it (a digit the decoder couldn't read, or read too unsurely to tell from another digit) is skipped, so a display at 71.0 read as `??.0` never sends 0.
- For an `ocr_match` or `ocr_changed` watch on `sevenseg`, a `?` reading the watch skips (the pattern doesn't match it) or takes as its last text read partly (`?2.5` after `22.5`) doesn't reach the Reading either; one the pattern catches on purpose (`End` read as `?`) does.
- For `pixel_change`, the Reading is the change percentage. It's sent at once when it crosses the threshold in either direction, and otherwise at most once a minute, so camera noise doesn't make a new state every frame.

### Units and device classes

Give a `numeric` or `value` watch a unit and a device class and HA shows the Value with its unit and, where the class allows, in another unit you pick. HA keeps long-term statistics for every Value, with or without them. The unit and the class are under **Home Assistant** on the watch's page, or in `config.yaml`:

```yaml
watches:
  - name: boiler
    source: http://192.168.1.60/snapshot.jpg
    region: {x: 0.3, y: 0.3, w: 0.3, h: 0.2}
    engine: sevenseg
    unit: "°C"
    device_class: temperature
    trigger:
      type: numeric
      op: lt
      threshold: 40
```

| `device_class` | Units HA accepts |
|---|---|
| `temperature` | °C, °F, K |
| `humidity` | % |
| `pressure` | hPa, kPa, Pa, mPa, bar, cbar, mbar, psi, mmHg, inHg, inH₂O, atm |
| `power` | W, kW, mW, MW, GW, TW |
| `voltage` | V, mV, μV, kV, MV |
| `current` | A, mA, μA |
| `weight` | kg, g, mg, μg, lb, oz, st |
| `duration` | s, min, h, d, ms, μs |
| `energy` | kWh, Wh, MWh, GWh, TWh, mWh, J, kJ, MJ, GJ, cal, kcal, Mcal, Gcal, thm |
| `water` | m³, L, gal, ft³, CCF, MCF |
| `gas` | m³, L, ft³, CCF, MCF |
| `volume` | L, mL, m³, gal, fl. oz., ft³, CCF, MCF |
| `battery` | % |
| `ph` | no unit |

A device class needs one of its units (`ph` takes none). Without a device class, the unit is free text of up to 16 characters (`rpm`, `L`). HA spells micro with the Greek μ; a `µ` typed on a keyboard is changed into it when you save. Both fields are refused on a watch that isn't `numeric` or `value`.

When a watch stops having a number, watchglass sends an empty config for its Value entity at start-up so HA removes it. That's expected in the broker log.

## Meters and the Energy dashboard

The Value's state class tells HA what kind of number it is. Most are `measurement`: a reading at a moment, like a temperature. A counter ([configuration.md](configuration.md#counters)) is `total_increasing`: a running total, which HA turns into a sum per hour and day, and which the Energy dashboard reads. A watch with the `energy`, `water`, `gas` or `volume` device class is always a counter, since HA keeps those only as totals; `counter: true` makes any other value one (with no device class, or `weight` or `duration`). Every other device class stays `measurement`, so a `numeric` watch from before keeps the sensor it had.

To put an electricity meter on the Energy dashboard:

1. Make a `value` watch on the meter's total with `device_class: energy` and `unit: kWh` (the [meter recipe](recipes/meter-energy-dashboard.md) has one).
2. In HA, open the Energy settings (**Settings → Dashboards → Energy**), and under **Electricity grid** press **Add grid connection** and pick the watch's Value, "watchglass <name> Value".
3. HA builds its statistics every 5 minutes; as its own note says, new data can take up to 2 hours to show on the dashboard.

A water meter goes under **Water consumption** with `device_class: water`, and a gas meter under **Gas consumption** with `device_class: gas`.

A counter never sends HA a lower value, and a rise above `max_rise` only after the readings agree on it, so one misread frame can't add a year's energy to the dashboard. A rise far faster than the meter can climb, a second, bigger misread while one is held, and any rise of more than 100 × `max_rise` (500 kWh with `max_rise: 5`) wait until you accept them.

Some misreads can still get through, and sometimes the real meter is held too. That happens after a camera froze and caught up, after watchglass was off for weeks, after a long dark spell or stop while a misread was held, or when one odd frame shows while a real rise is being confirmed. [Rise limit](configuration.md#rise-limit) lists each case with its numbers and what to do.

When the real meter is held, check it and press **Accept** under the held value on the watch's page. The Energy dashboard adds nothing meanwhile, then the whole rise at once. The Problem sensor is on the whole time, so an automation can tell you.

**After replacing a meter**, the new one starts low and the watch holds that back: press **Accept** under the held value on the watch's page. HA then sees the total drop by more than 10%, takes it as a new meter and goes on adding from there; the energy used before stays in the statistics. HA counts the new meter from zero, so whatever it shows when you accept it is added once as used.

**If a wrong high value got through** (a counter without `max_rise`, or a misread close enough to the real value to pass for the meter climbing), every right reading after it is lower, so the watch holds them all back. Accept the right value on the watch's page. Then:

- **If it is less than 10% below the wrong one**, which is the usual case, HA takes the drop as a correction and takes the difference off in the hour you accepted it. The totals come out right, so leave the statistics alone. HA's log may say the sensor's state is not strictly increasing.
- **If it is more than 10% lower** (a misread top digit, say 9815 for 4815), HA takes it as a new meter and counts the accepted value from zero, so the dashboard has both the wrong rise and the whole meter total. Open **Statistics** in HA ([Settings → Tools → Statistics](https://my.home-assistant.io/redirect/developer_statistics/); **Developer tools → Statistics** on Home Assistant 2026.7 and older) and find the watch's Value. Adjust the sum twice: take the wrong rise off at the hour it got through, and the accepted value off at the hour you accepted it.

Give every meter a `max_rise` so this doesn't happen.

## Is it connected?

With an `mqtt:` block, the top of every page says **Home Assistant: connected**, **connecting…**, or **not connected** with the reason: connection refused, wrong username or password, no answer, certificate not trusted and so on. Hover over it for the broker address and the raw error. Connected means watchglass is connected to the broker and HA hasn't said it's offline. When HA stops, it says so over MQTT, and the line reads **not connected: it went offline; the MQTT broker is up** until HA is back. HA doesn't leave that message on the broker, so a watchglass started while HA is down says connected. The log says the same about the broker, at most once a minute:

```text
mqtt: can't connect to tcp://homeassistant.local:1883: connection refused (retrying): …
```

If the broker is down, watchglass keeps watching, retries at least every 15 seconds, and sends everything that changed once it's back. MQTT is never allowed to take the watcher down with it.

## The add-on

The watchglass add-on runs the same image inside Home Assistant (amd64 and aarch64) and opens from the Home Assistant sidebar, behind Home Assistant's own login, with no port open on your network unless you map one. With the Mosquitto broker add-on next to it, the `mqtt:` block above with `tcp://core-mosquitto:1883` and an HA user's login is all it needs.

![The watchglass add-on open from the Home Assistant sidebar, connected to Home Assistant, with four watches: a printer that finished, a scale reading 25.3 kg, an electricity meter counting kWh and a boiler showing fault code E4](img/addon-sidebar.png)

It's experimental. It was checked on Home Assistant 2026.10.0 with Supervisor 2026.09.3 on amd64, in Home Assistant's add-on development container, but not yet on Home Assistant OS or a Raspberry Pi. See [addon/DOCS.md](../addon/DOCS.md) for how to install it, how to reach it directly if you want to, and what to watch out for.

Entity names changed in 0.1.8, from "watchglass printer printer reading" to "watchglass printer Reading". The entity IDs didn't change, so automations keep working.
