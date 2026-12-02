package hass

import (
	"encoding/json"
	"strings"
	"time"
)

// A watch whose start failed, at boot or after a Save, polls nothing, so
// nothing else would tell Home Assistant about it: its retained topics
// keep the last value, "available", Health on and Problem off from when
// it ran, and the dead watch looks healthy. Its start failing is told
// instead, as a Report: the Value and the Reading go unavailable, and
// Problem is on with "not running: " and the reason. Health goes off too:
// it is on while frames are read, and none are. The first Report of a
// later run replaces all of it, and its first frame turns Health on.
//
// A watch that is stopped for the moment of a Save that works is never
// told, so nothing flickers.

// notRunning starts the Problem's reason for a watch whose start failed.
// It is also how such a Report, or a retained Problem, is told from any
// other.
const notRunning = "not running: "

// startedAgain is the Problem's reason for a watch that runs again but
// has stale_after and no reading yet (applyReport).
const startedAgain = "no reading since it started"

func (rp Report) notRunning() bool {
	return rp.Problem && strings.HasPrefix(rp.Reason, notRunning)
}

// OnStartFailed tells Home Assistant that watch isn't running since its
// start failed: why is the reason in a few words, with no secret in it.
// It only records it and wakes the worker. There is no job for it: a full
// queue drops jobs, and a watch that isn't running has no later event to
// heal that.
func (p *Publisher) OnStartFailed(watch, why string, since time.Time) {
	p.repMu.Lock()
	p.reports[watch] = Report{Down: true, Problem: true, Reason: notRunning + why, Since: since}
	p.repMu.Unlock()
	p.wakeStart()
}

// OnStarted says watch is about to run. What Home Assistant was told about
// its failed start stays until the new run's first Report.
func (p *Publisher) OnStarted(watch string) {
	p.repMu.Lock()
	defer p.repMu.Unlock()
	if p.reports[watch].notRunning() {
		delete(p.reports, watch)
	}
}

// wakeStart asks the worker for applyStarts; it never blocks.
func (p *Publisher) wakeStart() {
	select {
	case p.startCh <- struct{}{}:
	default:
	}
}

// isNotRunning is whether the last word on watch is that its start
// failed. A job its earlier run queued must not undo what was told since.
func (p *Publisher) isNotRunning(watch string) bool {
	rp, ok := p.lastReport(watch)
	return ok && rp.notRunning()
}

// applyStarts runs on the worker, after each Sync and whenever there may
// be something to do. It publishes every failed start, for the watches
// Sync knows (a watch can fail before it does, and before the broker is
// connected: the next connect sends what is wanted by then). And it tells
// a watch that runs but has nothing to report yet (Report.Waiting) apart
// from the failed start an earlier run of watchglass left on the broker,
// which can arrive after that watch's Report (onRetainedProblem).
func (p *Publisher) applyStarts() {
	for name, slug := range p.slugs {
		rp, ok := p.lastReport(name)
		switch {
		case !ok:
		case rp.notRunning():
			p.applyReport(slug, rp)
			if string(p.want[slug]["health"]) != "offline" {
				p.setState(slug, "health", []byte("offline"))
				p.setHealthOff(slug, true)
			}
		case rp.Waiting && !rp.Problem:
			p.applyReport(slug, rp)
		}
	}
}

// setHealth is the health of a watch that runs.
func (p *Publisher) setHealth(slug, state string) {
	p.setState(slug, "health", []byte(state))
	p.setHealthOff(slug, false)
}

// setHealthOff notes whether slug's health is off only because its watch
// doesn't run. OnEvent then turns it on with the next frame read, as it
// does when the health isn't known yet.
func (p *Publisher) setHealthOff(slug string, off bool) {
	if off == p.healthOff[slug] {
		return
	}
	if off {
		p.healthOff[slug] = true
	} else {
		delete(p.healthOff, slug)
	}
	p.mu.Lock()
	p.healthKnown[slug] = !off
	p.mu.Unlock()
}

// problemFilter is the subscription that shows each watch's retained
// Problem.
func (p *Publisher) problemFilter() string {
	return p.cfg.BaseTopic + "/+/problem"
}

// onRetainedProblem runs on paho's goroutines for each message on
// problemFilter. It only looks for a failed start in the broker's copy,
// which an earlier run of watchglass left there if this one hasn't
// published that watch's Problem yet.
func (p *Publisher) onRetainedProblem(topic string, payload []byte, retained bool) {
	if !retained || !saysNotRunning(payload) {
		return
	}
	slug, ok := strings.CutPrefix(topic, p.cfg.BaseTopic+"/")
	if !ok {
		return
	}
	p.strayMu.Lock()
	p.leftOver[strings.TrimSuffix(slug, "/problem")] = true
	p.strayMu.Unlock()
	p.wakeStart()
}

// saysNotRunning is whether a Problem payload tells of a failed start.
func saysNotRunning(payload []byte) bool {
	var ps problemState
	return json.Unmarshal(payload, &ps) == nil && strings.HasPrefix(ps.Attributes["reason"], notRunning)
}

// toldNotRunning is whether Home Assistant last heard from slug's Problem
// that its watch isn't running, from this run of watchglass or, when this
// one hasn't published it yet, an earlier one.
func (p *Publisher) toldNotRunning(slug string) bool {
	if told, ok := p.want[slug]["problem"]; ok {
		return saysNotRunning(told)
	}
	p.strayMu.Lock()
	defer p.strayMu.Unlock()
	return p.leftOver[slug]
}
