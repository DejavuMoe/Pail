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

	win      winHandle // nil while Pail runs in the tray only
	quitting bool      // a quit started (OnBeforeQuit) and was not canceled
	hiding   bool      // the window closing now goes to the tray
	inTray   bool      // the window was destroyed to the tray
	made     int       // windows made (tests)
}

// open shows the window in front: made again when Pail ran in the tray, or
// restored if it was minimized.
func (w *appWindow) open() {
	if w.win == nil {
		// A release that the trip to the tray set is not due any more.
		w.a.mem.cancel()
		w.inTray = false
		w.made++
		w.win = w.make()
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
// window is destroyed.
func (w *appWindow) closing() { w.hiding = !w.quitting && w.a.closeHides() }

// closed is the window's OnClosed. A window that went to the tray leaves the
// app running, and its memory goes back to the system; any other close stops
// the app's background work, as Pail ends.
func (w *appWindow) closed() {
	w.win = nil
	if !w.hiding {
		w.a.stop()
		return
	}
	w.hiding, w.inTray = false, true
	if w.gone != nil {
		w.gone()
	}
	w.a.mem.release()
}

// allClosed is App.OnWindowAllClosed, which listening to keeps the app
// running once its last window is gone: Pail quits then, as it did without
// the listener, unless that window went to the tray. A quit does not call it.
func (w *appWindow) allClosed() {
	if !w.inTray {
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
