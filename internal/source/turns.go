package source

import (
	"context"
	"fmt"
	"image"
	"sync"
)

// cameras is every source under way in this process, polls, page snapshots
// and Tests alike.
var cameras turns

// turns lets one grab at a time ask a camera. Watches with the same
// interval poll at the same moment, and plenty of cameras serve one client
// and refuse or cut off a second. A grab that finds another of the same
// source under way waits for it and takes its picture, or its failure: a
// camera that is off costs its watches one timeout, not one each in turn.
type turns struct {
	mu sync.Mutex
	on map[string]*line // by source, only while a grab is under way
}

// line is one grab that asks the camera and those that wait for it.
type line struct {
	waiting []*waiter
}

type waiter struct {
	forced bool
	turn   chan turn // capacity 1, sent to once
}

// turn is what a waiter is told: here is the answer, or ask yourself.
type turn struct {
	ask bool
	img image.Image
	err error
}

// grab is fetch, or what a fetch for the same key that is under way brings.
// fetch runs in the caller's own goroutine and context, so its deadline and
// a panic are the caller's own, as without turns. name is the source as
// errors show it, for a caller that runs out of time while it waits.
func (t *turns) grab(ctx context.Context, key, name string, fetch func(context.Context) (image.Image, error)) (image.Image, error) {
	t.mu.Lock()
	l, busy := t.on[key]
	if !busy {
		if t.on == nil {
			t.on = map[string]*line{}
		}
		t.on[key] = &line{}
		t.mu.Unlock()
		return t.ask(ctx, key, fetch)
	}
	w := &waiter{forced: isForced(ctx), turn: make(chan turn, 1)}
	l.waiting = append(l.waiting, w)
	t.mu.Unlock()

	select {
	case got := <-w.turn:
		if got.ask {
			return t.ask(ctx, key, fetch)
		}
		return got.img, got.err
	case <-ctx.Done():
		t.leave(key, w)
		return nil, fmt.Errorf("%s: waiting for another grab: %w", name, ctx.Err())
	}
}

// ask runs fetch and hands on what it brought.
func (t *turns) ask(ctx context.Context, key string, fetch func(context.Context) (image.Image, error)) (img image.Image, err error) {
	// Neither a panic nor the end of this caller's own context says
	// anything about the camera, so the others don't take those over.
	good := false
	defer func() { t.next(key, turn{img: img, err: err}, good) }()
	img, err = fetch(ctx)
	good = err == nil || ctx.Err() == nil
	return img, err
}

// next ends a turn. Everyone waiting gets got if it is good; a forced grab
// (Forced) takes a picture but not a failure. The first one left without an
// answer asks the camera next.
func (t *turns) next(key string, got turn, good bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.on[key]
	var left []*waiter
	for _, w := range l.waiting {
		if good && (got.err == nil || !w.forced) {
			w.turn <- got
		} else {
			left = append(left, w)
		}
	}
	if len(left) == 0 {
		delete(t.on, key)
		return
	}
	l.waiting = left[1:]
	left[0].turn <- turn{ask: true}
}

// leave takes w, which waits no longer, out of the line. If its turn to ask
// came at the same moment, that goes to the next one.
func (t *turns) leave(key string, w *waiter) {
	t.mu.Lock()
	if l := t.on[key]; l != nil {
		for i, o := range l.waiting {
			if o == w {
				l.waiting = append(l.waiting[:i:i], l.waiting[i+1:]...)
				t.mu.Unlock()
				return
			}
		}
	}
	t.mu.Unlock()
	if got := <-w.turn; got.ask {
		t.next(key, turn{}, false)
	}
}

// waiting and keys are for the tests.
func (t *turns) waiting(key string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l := t.on[key]; l != nil {
		return len(l.waiting)
	}
	return 0
}

func (t *turns) keys() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.on)
}
