package main

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// Drag selection in the object table (拖动选择). The checkbox cells and the
// blank space below the rows take primary pointer presses via OnPointer: from
// there a drag selects, and a press that does not move is a click. Presses on
// the name and data cells go to the table's rows, where DragRows moves rows
// into a folder (MyGo's built-in DragSelect cannot coexist with DragRows).
//
// Rows are tableRowH high and follow one another without gaps, so a height
// in the window is a row position (rowPos): an index and the fraction of that
// row above it. A drag keeps where it began as a row position, so that it
// stays with its row as the list scrolls.

const (
	dragSlop       = 4                // mygo's dragStart: a press that moves less is a click
	autoScrollEdge = 32               // how near the list's top or bottom a drag scrolls it
	scrollbarSlot  = 16               // the right edge of the table, where its scroll bar is
	tableBodyTop   = tableHeaderH + 1 // below the header and its divider, table-local
)

// dragSel is a press the object table took for marquee or checkbox drag selection.
type dragSel struct {
	on, moved    bool
	check        bool   // pressed in the check box column: the drag adds and draws nothing
	key          string // the row whose box was pressed; "" in blank space
	add          bool   // the drag keeps what was chosen before it
	mods         ui.Modifiers
	x0, y0       float32  // the press, table-local
	x, y         float32  // the pointer, table-local
	from         float64  // the press as a row position
	fromGen      uint64   // a.rowsGen when the press started; a listing change cancels the drag
	base         []string // what was chosen before the press, filtered rows too
	scrollAt     time.Time
	cancelScroll func()
	syncBounds   func()
	// skipClick is the box whose OnClick the release of its press already
	// handled: MyGo clicks a box as the primary button is let go over it,
	// right after the release, and only then. It is armed only for that
	// release, never by a cancel; the click, any other box's click, the
	// next press and a cancel disarm it, so it cannot stay armed and eat a
	// later click (Space, assistive technology).
	skipClick string
}

// bodyTop returns the vertical offset of the scrollable rows area inside the
// table, falling back to tableBodyTop before the table is laid out.
func (a *app) bodyTop() float32 {
	if a.rowsTable != nil && a.rowsTable.Valid() {
		tb := a.rowsTable.Bounds()
		rb := a.rowsTable.Rows.Bounds()
		if rb.H > 0 && rb.Y >= tb.Y {
			return rb.Y - tb.Y
		}
	}
	return tableBodyTop
}

// rowPos returns the row position of wy, a height in the window, from the
// currently mounted rows.
func (a *app) rowPos(wy float32) (float64, bool) {
	i, top, ok := a.rowAnchor()
	if !ok {
		return 0, false
	}
	return float64(i) + float64(wy-top)/tableRowH, true
}

// rowY is rowPos the other way: the height in the window of row position pos.
func (a *app) rowY(pos float64) (float32, bool) {
	i, top, ok := a.rowAnchor()
	if !ok {
		return 0, false
	}
	return top + float32(pos-float64(i))*tableRowH, true
}

// rowAnchor is the first visible mounted row and its top in window coordinates.
func (a *app) rowAnchor() (i int, top float32, ok bool) {
	if a.drag.syncBounds != nil {
		a.drag.syncBounds()
	}
	i = -1
	for k, y := range a.rowTops {
		if j, listed := a.byKey[k]; listed && (i < 0 || j < i) {
			i, top = j, y
		}
	}
	if i >= 0 {
		return i, top, true
	}
	if a.rowsTable != nil && a.rowsTable.Valid() && len(a.rowsSig.Peek()) > 0 {
		first, _ := a.rowsTable.Rows.Visible()
		rb := a.rowsTable.Rows.Bounds()
		if rb.H > 0 && first >= 0 && first < len(a.rowsSig.Peek()) {
			return first, rb.Y, true
		}
	}
	return -1, 0, false
}

// dragSelRowsPointer handles pointer events on the table's scrollable rows
// container (blank space below the last row).
func (a *app) dragSelRowsPointer(ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		a.dragSelBlankPress(ev)
	case ui.PointerMove:
		a.dragSelMove(ev.Window)
	case ui.PointerRelease:
		a.dragSelRelease(false)
	case ui.PointerCancel:
		a.dragSelRelease(true)
	}
}

// dragSelCheckPointer handles pointer events on a row's checkbox cell; over
// tells whether the pointer is over that cell, where a release clicks it.
func (a *app) dragSelCheckPointer(key string, ev ui.PointerEvent, over bool) {
	switch ev.Kind {
	case ui.PointerPress:
		a.dragSelCheckPress(key, ev)
	case ui.PointerMove:
		a.dragSelMove(ev.Window)
	case ui.PointerRelease:
		if a.drag.on {
			a.dragSelRelease(false)
			if over && ev.Button == 0 {
				a.drag.skipClick = key // the click that follows was this release
			}
		}
	case ui.PointerCancel:
		// No click follows a cancel: nothing to skip.
		a.dragSelRelease(true)
	}
}

