package supervisor

import (
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
)

// StartFailure is why a watch isn't running: its last start failed.
type StartFailure struct {
	Err error
	// Since is when the first of its failed starts in a row was: a Save
	// that doesn't fix it doesn't move it.
	Since time.Time
}

// StartFailure is why the watch's last start failed, or false when it
// didn't: the watch runs, or it was never started.
func (s *Supervisor) StartFailure(name string) (StartFailure, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.failed[name]
	return f, ok
}

// noteStart records how one start went and tells OnStart: f is nil when
// the watch is about to run. Start calls it under s.mu, for a watch that
// starts before its first poll can report anything. Stop says nothing: a
// watch that is only stopped for the moment of a Save isn't news.
func (s *Supervisor) noteStart(name string, err error) {
	if err == nil {
		delete(s.failed, name)
		if s.OnStart != nil {
			s.OnStart(name, nil)
		}
		return
	}
	f, ok := s.failed[name]
	if !ok {
		f.Since = time.Now()
	}
	f.Err = err
	s.failed[name] = f
	if s.OnStart != nil {
		s.OnStart(name, &f)
	}
}

// forgetFailures drops the failures of watches that are no longer in
// watches.
func (s *Supervisor) forgetFailures(watches []config.Watch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	listed := map[string]bool{}
	for _, w := range watches {
		listed[w.Name] = true
	}
	for name := range s.failed {
		if !listed[name] {
			delete(s.failed, name)
		}
	}
}
