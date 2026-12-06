// Package supervisor owns the lifecycle of watch runner goroutines so the
// web UI can start, stop, and restart watches after config edits.
package supervisor

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"sort"
	"sync"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/drift"
	"github.com/darrenhuai/watchglass/internal/health"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/notify"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

type handle struct {
	cancel context.CancelFunc
	done   chan struct{}
	r      *runner.Runner
}

// sendGrace is how long StopAll waits for alerts that are still being sent.
// A container runtime usually allows 10 s between asking a process to stop
// and killing it.
const sendGrace = 5 * time.Second

type Supervisor struct {
	// NewSource builds a frame source for a watch. An unsupported source
	// scheme is a configuration error that must surface at Start rather
	// than silently failing on the first tick. Tests inject fakes.
	NewSource func(w config.Watch) (source.Source, error)

	// OnEvent, when set, receives every tick's outcome for every watch,
	// with the crop already PNG-encoded. A gated watch's poll whose gate
	// was closed comes as the zero Event with no crop (gate.go).
	// Nil-safe; read at Start time.
	OnEvent func(watch string, ev trigger.Event, png []byte)
	// OnHealth, when set, receives every stream health transition.
	OnHealth func(watch string, hev health.Event)
	// OnReport, when set, receives each watch's Report when it changes
	// (report.go). Read at Start time.
	OnReport func(watch string, rp runner.Report)
	// OnStart, when set, hears how each start of a watch went: failed is
	// nil when the watch is about to run, before any other hook hears of
	// the new run. It is called under the supervisor's lock, so it must
	// not block or call back (startfail.go).
	OnStart func(watch string, failed *StartFailure)
	// Drift holds each watch's position check (internal/drift) for the
	// web UI; nil turns the checks off. Read at Start time.
	Drift *drift.Board

	mu      sync.Mutex
	running map[string]*handle
	failed  map[string]StartFailure // watches whose last start failed
	store   *history.Store
	reg     *state.Registry
	engines ocr.Engines
	// rapidWhy is why rapidocr can't be used yet while it is checked
	// again, or nil (SetRapidOCR).
	rapidWhy error
	logf     func(string, ...any)
	// sendGrace is StopAll's wait for alerts still being sent; tests
	// shorten it.
	sendGrace time.Duration
	// ended holds the runs whose poll loop returned on its own because the
	// parent context ended. main starts every watch under the signal
	// context, which ends before the deferred StopAll runs, so by then
	// every run has removed itself from running; their sender goroutines
	// may still be sending, and StopAll waits for those too. Stop empties
	// the slot before the loop returns, so a stopped run is never kept.
	ended []*handle
}

func New(store *history.Store, reg *state.Registry, engines ocr.Engines, logf func(string, ...any)) *Supervisor {
	return &Supervisor{
		NewSource: source.For,
		Drift:     drift.NewBoard(),
		running:   map[string]*handle{},
		failed:    map[string]StartFailure{},
		store:     store,
		reg:       reg,
		engines:   engines,
		logf:      logf,
		sendGrace: sendGrace,
	}
}

// Start launches one watch's poll loop. It errors if the watch is already
// running or its configuration cannot build a runner; the second is kept
// as the reason it isn't running (StartFailure) and told to OnStart.
func (s *Supervisor) Start(ctx context.Context, w config.Watch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.running[w.Name]; ok {
		return fmt.Errorf("watch %q already running", w.Name)
	}
	err := s.start(ctx, w)
	if err != nil {
		s.noteStart(w.Name, err)
	}
	return err
}

