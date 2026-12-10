package supervisor

import "github.com/darrenhuai/watchglass/internal/runner"

// reportHook passes the runner's Report (runner/report.go) to onReport
// with the watch's name: the Home Assistant publisher turns it into the
// Value's availability and the Problem sensor.
func reportHook(name string, r *runner.Runner, onReport func(string, runner.Report)) {
	if onReport == nil {
		return
	}
	r.OnReport = func(rp runner.Report) { onReport(name, rp) }
}

// Report is the running watch's last Report, or false when it isn't
// running or hasn't polled yet.
func (s *Supervisor) Report(name string) (runner.Report, bool) {
	s.mu.Lock()
	h, ok := s.running[name]
	s.mu.Unlock()
	if !ok {
		return runner.Report{}, false
	}
	return h.r.LastReport()
}
