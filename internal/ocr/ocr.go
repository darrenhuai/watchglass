// Package ocr defines the text-recognition interface and the default
// Tesseract implementation. Tesseract runs as a SUBPROCESS, never linked:
// this keeps CGO_ENABLED=0 and keeps the MIT license tree clean.
package ocr

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Engine turns an image into text.
type Engine interface {
	Recognize(ctx context.Context, img image.Image) (string, error)
}

type runFunc func(ctx context.Context, bin string, stdin []byte, args ...string) ([]byte, error)

type Tesseract struct {
	Bin string
	PSM int // page segmentation mode; 7 = single text line
	run runFunc
}

// NewTesseract reads with the tesseract binary at bin (FindTesseract), or
// the one on PATH when bin is "".
func NewTesseract(bin string) *Tesseract {
	if bin == "" {
		bin = "tesseract"
	}
	return &Tesseract{Bin: bin, PSM: 7, run: tesseractRun}
}

// tesseractRun runs tesseract the way execRun runs any program, with
// OpenMP held to one thread unless the user set OMP_THREAD_LIMIT. A
// tesseract built with OpenMP (Debian's, so the container image's and
// Raspberry Pi OS's) otherwise starts a thread per core for every small
// crop, and on a busy host those threads spin waiting for each other:
// one read measured 4 to 6 times the CPU, with the same text. rapidocr
// keeps execRun as it is.
func tesseractRun(ctx context.Context, bin string, stdin []byte, args ...string) ([]byte, error) {
	return execRunEnv(ctx, tesseractEnv(), bin, stdin, args...)
}

// tesseractEnv is the environment tesseract runs with: this process's,
// plus OMP_THREAD_LIMIT=1 when it isn't set. nil (this process's as it
// is) when the user set it.
func tesseractEnv() []string {
	if os.Getenv("OMP_THREAD_LIMIT") != "" {
		return nil
	}
	return append(os.Environ(), "OMP_THREAD_LIMIT=1")
}

func (t *Tesseract) Recognize(ctx context.Context, img image.Image) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", fmt.Errorf("encode: %w", err)
	}
	out, err := t.run(ctx, t.Bin, buf.Bytes(), "stdin", "stdout", "--psm", strconv.Itoa(t.PSM))
	if err != nil {
		return "", fmt.Errorf("tesseract: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func execRun(ctx context.Context, bin string, stdin []byte, args ...string) ([]byte, error) {
	return execRunEnv(ctx, nil, bin, stdin, args...)
}

// waitDelay is how long execRunEnv waits for the output pipe to close
// after the program ends or its context does.
const waitDelay = 2 * time.Second

// execRunEnv is execRun with the environment env (nil: this process's).
func execRunEnv(ctx context.Context, env []string, bin string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	// On Windows, a console of its own, so closing watchglass's window
	// doesn't kill a read in flight (console_windows.go).
	ownConsole(cmd)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(stdin)
	// The context kills only the program itself. A launcher that runs
	// Python as a child of its own (py.exe, a shell script without exec)
	// leaves that child holding the output pipe, and Output would wait for
	// it for as long as it runs: a stuck rapidocr check would hold up
	// start-up for good. WaitDelay stops waiting for the pipe 2 s after the
	// program ends or the context does.
	cmd.WaitDelay = waitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if _, ok := err.(*exec.ExitError); ok && stderr.Len() > 0 {
			return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
	}
	return out, err
}

// Word is one recognized token with tesseract's 0-100 confidence.
type Word struct {
	Text string
	Conf float64
}

// DetailedEngine is an Engine that can also report per-word confidences.
// The web UI's "test this region" uses it when available.
type DetailedEngine interface {
	Engine
	RecognizeWords(ctx context.Context, img image.Image) (string, []Word, error)
}

// RecognizeWords runs tesseract in TSV mode and returns the joined text plus
// per-word confidences.
func (t *Tesseract) RecognizeWords(ctx context.Context, img image.Image) (string, []Word, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", nil, fmt.Errorf("encode: %w", err)
	}
	out, err := t.run(ctx, t.Bin, buf.Bytes(), "stdin", "stdout", "--psm", strconv.Itoa(t.PSM), "tsv")
	if err != nil {
		return "", nil, fmt.Errorf("tesseract: %w", err)
	}
	words := parseTSV(string(out))
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, w.Text)
	}
	return strings.Join(parts, " "), words, nil
}

// parseTSV extracts level-5 (word) rows from tesseract's TSV output.
func parseTSV(s string) []Word {
	var words []Word
	for i, line := range strings.Split(s, "\n") {
		if i == 0 {
			continue // header
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 12 || cols[0] != "5" {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		conf, err := strconv.ParseFloat(cols[10], 64)
		if err != nil {
			continue
		}
		words = append(words, Word{Text: text, Conf: conf})
	}
	return words
}
