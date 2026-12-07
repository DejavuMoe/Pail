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

// landed is one answer of a viewAsync: the value or the error of a fetch, and
// which landing it is. Errors travel in the answer rather than failing the
// Async, so that every answer lands and the view says what went wrong in its
// own words.
type landed[T any] struct {
	val T
	err error
	n   uint64
}

// landings numbers the answers of all viewAsyncs: each differs from the last.
var landings atomic.Uint64

// viewRead is a read a mounted view owns (viewAsync).
type viewRead[T any] struct {
	x     *ui.Async[landed[T]]
	again func()
}

// value returns the last answer, tracked: a binding, memo or effect reading it
// waits (ui.Loading) until the first lands, and runs again as one lands.
func (r viewRead[T]) value() (T, error) {
	l := r.x.Get()
	return l.val, l.err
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
	var (
		started bool
		last    K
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
	key := func() K {
		k := source()
		if !started || k != last {
			// ui.NewAsync starts a fetch exactly when the key changes (==).
			started, last = true, k
			hold()
		}
		return k
	}
	x := ui.NewAsync(key, func(ctx context.Context, k K) (out landed[T], _ error) {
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
	return viewRead[T]{x: x, again: func() {
		hold()
		ui.Refresh(x)
	}}
}