// dragSelBlankPress starts a marquee drag selection for a primary press in the
// blank space below the last row.
func (a *app) dragSelBlankPress(ev ui.PointerEvent) {
	if ev.Button != 0 || a.mg.ren.Peek().key != "" || len(a.rowsSig.Peek()) == 0 || a.rowsTable == nil {
		return
	}
	if a.drag.syncBounds != nil {
		a.drag.syncBounds()
	}
	rb := a.rowsTable.Rows.Bounds()
	if ev.X < 0 || ev.X >= rb.W-scrollbarSlot || ev.Y < 0 || ev.Y >= rb.H {
		return
	}
	pos, ok := a.rowPos(ev.Window.Y)
	if !ok {
		return
	}
	if int(math.Floor(pos)) < len(a.rowsSig.Peek()) {
		return
	}
	a.stopDragScroll()
	tx, ty := ev.Window.X-a.tblRect.X, ev.Window.Y-a.tblRect.Y
	syncFn := a.drag.syncBounds
	a.drag = dragSel{
		on:         true,
		add:        ev.Mods&ui.Cmd != 0,
		mods:       ev.Mods,
		x0:         tx,
		y0:         ty,
		x:          tx,
		y:          ty,
		from:       pos,
		fromGen:    a.rowsGen,
		base:       a.selSet.PeekKeys(),
		syncBounds: syncFn,
	}
}

// dragSelCheckPress starts a checkbox-column drag-add for a primary press on a
// row's checkbox cell.
func (a *app) dragSelCheckPress(key string, ev ui.PointerEvent) {
	if ev.Button != 0 || a.mg.ren.Peek().key != "" || len(a.rowsSig.Peek()) == 0 || a.rowsTable == nil {
		return
	}
	row, ok := a.byKey[key]
	if !ok {
		return
	}
	if a.drag.syncBounds != nil {
		a.drag.syncBounds()
	}
	a.stopDragScroll()
	tx, ty := ev.Window.X-a.tblRect.X, ev.Window.Y-a.tblRect.Y
	syncFn := a.drag.syncBounds
	a.drag = dragSel{
		on:         true,
		check:      true,
		add:        true,
		key:        key,
		mods:       ev.Mods,
		x0:         tx,
		y0:         ty,
		x:          tx,
		y:          ty,
		from:       float64(row) + 0.5, // the drag always takes the row pressed
		fromGen:    a.rowsGen,
		base:       a.selSet.PeekKeys(),
		syncBounds: syncFn,
	}
}

// dragSelMove updates an active drag selection as the pointer moves.
func (a *app) dragSelMove(win ui.Point) {
	d := &a.drag
	if !d.on {
		return
	}
	if a.rowsGen != d.fromGen {
		a.dragSelCancel()
		return
	}
	if a.rowsTable != nil && a.rowsTable.Valid() {
		a.tblRect = a.rowsTable.Bounds()
	}
	d.x, d.y = win.X-a.tblRect.X, win.Y-a.tblRect.Y
	if !d.moved && math.Hypot(float64(d.x-d.x0), float64(d.y-d.y0)) >= dragSlop {
		d.moved = true
	}
	if !d.moved {
		return
	}
	a.dragSelApply()
	if a.rowsTable != nil {
		a.rowsTable.Repaint()
	}
	a.dragSelAutoScroll()
}

// dragSelRelease ends an active drag selection on pointer release or cancel.
func (a *app) dragSelRelease(canceled bool) {
	d := &a.drag
	if !d.on {
		return
	}
	if canceled || a.rowsGen != d.fromGen {
		a.dragSelCancel()
		return
	}
	a.stopDragScroll()
	if !d.moved {
		a.dragSelClick()
	}
	syncFn := d.syncBounds
	*d = dragSel{syncBounds: syncFn}
	if a.rowsTable != nil {
		a.rowsTable.Repaint()
	}
}

// checkBoxClicked is the OnClick of the box of row key: it toggles the row,
// unless the release of the press on that box already did (skipClick).
func (a *app) checkBoxClicked(key string, mods ui.Modifiers) {
	skip := a.drag.skipClick
	a.drag.skipClick = ""
	if skip == key {
		return
	}
	a.toggleCheckRow(key, mods)
}

// toggleCheckRow toggles row key or extends the selection on Shift-click.
func (a *app) toggleCheckRow(key string, mods ui.Modifiers) {
	i, ok := a.byKey[key]
	if !ok {
		return
	}
	switch {
	case mods&ui.Shift != 0 && a.rowsTable != nil:
		a.rowsTable.Rows.ExtendTo(i)
		a.cursor = i
	case a.selSet.PeekHas(key):
		a.selSet.Delete(key)
		a.cursor = i
	default:
		a.selSet.Add(key)
		a.cursor = i
	}
}

