package ocr

import (
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestSevenSegReadsTheSameInParallel reads the photos in testdata/photos once
// in turn, and again from 28 goroutines at once, letters off and on. Watches are
// read at the same time and share the decoder's work buffers (workPool), so a
// buffer still in use when another reading takes it would show here as
// another text, and as a race under -race.
func TestSevenSegReadsTheSameInParallel(t *testing.T) {
	type pic struct {
		name string
		img  image.Image
	}
	var pics []pic
	names, err := filepath.Glob("testdata/photos/*.jpg")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		pics = append(pics, pic{filepath.ToSlash(name), img})
	}
	if len(pics) < 20 {
		t.Fatalf("found %d photos in testdata/photos, want 20 or more", len(pics))
	}
	read := func(i int) string {
		text, words, err := NewSevenSeg().WithLetters(i%2 == 1).RecognizeWords(context.Background(), pics[i/2].img)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprint(text, words)
	}
	want := make([]string, 2*len(pics)) // each picture letters off, then on
	for i := range want {
		want[i] = read(i)
	}

	got := make([]string, len(want))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range 28 {
		wg.Go(func() {
			for i := range jobs {
				got[i] = read(i)
			}
		})
	}
	for i := range want {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s, letters %v: read %s beside other readings, %s alone", pics[i/2].name, i%2 == 1, got[i], want[i])
		}
	}
}
