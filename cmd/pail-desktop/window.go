package main

import "github.com/egoist/mygo"

// The main window's life. It is made at start and shows once its first frame
// is drawn. With the tray icon, closing it does not hide it: it is destroyed,
// and with it what only a window holds — its renderer, the textures and
// threads of the GPU, the frames and caches of its view — while Pail runs on
// in the tray and its transfers finish. Everything the view shows lives in
// app, so the window made again when Pail is opened from the tray, the Dock,
// a second launch or a link shows the same state, where it was (mainWindowKey).
// A quit (the tray's Quit Pail, the app's Quit, ⌘Q, logging out) closes it for
// real, and so does closing it without the tray.

// winHandle is what appWindow asks of the system's window: a *mygo.Window, a
// fake in the tests.
type winHandle interface {
	IsMinimized() bool
	Restore()
	Show()
	Focus()
	IsVisible() bool
}

// winPhase is where the main window's life stands. Each hook of the window
// and of the app moves it (appWindow's methods); the window handle itself is
// in win, there while a window exists.
type winPhase uint8

const (
	// winClosed: no window, and none went to the tray. Before the first
	// window is made, and after a close that ends Pail.
	winClosed winPhase = iota
	// winOpen: a window exists. A close now (OnClose without the tray, or
	// OnClosed without an OnClose) ends Pail.
	winOpen
	// winHiding: OnClose sent the window to the tray; its OnClosed is due.
	winHiding
	// winInTray: the window was destroyed to the tray, and Pail runs on.
	winInTray
	// winQuitting: a quit started (OnBeforeQuit) and was not canceled.
	// It wins over the tray: a window closed now ends Pail.
	winQuitting
)

// appWindow runs the main window's life (main.go fills in its functions; the
// tests give fakes). It runs on the main thread only.
type appWindow struct {
	a *app
	// make makes a window and wires it: its OnClose calls closing, its
	// OnClosed closed. It shows itself once its first frame is drawn.
	make func() winHandle
	// gone rewires what the window did once it is destroyed and Pail runs
	// in the tray (main.go: the drain without a window); may be nil.
	gone func()
	// quit ends the app (App.Quit), redraw asks the window for a frame.
	quit   func()
	redraw func()

	win   winHandle // nil while there is no window
	phase winPhase
	// resume is the phase a canceled quit goes back to: the one the quit
	// started from, kept up to date as the window is made or closed during
	// it. Read only while phase is winQuitting.
	resume winPhase
	made   int // windows made (tests)
}

// set moves to p, or, during a quit, to where its cancel goes back to.
func (w *appWindow) set(p winPhase) {
	if w.phase == winQuitting {
		w.resume = p
		return
	}
	w.phase = p
}

// open shows the window in front: made again when Pail ran in the tray, or
// restored if it was minimized.
func (w *appWindow) open() {
	if w.win == nil {
		// A release that the trip to the tray set is not due any more.
		w.a.mem.cancel()
		w.made++
		w.win = w.make()
		w.set(winOpen)
		return
	}
	if w.win.IsMinimized() {
		w.win.Restore()
	}
	w.win.Show()
	w.win.Focus()
	if w.redraw != nil {
		w.redraw()
	}
}

// visible reports whether the window shows: it does not while Pail runs in
// the tray only (trayUI.visible).
func (w *appWindow) visible() bool { return w.win != nil && w.win.IsVisible() }

// closing is the window's OnClose: closing it goes to the tray when the icon
// shows and keeps Pail (closeHides), unless Pail is quitting. Either way the
// window is destroyed. It decides again at every OnClose: one whose close
// was kept from happening leaves nothing behind.
func (w *appWindow) closing() {
	if w.phase == winQuitting || w.win == nil {
		return
	}
	if w.a.closeHides() {
		w.phase = winHiding
	} else {
		w.phase = winOpen
	}
}

// closed is the window's OnClosed. A window that went to the tray leaves the
// app running, and its memory goes back to the system. Any other close leaves
// the app's context and dispatcher alone: a quit may still be vetoed after the
// windows are closed (OnWillQuit), and the window opened again from the tray
// needs both. Background work stops at OnQuit (app.quitEnded), the point of no
// return.
func (w *appWindow) closed() {
	w.win = nil
	if w.phase != winHiding {
		w.set(winClosed)
		return
	}
	w.phase = winInTray
	if w.gone != nil {
		w.gone()
	}
	w.a.mem.release()
}

// beforeQuit is App.OnBeforeQuit: a quit started.
func (w *appWindow) beforeQuit() {
	if w.phase == winQuitting {
		return
	}
	// A tray close under way is overtaken by the quit; should the quit be
	// canceled before its OnClosed, the window goes to the tray after all.
	w.phase, w.resume = winQuitting, w.phase
}

// quitCanceled is App.OnQuitCanceled: Pail goes on where the quit found it,
// or as the quit left it (a window it closed stays closed).
func (w *appWindow) quitCanceled() {
	if w.phase == winQuitting {
		w.phase = w.resume
	}
}

// allClosed is App.OnWindowAllClosed, which listening to keeps the app
// running once its last window is gone: Pail quits then, as it did without
// the listener, unless that window went to the tray. A quit does not call it.
func (w *appWindow) allClosed() {
	if w.phase != winInTray {
		w.quit()
	}
}

// mainWindowKey is the main window's WindowOptions.StateKey: the window made
// again after the tray comes back at the place, size and state the closed
// one had (sessionWindowStates).
const mainWindowKey = "main"

// sessionWindowStates is the store of the windows' states
// (App.SetWindowStateStore) for the time Pail runs: mygo keeps the states it
// captures, and this store loads and saves none. A launch starts at --size,
// as before.
type sessionWindowStates struct{}

func (sessionWindowStates) LoadWindowStates() (map[string]mygo.WindowState, error) {
	return nil, nil
}

func (sessionWindowStates) SaveWindowStates(map[string]mygo.WindowState) error { return nil }
