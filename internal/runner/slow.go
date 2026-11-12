package runner

import (
	"fmt"
	"strconv"
	"time"
)

// slowRun is how many polls in a row must take longer than the watch's
// interval before the runner says its polls are slow, and how many in a
// row must fit in it before it takes that back. One slow poll is a busy
// moment; five in a row is a machine (a Raspberry Pi, a box with many
// watches) that can't read the camera as often as the interval asks.
const slowRun = 5

// slowPolls tracks how long the watch's polls take against its interval.
// Only polls that read count: a failed grab can wait out a camera's whole
// timeout, and the watch going down already says so.
type slowPolls struct {
	// took is the current run of polls longer than the interval, and once
	// they have raised the warning the latest slowRun of them, which its
	// figure is the mean of. fit is the current run of polls that weren't.
	took []time.Duration
	fit  int
	// msg is the warning in force, "" when there is none.
	msg string
}

// notePoll records how long a poll that read took (d). changed is set
// when the warning's words change: msg is a new warning, the warning in
// force with a new figure, or "" when polls fit the interval again.
func (s *slowPolls) notePoll(d, interval time.Duration) (msg string, changed bool) {
	if d <= interval {
		s.fit++
		if s.msg == "" {
			s.took = s.took[:0]
			return "", false
		}
		if s.fit >= slowRun {
			s.msg, s.took = "", s.took[:0]
			return "", true
		}
		// The warning stands: its figure keeps the latest slow polls.
		return "", false
	}
	s.fit = 0
	s.took = append(s.took, d)
	if len(s.took) > slowRun {
		s.took = append(s.took[:0], s.took[len(s.took)-slowRun:]...)
	}
	if len(s.took) < slowRun && s.msg == "" {
		return "", false
	}
	var sum time.Duration
	for _, t := range s.took {
		sum += t
	}
	m := fmt.Sprintf("polls take %s, longer than the %s interval; readings are later than the interval says",
		tenthsUp(sum/time.Duration(len(s.took))), seconds(interval))
	if m == s.msg {
		return "", false
	}
	s.msg = m
	return m, true
}

// tenthsUp words a poll time in seconds rounded up to a tenth: "3.4 s",
// "12 s". Rounding up keeps a poll just over the interval from reading as
// equal to it ("1.1 s" for 1.04 s at a 1 s interval, not "1.0 s").
func tenthsUp(d time.Duration) string {
	const tenth = 100 * time.Millisecond
	t := int64((d + tenth - 1) / tenth)
	if t%10 == 0 {
		return fmt.Sprintf("%d s", t/10)
	}
	return fmt.Sprintf("%d.%d s", t/10, t%10)
}

// seconds words d in seconds: "2 s", "0.5 s", "1.25 s".
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + " s"
}

// notePollTime takes one Tick's duration into the slow-poll check, logs
// the warning coming or going and tells OnSlow of every change. A poll
// that failed doesn't count either way.
func (r *Runner) notePollTime(d time.Duration, err error) {
	if err != nil {
		return
	}
	was := r.slow.msg != ""
	msg, changed := r.slow.notePoll(d, r.baseIvl)
	if !changed {
		return
	}
	// The log gets one line when the warning comes and one when it goes;
	// a new figure in between goes to the page only.
	switch {
	case msg == "":
		r.logf("watch %s: polls fit the %s interval again", r.watch.Name, seconds(r.baseIvl))
	case !was:
		r.logf("watch %s: %s", r.watch.Name, msg)
	}
	if r.OnSlow != nil {
		r.OnSlow(msg)
	}
}
