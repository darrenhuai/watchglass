# A 7 that must not vanish

Crops of a household electricity meter, cut with the box the recipe
docs/recipes/meter-energy-dashboard.md draws ({0.24,0.34,0.49,0.30} on
docs/recipes/samples/meter-logarex.jpg, which is 0.386719,0.138264,0.183594,0.057878
on the full 1280x1244 photo), exactly as a watch cuts it, and saved as PNG
so they read the same. `sevenseg_shortseven_test.go` reads each one whole,
and each must read the number after the last `-` in its file name or hold
a `?`. The box's top edge takes in a sliver of the meter's housing. Where
something else in the row made the plain reading unsure, the decoder also
read the crop with its lighting flattened, the housing strip ran into a
7's top bar there, both were erased as a strip along the edge, and a
shorter number won: 377541 read 37541.

How they were made: each of the photo's own 0 glyphs was turned into the
digit the file name gives, by painting segments out with the LCD's
background and painting the middle bar in with the digits' ink, through a
soft mask; the frame was saved as JPEG quality 92 and cut.

| File | What it shows |
|---|---|
| faint7-377541.png | 377541 with no segment changed further; the painting leaves the first 7's top bar a little faint. |
| halfa-072850.png, halfa-117700.png | The top bar of the first digit that is not a 7 or a 1 faded halfway to the background. |
| halfd-725947.png | The same with the bottom bar. |
| halff-170981.png | The same with the upper left bar, faded 60% of the way. |

Made from [Logarex smart household electricity meter build year 2023](https://commons.wikimedia.org/wiki/File:Logarex_smart_household_electricity_meter_build_year_2023.jpg)
by RobbieIanMorrison, [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/),
via Wikimedia Commons, at 1280 pixels wide. The digits are repainted and
the frames recompressed and cut, so these are changes to the original.
