# A point the display doesn't have

Frames of a household electricity meter that shows six digits and no
decimal point. `sevenseg_straypoint_test.go` reads each with two boxes
drawn round the digits, and each must read the number after the last `-`
in its file name or hold a `?`. At one threshold the meter's housing ran
into the digits and that reading fell apart, and a piece of a 5's own
bottom bar, standing alone, was taken for a point: 005103 read 005.103.

How they were made: each of the photo's own 0 glyphs was turned into the
digit the file name gives, by painting segments out with the LCD's
background and painting the middle bar in with the digits' ink, through a
soft mask. The whole 1280x1244 frame was saved as JPEG quality 92, as a
camera sends it, and decoded again with Go's image/jpeg into RGBA, as a
watch's crop does. Only the band from (480,168) to (776,256), round the
digits, is kept here, as PNG so it can't change; the test puts it back at
that place on a blank 1280x1244 frame and crops that with its boxes.

| Files | What they show |
|---|---|
| logarex-004999.png, logarex-005015.png, logarex-005051.png, logarex-005103.png, logarex-005111.png, logarex-005123.png, logarex-005195.png, logarex-005231.png | The meter at the counts where the stray point came in. |

Made from [Logarex smart household electricity meter build year 2023](https://commons.wikimedia.org/wiki/File:Logarex_smart_household_electricity_meter_build_year_2023.jpg)
by RobbieIanMorrison, [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/),
via Wikimedia Commons, at 1280 pixels wide (docs/recipes/samples/meter-logarex.jpg
is cut from the same photo). The digits are repainted and the frames
recompressed and cut, so these are changes to the original.
