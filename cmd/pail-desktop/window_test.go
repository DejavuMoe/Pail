package main

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
	if len(*made) != 2 || a.windowHidden() || w.phase != winOpen {
		t.Fatalf("reopened: %d windows made, hidden %v", len(*made), a.windowHidden())
	}
	win := (*made)[1]
	win.minimized = true
	w.open()
	if len(*made) != 2 || win.res != 1 || win.shows != 1 || win.focuses != 1 {
		t.Fatalf("opening the open window: %d made, %+v", len(*made), *win)
	}

	// A quit closes it for real, tray or not.
	w.beforeQuit()
	w.closing()
	w.closed()
	a.quitEnded() // OnQuit, past the point where a quit can be vetoed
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
	a.quitEnded()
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

// Closing a window to the tray destroys the view tree and runs its cleanups,
// and reopening mounts a fresh view tree on the same app. The second mount
// must update uiCtx, flush queued toasts, avoid leaked watches from the first
// mount (no duplicate settings writes or locale bumps), stay reactivity-clean,
// and switch locales cleanly.
func TestViewRemountsCleanlyOnSameApp(t *testing.T) {
	ui.TakeTurn(t)
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)

	a := newApp(env.Svc, options{theme: "light", width: testW, height: testH, demo: true, still: true})
	t.Cleanup(a.close)
	t.Cleanup(func() { testLocale.Store("en") })
	a.localAWS = nil

	// First mount.
	mounted1 := ui.NewSignal(true)
	tt1 := ui.NewTester(func() { ui.Show(mounted1, a.view) }, testW, testH)
	h1 := &harness{t: t, a: a, env: env, tt: tt1}
	h1.settle()
	a.openBucket("acme-assets")
	h1.settle()

	ctx1 := a.uiCtx
	if ctx1 == nil || a.uiCtxAtomic.Load() != ctx1 {
		t.Fatalf("first mount uiCtx=%v atomic=%v", ctx1, a.uiCtxAtomic.Load())
	}
	a.toast("first mount toast")
	h1.turn()
	if !tt1.HasText("first mount toast") {
		t.Fatalf("first mount toast missing; texts=%q", tt1.Texts())
	}
	h1.checkReactivity()

	// Unmount first view (simulating window destruction to tray).
	mounted1.Set(false)
	tt1.Frame()
	if a.uiCtx != nil || a.uiCtxAtomic.Load() != nil {
		t.Fatalf("unmounted uiCtx=%v atomic=%v, want nil", a.uiCtx, a.uiCtxAtomic.Load())
	}

	// Queue a toast while unmounted (no tray notifier attached).
	a.toast("queued between mounts")
	if len(a.toasts) != 1 {
		t.Fatalf("queued toasts = %d, want 1", len(a.toasts))
	}

	// Second mount on the same app.
	mounted2 := ui.NewSignal(true)
	tt2 := ui.NewTester(func() { ui.Show(mounted2, a.view) }, testW, testH)
	h2 := &harness{t: t, a: a, env: env, tt: tt2}
	h2.settle()

	ctx2 := a.uiCtx
	if ctx2 == nil || ctx2 == ctx1 || a.uiCtxAtomic.Load() != ctx2 {
		t.Fatalf("second mount uiCtx=%v (first=%v) atomic=%v", ctx2, ctx1, a.uiCtxAtomic.Load())
	}
	if len(a.toasts) != 0 || !tt2.HasText("queued between mounts") {
		t.Fatalf("queued toast did not flush on second mount: pending=%d texts=%q", len(a.toasts), tt2.Texts())
	}
	a.toast("second mount toast")
	h2.turn()
	if !tt2.HasText("second mount toast") {
		t.Fatalf("second mount toast missing; texts=%q", tt2.Texts())
	}

	// Changing tableLayoutSig on the second mount must trigger exactly one
	// settings write (no leaked WatchFunc from the first mount).
	a.settingsMu.Lock()
	a.tableLayoutSig.Set(ui.TableLayout{
		Order:  []string{"name", "size"},
		Widths: map[string]float32{"name": 320},
	})
	tt2.Frame()
	if got := a.busyOps.Load(); got != 1 {
		a.settingsMu.Unlock()
		t.Fatalf("tableColumns write count = %d, want 1 (leaked watch from first mount?)", got)
	}
	a.settingsMu.Unlock()
	h2.settle()
	if w := a.svc.Settings().TableColumns.Widths["name"]; w != 320 {
		t.Fatalf("saved table column width = %v, want 320", w)
	}

	// Locale switch on the second mount remounts cleanly and renders Chinese text.
	// A Tester's language is the process's until the next Tester, so a parallel
	// test without one would read Chinese: put English back.
	testLocale.Store("zh-Hans")
	tt2.SetLocale("zh-Hans")
	t.Cleanup(func() { tt2.SetLocale("en") })
	h2.settle()
	if a.uiCtx == nil || a.uiCtxAtomic.Load() != a.uiCtx {
		t.Fatalf("after SetLocale uiCtx=%v atomic=%v", a.uiCtx, a.uiCtxAtomic.Load())
	}
	if !tt2.HasText("上传") || tt2.HasText("Upload") {
		t.Fatalf("Chinese text missing after SetLocale on second mount; texts=%q", tt2.Texts())
	}
	a.toast("after locale remount")
	h2.turn()
	if !tt2.HasText("after locale remount") {
		t.Fatalf("toast after locale remount missing; texts=%q", tt2.Texts())
	}
	// Verify locale remount did not leak the previous tableLayoutSig watch.
	a.settingsMu.Lock()
	a.tableLayoutSig.Set(ui.TableLayout{
		Order:  []string{"name", "size"},
		Widths: map[string]float32{"name": 340},
	})
	tt2.Frame()
	if got := a.busyOps.Load(); got != 1 {
		a.settingsMu.Unlock()
		t.Fatalf("tableColumns write count after locale remount = %d, want 1", got)
	}
	a.settingsMu.Unlock()
	h2.settle()
	if w := a.svc.Settings().TableColumns.Widths["name"]; w != 340 {
		t.Fatalf("saved table column width after locale remount = %v, want 340", w)
	}

	h2.checkReactivity()

	// Clean teardown of second mount.
	mounted2.Set(false)
	tt2.Frame()
	if a.uiCtx != nil || a.uiCtxAtomic.Load() != nil {
		t.Fatalf("after second unmount uiCtx=%v atomic=%v, want nil", a.uiCtx, a.uiCtxAtomic.Load())
	}
}

