package ocr

import (
	"context"
	"fmt"
	"image"
	"os"
	"testing"
)

// The test binary stands in for tesseract: started with WG_OCR_PRINT_OMP
// set, it prints the OMP_THREAD_LIMIT it was given and exits, before the
// test flags are parsed (so tesseract's "stdin stdout --psm 7" don't
// trouble it).
func init() {
	if os.Getenv("WG_OCR_PRINT_OMP") == "1" {
		v, ok := os.LookupEnv("OMP_THREAD_LIMIT")
		fmt.Printf("%q %v", v, ok)
		os.Exit(0)
	}
}

// unsetOMP unsets OMP_THREAD_LIMIT for the test; t.Setenv puts back
// whatever it was afterwards.
func unsetOMP(t *testing.T) {
	t.Setenv("OMP_THREAD_LIMIT", "")
	os.Unsetenv("OMP_THREAD_LIMIT")
}

func ompSeen(t *testing.T, e Engine) string {
	t.Helper()
	got, err := e.Recognize(context.Background(), image.NewGray(image.Rect(0, 0, 4, 4)))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// tesseract runs with OpenMP held to one thread: a busy host otherwise
// pays 4 to 6 times the CPU for every read. A limit the user set is
// theirs and is passed on as it is.
func TestTesseractRunsWithOneOpenMPThread(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WG_OCR_PRINT_OMP", "1")
	unsetOMP(t)
	if got := ompSeen(t, NewTesseract(bin)); got != `"1" true` {
		t.Errorf("tesseract saw OMP_THREAD_LIMIT %s, want \"1\"", got)
	}
	t.Setenv("OMP_THREAD_LIMIT", "4")
	if got := ompSeen(t, NewTesseract(bin)); got != `"4" true` {
		t.Errorf("with the user's OMP_THREAD_LIMIT=4, tesseract saw %s", got)
	}
}

// rapidocr's run is left as it was: no OMP_THREAD_LIMIT of watchglass's.
func TestRapidOCRRunKeepsTheEnvironment(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WG_OCR_PRINT_OMP", "1")
	unsetOMP(t)
	out, err := execRun(context.Background(), bin, nil, "x")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != `"" false` {
		t.Errorf("execRun passed OMP_THREAD_LIMIT %s", got)
	}
}
