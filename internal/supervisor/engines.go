package supervisor

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/ocr"
)

// ErrRapidOCRChecking is why a watch that reads with rapidocr isn't
// running while watchglass checks for rapidocr a second time: the check at
// start-up didn't get an answer in time, which says nothing about whether
// it is installed (a busy machine can take that long to load it). main
// starts those watches again when the second check ends (RetryFailed).
var ErrRapidOCRChecking = errors.New("needs the rapidocr engine, which didn't answer in time when watchglass started; watchglass is checking again")

// ErrRapidOCRSlow is why a watch that reads with rapidocr isn't running
// after the second check didn't get an answer either. A restart of
// watchglass checks again.
var ErrRapidOCRSlow = errors.New("needs the rapidocr engine, which didn't answer in time when watchglass started or when it checked again; restart watchglass to check once more")

// SetRapidOCR is what the rapidocr check found: the engine, or nil with
// why it can't be used yet (ErrRapidOCRChecking, ErrRapidOCRSlow). With
// both nil rapidocr is missing, as ocr.ErrNoRapidOCR says. It changes only
// what later starts get; RetryFailed starts the watches that are waiting.
func (s *Supervisor) SetRapidOCR(e ocr.Engine, why error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.engines.RapidOCR = e
	s.rapidWhy = why
	if e != nil {
		s.rapidWhy = nil
	}
}

// engineFor is the engine name reads with, as ocr.Engines.ForWatch, but
// with why rapidocr can't be used yet when it is being checked. Under s.mu.
func (s *Supervisor) engineFor(name string, letters bool) (ocr.Engine, error) {
	e, err := s.engines.ForWatch(name, letters)
	if errors.Is(err, ocr.ErrNoRapidOCR) && s.rapidWhy != nil {
		return nil, s.rapidWhy
	}
	if errors.Is(err, ocr.ErrNoTesseract) {
		return nil, &NoTesseract{Named: name == "tesseract", RapidOCR: s.engines.RapidOCR != nil}
	}
	return e, err
}

// NoTesseract is ocr.ErrNoTesseract (its text, and errors.Is matches it)
// with what the pages need to word it: whether the setting names
// tesseract (engine: tesseract) or leaves it to the trigger type (no
// engine), and whether rapidocr was there to switch to when the start
// failed.
type NoTesseract struct {
	Named    bool
	RapidOCR bool
}

func (e *NoTesseract) Error() string { return ocr.ErrNoTesseract.Error() }
func (e *NoTesseract) Unwrap() error { return ocr.ErrNoTesseract }

// WithoutName is err, a failed Start's, without the "watch "name"" it
// opens with: for a log line that names the watch already.
func WithoutName(name string, err error) string {
	msg := err.Error()
	if rest, ok := strings.CutPrefix(msg, fmt.Sprintf("watch %q", name)); ok {
		return strings.TrimPrefix(strings.TrimPrefix(rest, ":"), " ")
	}
	return msg
}

// RetryFailed starts again each of watches that isn't running because its
// last start failed for cause, and returns how many of them now run.
func (s *Supervisor) RetryFailed(ctx context.Context, watches []config.Watch, cause error) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, w := range watches {
		f, failed := s.failed[w.Name]
		if _, running := s.running[w.Name]; running || !failed || !errors.Is(f.Err, cause) {
			continue
		}
		if err := s.start(ctx, w); err != nil {
			s.noteStart(w.Name, err)
			s.logf("ERROR: watch %q failed to start: %s", w.Name, WithoutName(w.Name, err))
			continue
		}
		n++
	}
	return n
}