// Opening the window from the tray before its release ran cancels that
// release: what it would hand back is in use again. A quit stops every later one.
func TestReopenCancelsTheTrayReleaseAndQuitStopsThem(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	m, ft, freed, _ := testPolicy(0)
	a.mem = m
	w, _, _, _ := windowFor(h)
	w.open()
	w.closing()
	w.closed() // to the tray: a release is due
	if len(ft.calls) != 1 {
		t.Fatalf("going to the tray set %d releases, want 1", len(ft.calls))
	}
	w.open() // back before it ran
	ft.calls[0].fn()
	if *freed != 0 {
		t.Fatal("a release ran after the window came back")
	}
	a.mem.stop()
	a.mem.release()
	a.mem.dropped(1 << 40)
	if len(ft.calls) != 1 {
		t.Fatalf("a stopped policy set %d more releases", len(ft.calls)-1)
	}
}

// windowSM is an appWindow over a bare app, for the transitions of its phase.
func windowSM(t *testing.T, tray bool) (w *appWindow, quits, gone *int) {
	t.Helper()
	a := bareApp()
	a.ctx, a.stop = context.WithCancel(context.Background())
	t.Cleanup(a.stop)
	a.tray.on = tray
	a.mem, _, _, _ = testPolicy(0)
	quits, gone = new(int), new(int)
	w = &appWindow{a: a, quit: func() { *quits++ }}
	w.make = func() winHandle { return &fakeWin{shown: true} }
	w.gone = func() { *gone++ }
	return w, quits, gone
}

