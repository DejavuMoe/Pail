package main

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

// The app's dispatcher. Background work hands its results to the UI thread
// through post (enqueue): the closures wait in uiQueue, an unbounded FIFO, and
// one wake-up at a time is on its way to drain them. Queueing never blocks, so
// the UI thread can post to itself (a retry after an unlock, a setup link) and
// the service's event callbacks never wait on the UI thread, with or without a
// window. A wake-up that a window took with it as it closed is made again when
// the next wake-up is installed (rearm).

// uiQueue is the closures waiting for the UI thread. Safe from any goroutine.
type uiQueue struct {
	mu  sync.Mutex
	fns []func()
	// armed: a wake-up is on its way and will drain everything queued until
	// it finds the queue empty; loud: that wake-up asks for a frame.
	armed, loud bool
	closed      bool
}

// push queues fn and reports which wake-up the caller must send: none (one
// that drains fn is on its way already), a quiet one, or a loud one.
func (q *uiQueue) push(fn func(), loud bool) (wake, wakeLoud bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	q.fns = append(q.fns, fn)
	switch {
	case !q.armed:
		q.armed, q.loud = true, loud
		return true, loud
	case loud && !q.loud:
		// A quiet wake-up drains it, but only a loud one asks for the frame.
		q.loud = true
		return true, true
	}
	return false, false
}

// take returns everything queued, in order. On an empty queue it disarms: the
// next push sends a wake-up again.
func (q *uiQueue) take() []func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	fns := q.fns
	q.fns = nil
	if len(fns) == 0 {
		q.armed, q.loud = false, false
	}
	return fns
}

// pop takes the oldest closure alone (tests choose the order of completions).
func (q *uiQueue) pop() (func(), bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.fns) == 0 {
		return nil, false
	}
	fn := q.fns[0]
	q.fns[0] = nil
	q.fns = q.fns[1:]
	if len(q.fns) == 0 {
		q.fns = nil
	}
	return fn, true
}

// len is how many closures wait.
func (q *uiQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.fns)
}

// rearm forgets the wake-up on its way, which the window that was to run it
// may have dropped as it closed, and reports whether closures wait for a new one.
func (q *uiQueue) rearm() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.armed, q.loud = len(q.fns) > 0, len(q.fns) > 0
	return q.armed
}

// close drops what waits and refuses what comes: nothing drains the queue
// once the app has stopped.
func (q *uiQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed, q.fns = true, nil
}

// enqueue is safe from any goroutine and never blocks: it queues fn for the UI
// thread and wakes the window (or, in the tray, the main thread) to drain it.
// Once the app is stopped the result is dropped.
func (a *app) enqueue(fn func()) { a.dispatch(fn, true) }

// enqueueQuiet is enqueue for work whose result nothing on screen shows: it
// still runs on the UI thread, in the same turn as everything else queued, but
// asks for no frame when the window has a quiet wake-up.
func (a *app) enqueueQuiet(fn func()) { a.dispatch(fn, false) }

func (a *app) dispatch(fn func(), loud bool) {
	if a.ctx.Err() != nil {
		return
	}
	wake, wakeLoud := a.queue.push(fn, loud)
	if !wake {
		return
	}
	if !wakeLoud {
		if w := a.quietWake.Load(); w != nil {
			(*w)()
			return
		}
	}
	if w := a.wake.Load(); w != nil {
		(*w)()
	}
}

// setWake installs the wake-up of the window there is now (nil: none yet) and
// sends it at once when work waits whose wake-up went with the last window.
func (a *app) setWake(wake func()) {
	if wake == nil {
		a.wake.Store(nil)
		return
	}
	a.wake.Store(&wake)
	if a.queue.rearm() {
		wake()
	}
}

// batched runs fn with its reactive writes batched: what they woke runs once,
// as fn returns. Window turns (Window.Update, Context.Post) batch already; the
// drain in the tray, without a window, runs through here. Store.Update is
// MyGo's public way into the graph's batch.
func (a *app) batched(fn func()) {
	a.turnBatch.Update(func(*struct{}) { fn() })
}

// newTurnBatch is the store whose Update batches a windowless turn.
func newTurnBatch() *ui.Store[struct{}] { return ui.NewStore(struct{}{}) }
