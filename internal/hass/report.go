package hass

import (
	"encoding/json"
	"time"
)

// Report is what a watch tells Home Assistant besides its reading and
// value. It has runner.Report's fields, in the same order, so main hands
// one over with a plain conversion; see that type for what each means.
type Report struct {
	Down      bool
	Stale     bool
	LastClean time.Time
	Waiting   bool
	Settling  bool
	Problem   bool
	Reason    string
	Since     time.Time
}

// OnReport takes a watch's Report and queues it for Home Assistant: the
// watch's own availability topic (online unless the watch is down, its
// reading is stale, or it is settling after a stale spell), and its
// Problem sensor with the reason and since in its attributes. Like
// OnEvent it only records and queues on the caller's goroutine. The job
// carries this Report, not whatever is newest when it runs: a worker that
// lags behind a slow broker then still applies each poll's Report after
// that poll's reading and value, never a later poll's "online" over an
// older value.
func (p *Publisher) OnReport(watch string, rp Report) {
	p.repMu.Lock()
	p.reports[watch] = rp
	p.repMu.Unlock()
	p.mu.RLock()
	slug, ok := p.slugs[watch]
	p.mu.RUnlock()
	if !ok {
		return // Sync applies it once it knows the watch
	}
	p.enqueue(watch, func() {
		if p.slugs[watch] != slug {
			return
		}
		if !p.isNotRunning(watch) {
			p.applyReport(slug, rp)
		}
	})
}

// lastReport is watch's last Report (OnReport), false before its first.
func (p *Publisher) lastReport(watch string) (Report, bool) {
	p.repMu.Lock()
	defer p.repMu.Unlock()
	rp, ok := p.reports[watch]
	return rp, ok
}

// problemState is the Problem sensor's payload: its state and attributes
// in one retained message on one topic (discovery reads the state with
// value_template and the attributes with json_attributes_template), so
// Home Assistant changes both at once. On two topics it recorded an extra
// row on every change: the new attributes with the old state.
type problemState struct {
	State      string            `json:"state"`
	Attributes map[string]string `json:"attributes"`
}

// applyReport publishes rp on slug's topics. It runs on the worker. While
// rp is Waiting (stale_after is set and the watch hasn't read cleanly
// since it started), the availability and a Problem sensor with nothing
// else to say are left as they are, so a restart doesn't show a dark
// display as fresh for stale_after. While it is Settling the display reads
// again but the value in force is still the one from before the dark
// spell, so the watch stays offline. When it comes back, its last value
// and reading are sent again: by then, the event of the same poll (queued
// first) has set them from fresh readings.
//
// There is one thing Waiting doesn't leave as it is: a Problem that says
// the watch isn't running (notrunning.go). It runs again, so the Problem
// says there is no reading yet instead. It stays on, since the Value stays
// unavailable until there is one.
func (p *Publisher) applyReport(slug string, rp Report) {
	avail := "online"
	switch {
	case rp.Down, rp.Stale, rp.Settling:
		avail = "offline"
	case rp.Waiting:
		avail = ""
	}
	if avail != "" {
		back := avail == "online" && string(p.want[slug]["available"]) == "offline"
		if back {
			for _, key := range []string{"reading", "value"} {
				if v, ok := p.want[slug][key]; ok {
					delete(p.sent[slug], key)
					p.setState(slug, key, v)
				}
			}
		}
		p.setState(slug, "available", []byte(avail))
	}
	if rp.Waiting && !rp.Problem {
		if !p.toldNotRunning(slug) {
			return
		}
		rp.Problem, rp.Reason = true, startedAgain
	}
	ps := problemState{State: "OFF", Attributes: map[string]string{}}
	if rp.Problem {
		ps.State = "ON"
		ps.Attributes["reason"] = rp.Reason
	}
	if !rp.Since.IsZero() {
		ps.Attributes["since"] = rp.Since.Format(time.RFC3339)
	}
	raw, err := json.Marshal(ps)
	if err != nil {
		return
	}
	p.setState(slug, "problem", raw)
}
