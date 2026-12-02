# Missed points and short readings

Each file is the box a watch read, cut from a frame exactly as a watch cuts
it and saved as PNG so it reads the same. `sevenseg_missed_test.go` reads
each one whole, except the seiko-*-t1 and seiko-21.1-dash files, which
`sevenseg_levels_test.go` reads. They are frames where the decoder used to
give a shortened number, one without its point, or a degree sign read as
part of the digit under it.

| Files | What they show | Made from |
|---|---|---|
| tfa-28-f014.png, tfa-32-f018.png, tfa-32-f069.png | An alarm clock's thermometer, 22.0 with smaller tenths, as a camera's H.264 sub-stream sends it. They read 220, 220 and 22. | The photo behind testdata/photos/clock-tfa-lcd-temp.jpg ([Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Digital_alarm_clock_(TFA_Dostmann).jpg), Morn, [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)) held still as a 640-wide 10 fps stream with sensor noise, encoded with libx264 at crf 28 or 32 with a 1 s GOP; one keyframe each. |
| hand-28-f001.png, hand-32-f001.png | A thermostat's 23.5 with smaller tenths, the same way. They read 23. | [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Person_holds_a_thermostat_showing_room_temperature_in_a_home_setting.jpg), Shixart1985, [CC BY 2.0](https://creativecommons.org/licenses/by/2.0/), encoded as above. |
| odo-28-f005.png, odo-32-f003.png | A car odometer's 105616, its last two digits pale and set apart, the same way. They read 1056. | The photo behind testdata/photos/odo-vw.jpg (Sav127, [CC BY-SA 3.0](https://creativecommons.org/licenses/by-sa/3.0/)), encoded as above. |
| seiko-288-s24bl.png, seiko-288-s26bl.png, seiko-288-s28lz.png, seiko-288-s30lz.png | The Seiko wall clock's thermometer, 28.8 with smaller tenths under a °C sign, shrunk to 24-30% (digits 28-33 px tall) with bilinear or Lanczos resampling and a little noise, and saved as JPEG before the cut. The first three read 288; the last reads 28.8 and must go on doing so. | The photo behind testdata/photos/clock-seiko-wall-temp.jpg (Mk2010, [CC BY-SA 3.0](https://creativecommons.org/licenses/by-sa/3.0/)). |
| seiko-21.0-s33.png, seiko-21.2-s33.png, seiko-21.6-s33.png, seiko-21.8-s33.png, seiko-21.9-s33.png | The same thermometer with its big 8 painted into a 1 with the glass colour, and its tenths painted to 0, 2, 6, 8 and 9 (only lit segments painted out, none painted in), shrunk to 33% with Lanczos and saved at JPEG quality 85. The 1 leans into its own point, and they read 2?. | As above. |
| tfa-s29bx.png, tfa-s31bc.png | The alarm clock's 22.0 with the whole photo shrunk to 29% (box resampling) and 31% (bicubic) and saved as JPEG quality 80 before the cut. The tenths 0 runs into the °C over it. They read 22. | As tfa-28-f014.png. |
| hama-s33bc.png | A thermostat's 22.3 with small tenths, the whole photo shrunk to 33% (bicubic) and saved as JPEG quality 80 before the cut. It read 22. | The photo behind testdata/photos/therm-hama-223.jpg ([Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Hama_TH50.jpg), Morn, [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/)). |
| odo-32-f046.png | The odometer's 105616 as above, with a blurred line of the window's edge under the digits on the box's bottom edge. It read 105.616. | As odo-28-f005.png. |
| seiko-21.2-s22lz.png | The Seiko thermometer painted to 21.2 as below, shrunk to 22% with Lanczos (digits about 25 px tall) and saved as JPEG. It read 212. | As seiko-21.0-s33.png. |
| seiko-21.1-s22bl.png, seiko-21.6-s22bl.png | The Seiko thermometer painted to 21.1 and 21.6 as above, shrunk to 22% with bilinear resampling (digits about 25 px tall) and saved as JPEG. They read 21 and 26. | As seiko-21.0-s33.png. |
| odo-32-f041.png, odo-28-f103.png, odo-28-f110.png | The odometer's 105616 as above: on the first the 16 is paler than the rest by 35 grey levels; on the others the last 6 runs into the window's rim at the box's edge. They read 1056, 105618 and 105618. | As odo-28-f005.png. |
| tfa-28-f062.png, tfa-32-f085.png | The alarm clock's 22.0 as above, its small 0 blurred into the °C over it. They read 22.6 and 22.7. | As tfa-28-f014.png. |
| drawn-9.99-s36.png, drawn-0.5-s36.png, drawn-neg0.5-s36.png, drawn-neg9.9-s28.png | Drawn red LED displays showing 9.99 (upright, digits all one size), 0.5 (its first cell dark), -0.5 and -9.9 (slanted, smaller tenths; the 0.5s blurred a little), shrunk to 36%, or 28% for -9.9 (digits 17-22 px tall), with bilinear resampling and saved as JPEG quality 45. The point runs into the foot of the digit before it. They read 999, 05, -05 and -99. | Drawn for these tests (Pillow); no photo. |
| seiko-20.1-t1.png, seiko-21.1-t1.png, seiko-26.1-t1.png, seiko-25.7-t1.png | The Seiko thermometer painted to 20.1, 21.1, 26.1 and 25.7 at full size (only lit segments painted out), cut with the recipe's box. The °C stands straight over the smaller tenths. They read 20.7, 21.7, 26.7 and 25.1. | As seiko-21.0-s33.png. |
| seiko-21.1-dash-t1.png, seiko-21.1-dash-tight.png, seiko-21.1-dash-pad.png | The thermometer painted to 21.1 as above, with dark dashes left where segments were painted out, cut with three boxes. They read 21.7. | As seiko-21.0-s33.png. |
| obis-004521.8.png, temp-11.0.png | Drawn meter and thermometer displays (Pillow renders with camera noise and JPEG), a point drawn 0.15 of a stroke from the 1 before it. They read 00452? and 1?. | Drawn for these tests; no photo. |

The crops are changes to the originals, and the CC BY-SA ones are shared
under the same licence as their originals.
