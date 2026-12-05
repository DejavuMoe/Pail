package main

import (
	"testing"
	"time"
)

// fakeWin is a window of the system for appWindow.
type fakeWin struct {
	shown, minimized    bool
	shows, focuses, res int
}

func (f *fakeWin) IsMinimized() bool { return f.minimized }
func (f *fakeWin) Restore()          { f.minimized = false; f.res++ }
func (f *fakeWin) Show()             { f.shown = true; f.shows++ }
func (f *fakeWin) Focus()            { f.focuses++ }
func (f *fakeWin) IsVisible() bool   { return f.shown }

// fakeTimers stands in for time.AfterFunc: the calls wait until the test runs them.
type fakeTimers struct{ calls []timerCall }

type timerCall struct {
	d  time.Duration
	fn func()
}

func (ft *fakeTimers) after(d time.Duration, fn func()) *time.Timer {
	ft.calls = append(ft.calls, timerCall{d, fn})
	t := time.NewTimer(time.Hour)
	return t
}

// testPolicy is a memPolicy with a fake clock, timers and heap.
func testPolicy(live int64) (*memPolicy, *fakeTimers, *int, *time.Time) {
	ft := &fakeTimers{}
	freed := 0
	now := time.Unix(1_000_000, 0)
	m := &memPolicy{now: func() time.Time { return now }, after: ft.after, live: func() int64 { return live }, free: func() { freed++ }}
	return m, ft, &freed, &now
}

// windowFor is an appWindow over h's app whose windows are fakes.
func windowFor(h *harness) (w *appWindow, made *[]*fakeWin, quits, gone *int) {
	made, quits, gone = new([]*fakeWin), new(int), new(int)
	w = &appWindow{a: h.a, quit: func() { *quits++ }, redraw: func() {}}
	w.make = func() winHandle {
		f := &fakeWin{shown: true} // shows once its first frame is drawn
		*made = append(*made, f)
		return f
	}
	w.gone = func() { *gone++ }
	h.a.tray.visible = w.visible
	return w, made, quits, gone
}

// Closing the window with the tray icon destroys it, and Pail keeps running:
// its background work goes on, its memory goes back to the system, and what
// it would have toasted is a notification. Opening Pail makes the window
// again; a quit then closes it for real.
func TestClosingToTheTrayDestroysTheWindowAndKeepsPail(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	m, ft, freed, _ := testPolicy(0)
	a.mem = m
	var notes []string
	a.tray.notify = func(msg string) { notes = append(notes, msg) }
	w, made, quits, gone := windowFor(h)
	w.open()
	if len(*made) != 1 || a.windowHidden() {
		t.Fatalf("start: %d windows made, hidden %v", len(*made), a.windowHidden())
	}
	if !a.closeHides() {
		t.Fatal("closing hides to the tray by default")
	}

	// The window closes (mygo: OnClose, then OnClosed and, the last one gone,
	// OnWindowAllClosed).
	w.closing()
	w.closed()
	w.allClosed()
	if a.ctx.Err() != nil || *quits != 0 {
		t.Fatalf("going to the tray stopped Pail: ctx %v, %d quits", a.ctx.Err(), *quits)
	}
	if *gone != 1 || !a.windowHidden() || w.win != nil {
		t.Fatalf("in the tray: rewired %d times, hidden %v", *gone, a.windowHidden())
	}
	if len(ft.calls) != 1 || ft.calls[0].d != releaseDelay {
		t.Fatalf("no release of the window's memory was set: %+v", ft.calls)
	}
	ft.calls[0].fn()
	if *freed != 1 {
		t.Fatalf("the memory went back %d times", *freed)
	}
	a.toast("Upload finished")
	if len(notes) != 1 || len(a.toasts) != 0 {
		t.Fatalf("a toast in the tray: notifications %v, toasts %d", notes, len(a.toasts))
	}

	// Opening Pail makes a new window, and opening it again shows that one.
	w.open()
	if len(*made) != 2 || a.windowHidden() || w.inTray {
		t.Fatalf("reopened: %d windows made, hidden %v", len(*made), a.windowHidden())
	}
	win := (*made)[1]
	win.minimized = true
	w.open()
	if len(*made) != 2 || win.res != 1 || win.shows != 1 || win.focuses != 1 {
		t.Fatalf("opening the open window: %d made, %+v", len(*made), *win)
	}

	// A quit closes it for real, tray or not.
	w.quitting = true
	w.closing()
	w.closed()
	if a.ctx.Err() == nil || *gone != 1 {
		t.Fatalf("a quit left Pail running: ctx %v, rewired %d", a.ctx.Err(), *gone)
	}
}

// Without the tray icon (or idle, with Quit when idle) closing the window
// quits, as without the listener that keeps the app running.
func TestClosingWithoutTheTrayQuits(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	a.tray.on = false
	m, ft, _, _ := testPolicy(0)
	a.mem = m
	w, _, quits, gone := windowFor(h)
	w.open()
	w.closing()
	w.closed()
	w.allClosed()
	if a.ctx.Err() == nil || *quits != 1 || *gone != 0 || len(ft.calls) != 0 {
		t.Fatalf("closing without the tray: ctx %v, %d quits, rewired %d, timers %d", a.ctx.Err(), *quits, *gone, len(ft.calls))
	}
}

// The heap goes back to the system when what was dropped is large for it, once
// for a burst, and not more often than releaseGap; the window going to the
// tray does not wait for the gap.
func TestMemoryIsReleasedAfterLargeDrops(t *testing.T) {
	t.Parallel()
	var none *memPolicy
	none.dropped(1 << 40) // the apps tests build bare have none
	none.release()

	m, ft, freed, now := testPolicy(1 << 30) // 1 GiB live: a drop is large from 256 MiB
	m.dropped(100 << 20)
	if len(ft.calls) != 0 {
		t.Fatal("100 MiB of a 1 GiB heap brought a release about")
	}
	m.dropped(200 << 20)
	if len(ft.calls) != 1 || ft.calls[0].d != releaseDelay {
		t.Fatalf("300 MiB dropped: %+v", ft.calls)
	}
	m.dropped(300 << 20) // the same burst: the release set takes it
	if len(ft.calls) != 1 {
		t.Fatalf("a burst set %d releases", len(ft.calls))
	}
	ft.calls[0].fn()
	if *freed != 1 || m.pending != 0 {
		t.Fatalf("released %d times, %d bytes pending", *freed, m.pending)
	}

	// A large drop right after waits for the gap.
	*now = now.Add(time.Second)
	m.dropped(512 << 20)
	if len(ft.calls) != 2 || ft.calls[1].d != releaseGap-time.Second {
		t.Fatalf("a drop within the gap: %+v", ft.calls[1:])
	}
	// The tray does not: its release comes sooner and takes the drop's place.
	m.release()
	if len(ft.calls) != 3 || ft.calls[2].d != releaseDelay {
		t.Fatalf("the tray's release: %+v", ft.calls[2:])
	}
	ft.calls[1].fn() // the timer replaced does nothing
	if *freed != 1 {
		t.Fatal("a replaced release ran")
	}
	ft.calls[2].fn()
	if *freed != 2 || m.releases != 2 {
		t.Fatalf("released %d times", *freed)
	}

	// A small heap still waits for minDrop.
	small, ft2, _, _ := testPolicy(8 << 20)
	small.dropped(minDrop - 1)
	if len(ft2.calls) != 0 {
		t.Fatal("a drop under minDrop brought a release about")
	}
	small.dropped(1)
	if len(ft2.calls) != 1 {
		t.Fatal("minDrop dropped brought no release about")
	}
}
