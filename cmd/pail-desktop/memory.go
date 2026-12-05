package main

import (
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"time"
)

// Pail leaves the size of its heap to Go's own pacing: GOGC, and GOMEMLIMIT
// when the user sets one. It sets no limit of its own: a fixed small one would
// have the collector run without pause whenever a large listing or the
// buffers of a transfer need more than it, which costs more than the memory
// saved. What it adds are the moments when much of the heap has just become
// garbage that nothing would hand back to the system for minutes: the window
// going to the tray (its renderer, frames and caches), a large listing
// replaced, a large picture taken off the Preview tab. Then the heap is
// collected and its free pages go back to the system at once
// (debug.FreeOSMemory), off the UI thread.
//
// What counts as large follows the heap: drops add up until they reach a
// quarter of what the last collection found live, and at least minDrop. A
// release waits releaseDelay, so that a burst of drops makes one, and those
// that drops ask for are at least releaseGap apart, so that paging through
// folders does not have the collector run each time. Hiding the window does
// not wait for the gap.

const (
	releaseDelay = 2 * time.Second
	releaseGap   = 30 * time.Second
	minDrop      = 64 << 20
)

// memPolicy decides when the heap goes back to the system. Its methods are
// safe from any goroutine, and do nothing on a nil policy (the apps tests
// build bare).
type memPolicy struct {
	mu       sync.Mutex
	pending  int64       // bytes dropped since the last release
	timer    *time.Timer // the release that is due, nil for none
	gen      int         // which timer that is
	due      time.Time   // when it is
	last     time.Time   // when the last release ran
	releases int         // how many ran (tests)

	// The system's, which the tests replace.
	now   func() time.Time
	after func(d time.Duration, fn func()) *time.Timer
	live  func() int64 // the heap the last collection found live
	free  func()
}

func newMemPolicy() *memPolicy {
	return &memPolicy{now: time.Now, after: time.AfterFunc, live: liveHeap, free: debug.FreeOSMemory}
}

// dropped notes that about n bytes the app held are garbage now.
func (m *memPolicy) dropped(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pending += n
	if m.pending < minDrop || m.pending < m.live()/4 {
		return
	}
	wait := max(releaseDelay, m.last.Add(releaseGap).Sub(m.now()))
	m.schedule(wait)
}

// release hands the free heap back soon, whatever was dropped: the window
// went to the tray.
func (m *memPolicy) release() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schedule(releaseDelay)
}

// schedule has a release run after wait, unless one is due sooner.
func (m *memPolicy) schedule(wait time.Duration) {
	due := m.now().Add(wait)
	if m.timer != nil {
		if !due.Before(m.due) {
			return
		}
		m.timer.Stop()
	}
	m.due = due
	m.gen++
	gen := m.gen
	m.timer = m.after(wait, func() { m.run(gen) })
}

// run is the release that timer gen brought about, unless another took its place.
func (m *memPolicy) run(gen int) {
	m.mu.Lock()
	if m.timer == nil || m.gen != gen {
		m.mu.Unlock()
		return
	}
	m.timer, m.pending, m.last = nil, 0, m.now()
	m.releases++
	free := m.free
	m.mu.Unlock()
	free()
}

// liveHeap is the heap the last collection found live, 0 before the first.
func liveHeap() int64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return int64(s[0].Value.Uint64())
}
