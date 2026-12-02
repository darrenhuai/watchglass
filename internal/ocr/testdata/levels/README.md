# Readings two threshold levels disagree on

Drawn displays, read by `sevenseg_levels_test.go`. Each one is a picture
where one threshold level found a glyph too many (a colon's dots read as a
1, a digit broken into its side bars) and outscored the level that read it
right, or a guard for a reading an earlier fix for that broke. All are
drawn for these tests with seven-segment renderers written for them, some
with hexagonal bars, sub-pixel position, lens blur, sensor noise and JPEG
(the clocks, the 21.4, 21.8, 18.5 and 386), some with whole-pixel bars
(the 857, 874 and 0.711), and saved as PNG so they read the same; no photo
is behind them.

| Files | What they show | Read before the fix |
|---|---|---|
| clock-17.41-24px.png, clock-14.41-28px.png, clock-4.11-25px.png, clock-17.17-25px.png, clock-4.41-29px.png | Upright LED and LCD clocks, 24 to 29 px tall, at times spelled with 1, 4 and 7. | The colon as a 1: 17141, 14141, 4111, 17117, 4141. |
| clock-14.11-38px.png, clock-14.41-43px.png, clock-4.41-44px.png | The same at 38 to 44 px, with square or round colon dots a little over a stroke wide. | 14111, 14141, 4141. |
| one-21.4-60px.png, one-21.8-35px.png | A 1 drawn as two short bars a gap apart, which a loose level reads as a colon. | Right; a colon rule without its checks read 2:4? and 2:8?. |
| tenths-0.711-50px.png | 0.7 with a smaller 11 after it and no point lit, each small 1 two short bars. | Right; a colon rule without the point check read 0.7:1?. |
| pieces-857-24px.png | An 857 at 24 px, upright, its bars a pixel or two thick. | 1111: the tight level read each digit's side bars as 1s. |
| close-18.5-58px.png, close-18.5-34px-lcd.png | 18.5 with its digits a twelfth and an eighth of a digit apart. | Right; a rule for broken digits read 8.5 (the 1 runs into the 8 at a loose level). |
| ghost-874-43px.png | An LCD's 874 with its unlit segments at 28% and a shadow. | Right; a rule for broken digits read 888. |
| slant-386-49px.png | A bold 386 leaning right. | Right; a rule for degree signs read 311 (the tops of the 8 and 6 taken for signs). |