// dragSelClick is a press that did not move: on a box it adds the row to the
// choice or takes it out (Shift extends the choice to it); in blank space it
// clears the choice, unless with Ctrl/Cmd.
func (a *app) dragSelClick() {
	d := &a.drag
	if !d.check {
		if d.mods&ui.Cmd == 0 {
			a.clearSelection()
		}
		return
	}
	a.toggleCheckRow(d.key, d.mods)
}

// dragSelApply chooses the rows from where the drag began to the pointer,
// besides those chosen before it when it adds.
func (a *app) dragSelApply() {
	d := &a.drag
	if a.rowsGen != d.fromGen {
		a.dragSelCancel()
		return
	}
	cur, ok := a.rowPos(a.tblRect.Y + d.y)
	if !ok {
		return
	}
	lo, hi := min(d.from, cur), max(d.from, cur)
	first := max(0, int(math.Floor(lo)))
	last := min(len(a.rowsSig.Peek())-1, int(math.Ceil(hi))-1)
	next := make([]string, 0, len(d.base)+max(0, last-first+1))
	if d.add {
		next = append(next, d.base...)
	}
	for i := first; i <= last; i++ {
		next = append(next, a.rowsSig.Peek()[i].Key)
	}
	a.selSet.Replace(next...)
	if first <= last {
		a.cursor = min(max(int(math.Floor(cur)), first), last)
	}
}

// dragSelCancel ends the drag with the choice it found (Esc, a cancelled press).
func (a *app) dragSelCancel() {
	a.stopDragScroll()
	a.selSet.Replace(a.drag.base...)
	syncFn := a.drag.syncBounds
	a.drag = dragSel{syncBounds: syncFn}
	if a.rowsTable != nil {
		a.rowsTable.Repaint()
	}
}

// stopDragScroll cancels any active auto-scroll timer.
func (a *app) stopDragScroll() {
	if a.drag.cancelScroll != nil {
		a.drag.cancelScroll()
		a.drag.cancelScroll = nil
	}
	a.drag.scrollAt = time.Time{}
}

// dragSelOver returns how far d.y is into or past the top/bottom auto-scroll
// edge (negative above, positive below, 0 inside).
func (a *app) dragSelOver() float32 {
	d := &a.drag
	top := a.bodyTop() + autoScrollEdge
	bottom := a.tblRect.H - autoScrollEdge
	switch {
	case d.y < top:
		return d.y - top
	case d.y > bottom:
		return d.y - bottom
	default:
		return 0
	}
}

// dragSelAutoScroll runs a 16ms timer while a drag is held near or past the
// table's top or bottom edge, scrolling the list and updating the selection.
func (a *app) dragSelAutoScroll() {
	d := &a.drag
	if !d.on || !d.moved || a.rowsTable == nil || !a.rowsTable.Valid() {
		a.stopDragScroll()
		return
	}
	if a.rowsGen != d.fromGen {
		a.dragSelCancel()
		return
	}
	over := a.dragSelOver()
	if over == 0 {
		a.stopDragScroll()
		return
	}
	if d.cancelScroll != nil {
		return
	}
	c := a.uiCtx
	if c == nil {
		return
	}
	if d.scrollAt.IsZero() {
		d.scrollAt = c.Now()
	}
	d.cancelScroll = c.After(16*time.Millisecond, func() {
		d.cancelScroll = nil
		if !d.on || !d.moved || a.rowsTable == nil || !a.rowsTable.Valid() {
			a.stopDragScroll()
			return
		}
		if a.rowsGen != d.fromGen {
			a.dragSelCancel()
			return
		}
		ov := a.dragSelOver()
		if ov == 0 {
			a.stopDragScroll()
			return
		}
		now := c.Now()
		dt := now.Sub(d.scrollAt).Seconds()
		d.scrollAt = now
		if dt <= 0 {
			dt = 0.016
		}
		// Rows a second: from 8 at the edge up to 60 well past it.
		speed := min(8+float64(abs32(ov))*0.75, 60)
		dy := float32(dt * speed * tableRowH)
		if ov < 0 {
			dy = -dy
		}
		a.rowsTable.Rows.ScrollBy(dy)
		a.dragSelApply()
		a.rowsTable.Repaint()
		a.dragSelAutoScroll()
	})
}

// dragSelRect is the selection rectangle of a drag from blank space, in the
// table's box r as DrawOver gives it, clipped to the list below the header.
func (a *app) dragSelRect(r ui.Rect) (ui.Rect, bool) {
	d := &a.drag
	if !d.on || !d.moved || d.check || a.rowsGen != d.fromGen {
		return ui.Rect{}, false
	}
	wy, ok := a.rowY(d.from)
	if !ok {
		return ui.Rect{}, false
	}
	y0 := wy - a.tblRect.Y
	x0, x1 := max(min(d.x0, d.x), 0), min(max(d.x0, d.x), r.W)
	t, b := max(min(y0, d.y), a.bodyTop()), min(max(y0, d.y), r.H)
	if x1 <= x0 || b <= t {
		return ui.Rect{}, false
	}
	return ui.Rect{X: r.X + x0, Y: r.Y + t, W: x1 - x0, H: b - t}, true
}
