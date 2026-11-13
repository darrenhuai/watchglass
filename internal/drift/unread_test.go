package drift

import (
	"image"
	"testing"
)

// The usual order of events behind "Move the box with it": the box reads
// while the picture is where it was; the camera moves, so the box sits off
// the digits and its readings go bad for the checks it takes to report
// the move and on until the button is pressed; then the box is moved. If
// the moved box still reads badly, the page says so. A box that didn't
// read where it was says nothing: the move isn't why it doesn't read.
func TestMovedBoxUnreadAfterTheMoveBrokeTheReading(t *testing.T) {
	photo := sony(t)
	for _, tc := range []struct {
		name string
		home Read
		want bool
	}{
		{"read where it was", ReadClean, true},
		{"never read", ReadBad, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, b := settled(t, sonyWatch(), nil, func(s int64) image.Image { return camera(view(photo, 0, 0), plain, 3, s) })
			for i := 0; i < 6; i++ {
				f.poll(camera(view(photo, 0, 0), plain, 3, int64(200+i)), tc.home)
			}
			movedFrame := func(s int64) image.Image { return camera(view(photo, 14, -8), plain, 3, s) }
			for i := 0; i < 12 && f.tr.Status().State != Moved; i++ {
				f.poll(movedFrame(int64(300+i)), ReadBad)
			}
			st := f.tr.Status()
			if st.State != Moved {
				t.Fatalf("not reported moved: %+v", st)
			}
			// A few more bad readings before anyone presses the button.
			for i := 0; i < 5; i++ {
				f.poll(movedFrame(int64(400+i)), ReadBad)
			}
			w := sonyWatch()
			w.Region = Shifted(w.Region, st)
			b.BoxMoved(w.Name, w.Region)
			b.Retake(w.Name)
			f.tr = b.Tracker(w, nil, t.Logf)
			for i := 0; i < readRun; i++ {
				f.poll(movedFrame(int64(500+i)), ReadBad)
			}
			if got := b.MovedBoxUnread(w.Name); got != tc.want {
				t.Errorf("MovedBoxUnread = %v, want %v", got, tc.want)
			}
		})
	}
}
