package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

// Two lifetimes of background work. What the app owns (transfers and their
// follow-ups, saves and other writes, the listing, the vault's look at its
// lock, the update check) runs through bg and post: it outlives the window,
// which may go to the tray, and its answer is applied by the dispatcher with
// or without one. What a mounted view owns (a read whose answer only that view
// shows: an inspector tab, a section of bucket settings, a tool's table) runs
// through viewAsync: MyGo's ui.NewAsync, canceled as its key changes and as the
// view goes, the window to the tray included.
//
// Both are counted in busyOps from the UI thread, before any goroutine starts,
// until their answer has been applied on the UI thread, so that the tests'
// settle waits for exactly the work in flight. bg retires its count after
// apply. A viewAsync has one fetch alive at a time (a new key or a refresh
// cancels the last, whose answer MyGo drops), so the answer that lands retires
// every count it holds, from a watch that runs once MyGo applied it; the counts
// it holds as its view goes are retired then.

// answer is one answer of a viewAsync: the value or the error of a fetch, and
// which landing it is. Errors travel in the answer rather than failing the
// Async, so that every answer lands and the view says what went wrong in its
// own words. The value is held as an any: every viewAsync shares one
// ui.NewAsync[any, answer], instead of a ui.Async and the reactive machinery
// under it for each kind of key and value (some 20 KB of program each), and
// viewRead hands it back typed.
type answer struct {
	val any
	err error
	n   uint64
}

// landings numbers the answers of all viewAsyncs: each differs from the last.
var landings atomic.Uint64

// viewRead is a read a mounted view owns (viewAsync), whose answers are Ts.
type viewRead[T any] struct {
	x     *ui.Async[answer]
	again func()
}

// value returns the last answer, tracked: a binding, memo or effect reading it
// waits (ui.Loading) until the first lands, and runs again as one lands.
func (r viewRead[T]) value() (T, error) {
	l := r.x.Get()
	v, _ := l.val.(T)
	return v, l.err
}

// refresh fetches the read's key again (ui.Refresh), counted until the answer
// lands. Handlers and watches only, once the read has its first key.
func (r viewRead[T]) refresh() { r.again() }

// viewAsync is ui.NewAsync for a read a mounted view owns, with a deadline:
// fetch gets a context that ends limit after it starts, as the key changes,
// or as the view goes. source runs tracked on the UI thread and returns the
// key (==); fetch runs on a goroutine of its own with only the key and what
// it captured that does not change, and a panic in it is its error. Call it
// where ui.NewAsync may be called: in a view, a Show branch, a For row or a
// Dynamic.
func viewAsync[K comparable, T any](a *app, limit time.Duration, source func() K, fetch func(ctx context.Context, key K) (T, error)) viewRead[T] {
	x, again := a.viewAsyncAny(limit, func() any { return source() }, func(ctx context.Context, k any) (any, error) {
		return fetch(ctx, k.(K))
	})
	return viewRead[T]{x: x, again: again}
}

// viewAsyncAny is viewAsync with its key and value as anys: a key compares
// (==) as the K it holds does.
func (a *app) viewAsyncAny(limit time.Duration, source func() any, fetch func(ctx context.Context, key any) (any, error)) (*ui.Async[answer], func()) {
	var (
		started bool
		last    any
		held    int32 // fetches counted and not yet landed (UI thread)
	)
	hold := func() {
		held++
		a.busyOps.Add(1)
	}
	release := func() {
		a.busyOps.Add(-held)
		held = 0
	}
	ui.OnCleanup(release)
	key := func() any {
		k := source()
		if !started || k != last {
			// ui.NewAsync starts a fetch exactly when the key changes (==).
			started, last = true, k
			hold()
		}
		return k
	}
	x := ui.NewAsync(key, func(ctx context.Context, k any) (out answer, _ error) {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				out.err = fmt.Errorf("%v", p)
			}
			out.n = landings.Add(1)
		}()
		out.val, out.err = fetch(ctx, k)
		return out, nil
	})
	// Runs on the UI thread after MyGo applied an answer, never before the
	// first: what was in flight has landed or was dropped for it.
	ui.Watch(func() uint64 { return x.Get().n }, func(uint64, uint64) { release() })
	return x, func() {
		hold()
		ui.Refresh(x)
	}
}

// loadPhase is where the read of a view's tab stands: on its way (or nothing
// asked yet), read, or failed. One value, so a tab is never both read and
// failed.
type loadPhase uint8

const (
	loadPending loadPhase = iota
	loadReady
	loadFailed
)

// readEpoch numbers the reads a view starts, as the vault numbers its own
// (vaultUI.readGen, fence). A viewAsync lands only its newest fetch, so the
// answer that lands is the read numbered readGen. fence is the newest read
// that a save overtook: it may have been answered before the save was made,
// so its answer is dropped and the view reads again.
type readEpoch struct{ readGen, fence int }

// start numbers a read the view starts: its first, for a new key, or again.
func (e *readEpoch) start() { e.readGen++ }

// saved fences the reads started so far: a save landed after they began.
func (e *readEpoch) saved() { e.fence = e.readGen }

// stale reports whether the answer landing now (the newest read's) began
// before a save that landed since.
func (e *readEpoch) stale() bool { return e.readGen <= e.fence }
