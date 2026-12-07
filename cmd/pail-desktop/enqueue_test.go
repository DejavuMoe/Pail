package main

import (
	"context"
	"sync"
	"testing"
)

// newQueueApp is an app with only its dispatcher, counting the wake-ups.
func newQueueApp(t *testing.T) (a *app, loud, quiet *int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a = &app{ctx: ctx, stop: cancel}
	loud, quiet = new(int), new(int)
	a.setWake(func() { *loud++ })
	q := func() { *quiet++ }
	a.quietWake.Store(&q)
	return a, loud, quiet
}

// The UI thread posting to itself, more than any fixed queue held, neither
// blocks nor wakes more than once: one wake-up drains it all, in order.
func TestEnqueueNeverBlocksAndCoalescesWakeUps(t *testing.T) {
	t.Parallel()
	a, loud, quiet := newQueueApp(t)
	var got []int
	for i := range 10000 {
		a.enqueue(func() { got = append(got, i) })
	}
	if *loud != 1 || *quiet != 0 {
		t.Fatalf("10000 posts woke loud=%d quiet=%d, want one loud", *loud, *quiet)
	}
	for fns := a.queue.take(); len(fns) > 0; fns = a.queue.take() {
		for _, fn := range fns {
			fn()
		}
	}
	if len(got) != 10000 || got[0] != 0 || got[9999] != 9999 {
		t.Fatalf("drained %d closures out of order", len(got))
	}
	// Drained to empty, the next post wakes again.
	a.enqueue(func() {})
	if *loud != 2 {
		t.Fatalf("a post after the drain woke %d times in all, want 2", *loud)
	}
}

// A quiet post wakes quietly; a loud one behind it still asks for its frame,
// once.
func TestQuietWakeUpTurnsLoudOnce(t *testing.T) {
	t.Parallel()
	a, loud, quiet := newQueueApp(t)
	a.enqueueQuiet(func() {})
	a.enqueueQuiet(func() {})
	a.enqueue(func() {})
	a.enqueue(func() {})
	if *quiet != 1 || *loud != 1 {
		t.Fatalf("wake-ups quiet=%d loud=%d, want 1 and 1", *quiet, *loud)
	}
}

// Without a quiet wake-up (no view mounted) a quiet post wakes loudly.
func TestQuietPostWithoutAViewWakesLoudly(t *testing.T) {
	t.Parallel()
	a, loud, _ := newQueueApp(t)
	a.quietWake.Store(nil)
	a.enqueueQuiet(func() {})
	if *loud != 1 {
		t.Fatalf("loud wake-ups %d, want 1", *loud)
	}
}

// A wake-up the closing window took with it is sent again by the next one
// installed, so work queued meanwhile is not stranded.
func TestNewWakeUpTakesOverWhatTheLastDropped(t *testing.T) {
	t.Parallel()
	a, loud, _ := newQueueApp(t)
	a.enqueue(func() {}) // its wake-up goes nowhere: the window closed
	a.enqueue(func() {})
	if *loud != 1 {
		t.Fatalf("loud wake-ups %d, want 1", *loud)
	}
	tray := 0
	a.setWake(func() { tray++ })
	if tray != 1 {
		t.Fatalf("the tray's wake-up was sent %d times for the waiting work, want 1", tray)
	}
	a.enqueue(func() {})
	if tray != 1 {
		t.Fatalf("a post behind an armed wake-up woke again (%d)", tray)
	}
}

// Work that finishes after the app stopped is dropped, never queued or woken.
func TestEnqueueAfterStopDropsTheResult(t *testing.T) {
	t.Parallel()
	a, loud, _ := newQueueApp(t)
	a.stop()
	a.enqueue(func() {})
	if *loud != 0 || a.queue.len() != 0 {
		t.Fatalf("after stop: woke %d, queued %d", *loud, a.queue.len())
	}
}

// Producers on many goroutines lose nothing.
func TestEnqueueFromManyGoroutines(t *testing.T) {
	t.Parallel()
	a, _, _ := newQueueApp(t)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 500 {
				a.enqueue(func() {})
			}
		})
	}
	wg.Wait()
	if n := a.queue.len(); n != 16*500 {
		t.Fatalf("queued %d, want %d", n, 16*500)
	}
}
