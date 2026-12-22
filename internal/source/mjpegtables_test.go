package source

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// segments cuts a JPEG into its segments up to the picture data: the start
// marker, each marker with its content, and last the scan with everything
// after it.
func segments(t *testing.T, frame []byte) [][]byte {
	t.Helper()
	out := [][]byte{frame[:2]}
	for i := 2; i+4 <= len(frame); {
		if frame[i] != 0xFF {
			t.Fatalf("no marker at byte %d", i)
		}
		if frame[i+1] == 0xDA { // SOS: the picture data follows
			return append(out, frame[i:])
		}
		n := 2 + int(frame[i+2])<<8 + int(frame[i+3])
		out = append(out, frame[i:i+n])
		i += n
	}
	t.Fatal("a JPEG without a scan")
	return nil
}

// withoutTables is frame without its Huffman tables (DHT), as webcams that
// film in Motion JPEG send it. tables is what was taken out.
func withoutTables(t *testing.T, frame []byte) (bare, tables []byte) {
	t.Helper()
	for _, s := range segments(t, frame) {
		if s[1] == 0xC4 {
			tables = append(tables, s...)
			continue
		}
		bare = append(bare, s...)
	}
	if len(tables) == 0 {
		t.Fatal("the frame had no Huffman tables to take out")
	}
	return bare, tables
}

func samePicture(t *testing.T, got, want image.Image) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("the picture is %v, want %v", got.Bounds(), want.Bounds())
	}
	b := want.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if got.At(x, y) != want.At(x, y) {
				t.Fatalf("pixel %d,%d is %v, want %v", x, y, got.At(x, y), want.At(x, y))
			}
		}
	}
}

func grayJPEG(t *testing.T) []byte {
	t.Helper()
	m := image.NewGray(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			m.SetGray(x, y, color.Gray{Y: uint8(x*37 ^ y*53)})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Motion JPEG leaves the Huffman tables out, since every frame uses the
// ones in the JPEG standard, and a camera can hand such a frame on as a
// .jpg. It is a frame all the same, with the same picture.
func TestDecodeImageTakesAJPEGWithoutItsTables(t *testing.T) {
	for name, frame := range map[string][]byte{"colour": testJPEG(t), "grey": grayJPEG(t)} {
		want, err := decodeImage(bytes.NewReader(frame))
		if err != nil {
			t.Fatal(err)
		}
		bare, _ := withoutTables(t, frame)
		for edge, b := range map[string][]byte{
			"":                     bare,
			", and no end marker":  bare[:len(bare)-2],
			", after a blank line": append([]byte("\r\n"), bare...),
			", both":               append([]byte("\r\n"), bare[:len(bare)-2]...),
		} {
			t.Run(name+edge, func(t *testing.T) {
				got, err := decodeImage(bytes.NewReader(b))
				if err != nil {
					t.Fatalf("decodeImage: %v", err)
				}
				samePicture(t, got, want)
			})
		}
	}
}

// A frame that brings only some of its tables keeps those, and gets the
// standard ones for the rest.
func TestDecodeImageAddsOnlyTheMissingTables(t *testing.T) {
	// Go writes all four tables in one segment. Split, so one can go.
	frame := testJPEG(t)
	_, tables := withoutTables(t, frame)
	var each [][]byte
	for rest := tables[4:]; len(rest) > 0; {
		n := 17
		for _, c := range rest[1:17] {
			n += int(c)
		}
		each = append(each, append([]byte{0xFF, 0xC4, byte((n + 2) >> 8), byte(n + 2)}, rest[:n]...))
		rest = rest[n:]
	}
	if len(each) != 4 {
		t.Fatalf("%d tables, want 4", len(each))
	}
	want, err := decodeImage(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	for drop := range each {
		var b []byte
		for _, s := range segments(t, frame) {
			if s[1] != 0xC4 {
				b = append(b, s...)
				continue
			}
			for i, one := range each {
				if i != drop {
					b = append(b, one...)
				}
			}
		}
		got, err := decodeImage(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("without table %d: %v", drop, err)
		}
		samePicture(t, got, want)
	}
}

// Cut off in its picture, a frame without tables is refused like any other.
func TestDecodeImageRefusesATablelessJPEGCutOffInThePicture(t *testing.T) {
	frame := testJPEG(t)
	want, err := decodeImage(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	bare, _ := withoutTables(t, frame)
	taken := 0
	for n := 0; n < len(bare); n++ {
		got, err := decodeImage(bytes.NewReader(bare[:n]))
		if err != nil {
			continue
		}
		taken++
		samePicture(t, got, want)
	}
	if taken > 4 {
		t.Errorf("%d cut frames were taken; only one that lost no more than its end marker should be", taken)
	}
}

// The tables put back are the ones Go's encoder uses, which are the
// standard's (ITU-T T.81, K.3).
func TestStandardTablesAreTheStandards(t *testing.T) {
	_, want := withoutTables(t, testJPEG(t))
	if !bytes.Equal(standardTables, want) {
		t.Errorf("standardTables is\n%x\nwant\n%x", standardTables, want)
	}
}