// Every hook of the window and of the app moves the window's phase, and no
// sequence of them leaves a state the old flags allowed and nothing meant: a
// tray close overtaken by a quit, a tray that is also quitting, or a tray
// close left armed by a canceled quit.
func TestWindowPhaseTransitions(t *testing.T) {
	t.Parallel()
	type want struct {
		phase   winPhase
		window  bool // a window exists
		stopped bool // the app's background work was stopped
		quits   int  // App.Quit calls from allClosed
		gone    int  // trips to the tray
	}
	cases := []struct {
		name  string
		tray  bool
		steps []string
		want  want
	}{
		{"start", true, nil, want{phase: winClosed}},
		{"open", true, []string{"open"}, want{phase: winOpen, window: true}},
		{"open twice makes one window", true, []string{"open", "open"}, want{phase: winOpen, window: true}},
		{"close to the tray", true, []string{"open", "closing", "closed", "allClosed"}, want{phase: winInTray, gone: 1}},
		{"tray then reopen", true, []string{"open", "closing", "closed", "allClosed", "open"}, want{phase: winOpen, window: true, gone: 1}},
		{"close without the tray quits", false, []string{"open", "closing", "closed", "allClosed", "quitEnded"}, want{phase: winClosed, stopped: true, quits: 1}},
		{"OnClosed without OnClose ends Pail", true, []string{"open", "closed", "allClosed", "quitEnded"}, want{phase: winClosed, stopped: true, quits: 1}},
		{"quit closes for real", true, []string{"open", "beforeQuit", "closing", "closed", "quitEnded"}, want{phase: winQuitting, stopped: true}},
		{"quit overtakes a tray close", true, []string{"open", "closing", "beforeQuit", "closing", "closed", "quitEnded"}, want{phase: winQuitting, stopped: true}},
		{"quit overtakes a tray close without a second OnClose", true, []string{"open", "closing", "beforeQuit", "closed", "quitEnded"}, want{phase: winQuitting, stopped: true}},
		{"quit canceled before the windows close", true, []string{"open", "beforeQuit", "quitCanceled"}, want{phase: winOpen, window: true}},
		{"quit canceled after it closed the window keeps Pail alive", true, []string{"open", "beforeQuit", "closing", "closed", "quitCanceled"}, want{phase: winClosed}},
		{"quit canceled during a tray close: it lands in the tray", true, []string{"open", "closing", "beforeQuit", "quitCanceled", "closed"}, want{phase: winInTray, gone: 1}},
		{"quit from the tray, canceled", true, []string{"open", "closing", "closed", "beforeQuit", "quitCanceled"}, want{phase: winInTray, gone: 1}},
		{"quit from the tray", true, []string{"open", "closing", "closed", "beforeQuit"}, want{phase: winQuitting, gone: 1}},
		{"a second OnBeforeQuit keeps the first resume", true, []string{"open", "closing", "closed", "beforeQuit", "beforeQuit", "quitCanceled"}, want{phase: winInTray, gone: 1}},
		{"reopened during a quit, canceled", true, []string{"open", "closing", "closed", "beforeQuit", "open", "quitCanceled"}, want{phase: winOpen, window: true, gone: 1}},
		{"a cancel without a quit does nothing", true, []string{"open", "quitCanceled"}, want{phase: winOpen, window: true}},
		{"a prevented close decides again", true, []string{"open", "closing", "notray", "closing", "closed", "allClosed", "quitEnded"}, want{phase: winClosed, stopped: true, quits: 1}},
		{"a prevented close then the tray", false, []string{"open", "closing", "tray", "closing", "closed", "allClosed"}, want{phase: winInTray, gone: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, quits, gone := windowSM(t, c.tray)
			for _, step := range c.steps {
				switch step {
				case "open":
					w.open()
				case "closing":
					w.closing()
				case "closed":
					w.closed()
				case "allClosed":
					w.allClosed()
				case "beforeQuit":
					w.beforeQuit()
				case "quitEnded":
					w.a.quitEnded()
				case "quitCanceled":
					w.quitCanceled()
				case "tray":
					w.a.tray.on = true
				case "notray":
					w.a.tray.on = false
				default:
					t.Fatalf("unknown step %q", step)
				}
				// The phase and the handle agree after every hook.
				switch w.phase {
				case winOpen, winHiding:
					if w.win == nil {
						t.Fatalf("after %s: phase %d without a window", step, w.phase)
					}
				case winClosed, winInTray:
					if w.win != nil {
						t.Fatalf("after %s: phase %d with a window", step, w.phase)
					}
				}
				if w.phase == winQuitting && w.resume == winQuitting {
					t.Fatalf("after %s: a quit resumes to quitting", step)
				}
			}
			got := want{phase: w.phase, window: w.win != nil, stopped: w.a.ctx.Err() != nil, quits: *quits, gone: *gone}
			if got != c.want {
				t.Fatalf("%v: got %+v, want %+v", c.steps, got, c.want)
			}
		})
	}
}

// A quit can be vetoed (OnWillQuit) after it closed the window. Closing the
// window must not end the app's context or its dispatcher, or the window made
// again would be dead: background completions would be dropped.
func TestQuitCanceledAfterTheWindowClosedLeavesALiveApp(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	a.tray.on = false
	m, _, _, _ := testPolicy(0)
	a.mem = m
	w, made, _, _ := windowFor(h)
	w.open()
	w.beforeQuit()
	w.closing()
	w.closed() // the quit closed the window for real
	w.quitCanceled()
	if a.ctx.Err() != nil || w.phase != winClosed || w.win != nil {
		t.Fatalf("after the cancel: ctx %v, phase %d, window %v", a.ctx.Err(), w.phase, w.win)
	}
	w.open()
	if len(*made) != 2 || w.phase != winOpen {
		t.Fatalf("reopened: %d windows made, phase %d", len(*made), w.phase)
	}
	applied := false
	a.post(func() { applied = true })
	h.turn()
	if !applied {
		t.Fatal("a background completion was dropped after the quit was canceled")
	}
	// The quit that goes through ends it for good.
	a.quitEnded()
	late := false
	a.post(func() { late = true })
	h.turn()
	if late || a.ctx.Err() == nil {
		t.Fatalf("after OnQuit: late completion ran %v, ctx %v", late, a.ctx.Err())
	}
}
