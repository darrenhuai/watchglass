# A 7 then a 1

Crops of a household electricity meter that has no decimal point, cut with
the box the recipe docs/recipes/meter-energy-dashboard.md draws
(0.386719,0.138264,0.183594,0.057878 on the full 1280x1244 photo) exactly as
a watch cuts it, and saved as PNG so they read the same.
`sevenseg_seventhenone_test.go` reads each one whole, and each must read
exactly the number after the last `-` in its file name. The meter's
segments stand apart, so a 1 starts under a 7's top bar and the gap after
it and ends level with the 7's foot, and the decoder took a 1 after a 7 for
a smaller tenths digit after a point it had missed: 007100 read 007?100.

How they were made: each of the photo's own 0 glyphs was turned into the
digit the file name gives, by painting segments out with the LCD's
background and painting the middle bar in with the digits' ink, through a
soft mask; the frame was saved as JPEG quality 92 and cut.

| Files | What they show |
|---|---|
| logarex-001710.png, logarex-004711.png | A 7 then a 1 in the last four digits. |
| logarex-007100.png, logarex-017105.png | A 7 then a 1 in the middle. |
| logarex-071003.png | A 7 then a 1 at the start, the 7 read less surely. |

Made from [Logarex smart household electricity meter build year 2023](https://commons.wikimedia.org/wiki/File:Logarex_smart_household_electricity_meter_build_year_2023.jpg)
by RobbieIanMorrison, [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/),
via Wikimedia Commons, at 1280 pixels wide. The digits are repainted and
the frames recompressed and cut, so these are changes to the original.