// start is Start for a watch that isn't running, under s.mu.
func (s *Supervisor) start(ctx context.Context, w config.Watch) error {
	// A watch that isn't running has nothing in flight. Stop clears its
	// "sending" mark too; this covers a first Start after a boot or a
	// Start that failed before the watch ever ran.
	s.reg.ClearSending(w.Name)
	// Nor has it crashed on a frame yet (OnCrash below), or polled slowly.
	s.reg.ClearCrash(w.Name)
	s.reg.SetSlow(w.Name, "")
	var notifier notify.Notifier
	if len(w.Notify) > 0 {
		n, err := notify.NewShoutrrr(w.Notify)
		if err != nil {
			return fmt.Errorf("watch %q: notify: %w", w.Name, err)
		}
		notifier = n
	}
	src, err := s.NewSource(w)
	if err != nil {
		return fmt.Errorf("watch %q: source: %w", w.Name, err)
	}
	// pixel_change compares raw pixels and never resolves an engine, so a
	// missing tesseract can't keep it from starting; every other type gets
	// the engine the watch names — tesseract unless it says sevenseg.
	var engine ocr.Engine
	if w.Trigger.Type != "pixel_change" {
		engine, err = s.engineFor(w.Engine, w.Letters)
		if err != nil {
			return fmt.Errorf("watch %q %w", w.Name, err)
		}
	}
	r, err := runner.New(w, src, engine, notifier, s.store, s.logf)
	if err != nil {
		return err
	}
	if err := s.gateEngine(w, r); err != nil {
		return err
	}
	var ds drift.Store
	if s.store != nil {
		ds = s.store
	}
	r.Drift = s.Drift.Tracker(w, ds, s.logf)
	name := w.Name
	// The runner has just restored the watch's saved trigger state, if it
	// still applied (runner.Fingerprint, the history database). The registry
	// is in memory, so after a restart of watchglass it only knows the watch
	// fired because of this.
	if t, ok := r.RestoredFire(); ok {
		s.reg.SeedFired(name, t)
		s.reg.SeedRestored(name, t, r.RestoredSent())
	}
	// Captured under s.mu so a data race with a later field write is the
	// caller's misuse, matching NewSource's semantics.
	onEvent := s.OnEvent
	onHealth := s.OnHealth
	h := &handle{done: make(chan struct{}), r: r}
	r.OnReading = func(ev trigger.Event, crop image.Image, at time.Time) {
		var buf bytes.Buffer
		if err := png.Encode(&buf, crop); err != nil {
			s.logf("watch %s: encode sample: %v", name, err)
			return
		}
		// at is also the TS of this reading's alert (runner.Delivery), which
		// is how the Live panel ties "sent" / "not delivered" to its fire.
		s.reg.Add(name, state.Sample{TS: at, Reading: ev.Reading, Fired: ev.Fired, PNG: buf.Bytes(), Pending: ev.Pending, Need: ev.Need, CooldownEnds: ev.CooldownEnds, Unsure: ev.Unsure, Points: ev.Points})
		// Reuse the same encoding for the hook; buf.Bytes() is read-only from
		// here on, matching the registry's PNG read-only convention.
		if onEvent != nil {
			onEvent(name, ev, buf.Bytes())
		}
	}
	gateClosedHook(name, r, onEvent)
	reportHook(name, r, s.OnReport)
	// Always mirror health transitions into the registry (must_fix 1/4: the
	// web UI derives its running/error/stopped display and the Live panel's
	// staleness badge from this), regardless of whether an onHealth hook is
	// also wired (e.g. the MQTT publisher).
	//
	// A Down verdict left by a previous run of the same-named watch is
	// carried over by seeding the new runner's tracker with it, never reset
	// here: resetting would turn a still-dead camera green for
	// health_after*interval after every Save and move "stale since" forward
	// on each re-detection, and it would heal only this mirror — the MQTT
	// health topic (retained "offline") and the notifier only hear
	// transitions, and a fresh tracker starting healthy never emits one.
	// Seeded, the first poll that produces a reading emits a real "healthy"
	// transition to every consumer at once, and Since only moves on genuine
	// transitions.
	//
	// The registry is in memory, so the first start after watchglass
	// itself restarted has no verdict there; the runner found the one the
	// history database kept (RestoredDown), which is used the same way
	// and copied into the registry, so the page shows the watch down
	// before the camera answers again, and no second "down" alert goes out.
	if h, ok := s.reg.GetHealth(name); ok {
		if h.Down {
			r.SeedDown()
		}
	} else if d, ok := r.RestoredDown(); ok {
		s.reg.SetHealth(name, state.Health{Down: true, Message: d.Message, Since: d.Since})
		// The hook (the MQTT publisher) hears the verdict again: its
		// retained "offline" may not have outlived the restart, and before
		// there was a saved verdict the first failed polls told it anew.
		// It hears it from the runner after health_after failed polls,
		// when it heard it before there was a saved verdict, not here: at
		// boot the publisher learns the watch list on its own goroutine
		// (SyncAsync), and a verdict for a watch it doesn't know yet is
		// dropped. No alert goes out: that is the runner's, on real
		// transitions.
		var reassert func(health.Event)
		if onHealth != nil {
			reassert = func(hev health.Event) { onHealth(name, hev) }
		}
		r.SeedRestoredDown(reassert)
	}
	r.OnHealth = func(hev health.Event) {
		since := hev.At
		if since.IsZero() {
			since = time.Now()
		}
		s.reg.SetHealth(name, state.Health{
			Down:    hev.State == "down",
			Message: hev.Message,
			Since:   since,
		})
		if onHealth != nil {
			onHealth(name, hev)
		}
	}
	// A panic in the poll was contained (runner Contain); the page shows
	// the watch in error, with words for where it crashed, until a poll
	// finishes clean. Since is the runner's: the first crash of the current run.
	r.OnCrash = func(ce *runner.CrashError) {
		s.reg.SetCrash(name, state.Crash{Message: ce.Error(), Since: ce.First})
	}
	r.OnCrashEnd = func() { s.reg.ClearCrash(name) }
	// Polls that take longer than the interval (runner slow.go): the page
	// says so until they fit again.
	r.OnSlow = func(msg string) { s.reg.SetSlow(name, msg) }
	// Delivery reports come from the runner's sender goroutine, which may
	// still be finishing an alert after Stop. Only the watch's current run
	// reports: a straggler from before a Save & restart (possibly about
	// notify URLs the save just replaced) is dropped. The check and the
	// registry write happen under s.mu, the lock Stop takes to remove the
	// run and clear its "sending" mark, so a report can't slip in after
	// that clear and leave the mark behind.
	r.OnDelivery = func(d runner.Delivery) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.running[name] != h {
			return
		}
		if d.Pending {
			s.reg.SetSending(name, d.TS)
			return
		}
		s.reg.SetDelivery(name, state.Delivery{TS: d.TS, Kind: d.Kind, OK: d.OK, Skipped: d.Skipped, Err: d.Err,
			Retrying: d.Retrying, NextTry: d.NextTry, Tries: d.Tries, Dropped: d.Dropped, SentAt: d.SentAt})
	}
	wctx, cancel := context.WithCancel(ctx)
	h.cancel = cancel
	s.running[name] = h
	s.noteStart(name, nil)
	go func() {
		r.Run(wctx)
		// Self-remove so Running() reflects reality even when the parent
		// ctx was cancelled externally (not via Stop). The identity check
		// (cur == h) guards against removing a different watch that was
		// later started under the same name (Stop->Start, or a StopAll
		// map swap followed by a fresh Start).
		s.mu.Lock()
		if cur, ok := s.running[name]; ok && cur == h {
			delete(s.running, name)
			// Its sends may still be going: StopAll drains them.
			s.ended = append(s.ended, h)
		}
		s.mu.Unlock()
		close(h.done)
	}()
	return nil
}

// Stop cancels a watch and blocks until its goroutine exits. Stopping an
// unknown watch is a no-op.
func (s *Supervisor) Stop(name string) {
	s.mu.Lock()
	h, ok := s.running[name]
	if ok {
		delete(s.running, name)
		// The run's in-flight send (if any) can no longer report, so its
		// "sending" mark would otherwise stay until the next successful
		// Start: forever, if that Start fails. Nor will it try again an
		// alert it was still trying, so the page stops saying it will.
		s.reg.ClearSending(name)
		s.reg.EndRetrying(name, runner.DroppedByRestart)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	h.cancel()
	<-h.done
	// Its last poll may have said it was slow on the way out.
	s.reg.SetSlow(name, "")
}

func (s *Supervisor) Restart(ctx context.Context, w config.Watch) error {
	s.Stop(w.Name)
	return s.Start(ctx, w)
}

// ForgetExcept deletes the saved trigger state of every watch that is not
// in watches: one that was deleted, or renamed (a new name is a new watch).
// main calls it at start-up and after every config change the web UI makes,
// so a watch created later under an old name never inherits what its
// namesake knew. It is one small DELETE; without a history store it does
// nothing more than forget why a watch that is gone didn't start.
func (s *Supervisor) ForgetExcept(watches []config.Watch) {
	s.forgetFailures(watches)
	if s.store == nil {
		return
	}
	names := make([]string, len(watches))
	for i, w := range watches {
		names[i] = w.Name
	}
	if _, err := s.store.KeepTriggerState(names); err != nil {
		s.logf("history: dropping trigger state of deleted watches: %v", err)
	}
	if err := s.store.KeepDrift(names); err != nil {
		s.logf("history: dropping the saved position of deleted watches: %v", err)
	}
}

// Running returns the sorted names of currently-running watches.
func (s *Supervisor) Running() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.running))
	for n := range s.running {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// StopAll cancels every watch and waits for all goroutines to exit, and then
// up to sendGrace for alerts that are still being sent: main calls it when
// watchglass is shutting down, and an alert decided just before that would
// otherwise die with the process. (Stop doesn't wait for sends: Save &
// restart watch shouldn't hang on a slow webhook.) An alert that still
// hasn't gone out by then is not marked sent, so the next start reports a
// condition that still holds again. It joins the handles it snapshots
// and the runs that ended on their own before it was called (ended: the
// parent context was the signal context), so a Start that races in during
// shutdown (landing in the fresh map left behind for it) can never make
// StopAll block: StopAll depends solely on its own snapshot.
func (s *Supervisor) StopAll() {
	s.mu.Lock()
	hs := s.running
	s.running = map[string]*handle{}
	for name := range hs {
		s.reg.ClearSending(name)
	}
	all := s.ended
	s.ended = nil
	s.mu.Unlock()
	for _, h := range hs {
		h.cancel()
		all = append(all, h)
	}
	for _, h := range all {
		<-h.done
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.sendGrace)
	defer cancel()
	waiting := 0
	for _, h := range all {
		if !h.r.WaitSent(ctx) {
			waiting++
		}
	}
	switch {
	case waiting == 1:
		s.logf("stopping: a watch was still sending an alert after %v, so it may not have gone out", s.sendGrace)
	case waiting > 1:
		s.logf("stopping: %d watches were still sending alerts after %v, so they may not have gone out", waiting, s.sendGrace)
	}
}
