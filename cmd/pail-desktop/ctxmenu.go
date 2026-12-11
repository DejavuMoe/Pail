package main

import (
	"runtime"
	"strconv"
	"time"
	"unicode"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Menus: the context menus of the object
// table and the sidebar buckets, and the menus of the Upload, account and "⋯"
// buttons. A call site describes its menu once with a menuBuilder; macOS shows
// the description as the system's menu (the platform's convention), Windows
// and Linux draw it in the window, in the look of the other overlays, with
// icons and shortcuts.

// nativeMenus says the system draws the menus: macOS. The tests turn it off,
// so that they drive the in-window menus on every platform, and back on for
// the native path.
var nativeMenus = runtime.GOOS == "darwin"

// The in-window menu's geometry and timing.
const (
	menuMinW = 200
	menuMaxW = 320
	// menuWindowMargin is mygo's room between an overlay and the window edge
	// (layout.go windowMargin): a menu taller than the window minus twice this
	// scrolls.
	menuWindowMargin = 4
	// submenuDelay is how long the pointer rests on a row before its submenu
	// opens, or before another row's submenu closes.
	submenuDelay = 150 * time.Millisecond
)

// ---- the description --------------------------------------------------------------------------

// menuItem is one row of a menu: an item, a separator or a submenu.
type menuItem struct {
	label     string
	icon      string // Lucide name, "" for none
	shortcut  *chord
	radio     bool // Radio was called: a menuitemradio, one choice of a group
	checked   bool
	disabled  bool
	separator bool
	submenu   bool
	danger    bool // destroys data: drawn in Danger (in-window only)
	sub       []*menuItem
	action    func()
}

// menuBuilder collects a menu's items. Its methods mirror ui.Menu's so that a
// call site reads as it did with the native menu, with the action passed to
// Item instead of tested with Chosen.
type menuBuilder struct {
	items []*menuItem
	// keyboard is set while a menu opened by Shift+F10 or the menu key is
	// built: the build may then ignore where the pointer is.
	keyboard bool
}

// Item adds an item showing label; choosing it runs action.
func (m *menuBuilder) Item(label string, action func()) *menuItem {
	it := &menuItem{label: label, action: action}
	m.items = append(m.items, it)
	return it
}

// Separator adds a line between groups. Separators at either end or next to
// each other are dropped (tidy), so a call site may add one per group.
func (m *menuBuilder) Separator() { m.items = append(m.items, &menuItem{separator: true}) }

// Submenu adds an item showing label that opens a submenu, which build fills.
func (m *menuBuilder) Submenu(label string, build func(m *menuBuilder)) *menuItem {
	sub := &menuBuilder{keyboard: m.keyboard}
	build(sub)
	it := &menuItem{label: label, submenu: true, sub: tidyMenu(sub.items)}
	m.items = append(m.items, it)
	return it
}

// Command adds the command id of the command table: its label, icon and first
// shortcut, disabled while it cannot run. Choosing it runs the command; from
// names the source (see app.run).
func (m *menuBuilder) Command(a *app, id, from string) *menuItem {
	cmd := a.cmd(id)
	it := m.Item(cmd.text(), func() { a.run(id, from) }).Icon(cmd.Icon).Disabled(!a.enabled(cmd))
	it.danger = cmd.Danger
	if len(cmd.Chords) > 0 {
		it.Shortcut(cmd.Chords[0])
	}
	return it
}

// Icon shows the Lucide icon name before the label (in-window only: the
// system's menus show none).
func (it *menuItem) Icon(name string) *menuItem { it.icon = name; return it }

// Radio shows a check when on, for the item that is the current one of a
// group of which one is chosen (a theme, a language, an account): assistive
// technology hears a radio item, as in the native menu bar's Language menu.
func (it *menuItem) Radio(on bool) *menuItem {
	it.radio, it.checked = true, on
	return it
}

// Disabled dims the item: it cannot be chosen, and the keyboard skips it.
func (it *menuItem) Disabled(d bool) *menuItem { it.disabled = d; return it }

// Shortcut shows ch by the item, as the key that does the same; the window
// handles the key itself (bindShortcuts).
func (it *menuItem) Shortcut(ch chord) *menuItem { it.shortcut = &ch; return it }

// tidyMenu drops the separators at either end and the second of two in a row.
func tidyMenu(items []*menuItem) []*menuItem {
	out := items[:0:0]
	for _, it := range items {
		if it.separator && (len(out) == 0 || out[len(out)-1].separator) {
			continue
		}
		out = append(out, it)
	}
	for len(out) > 0 && out[len(out)-1].separator {
		out = out[:len(out)-1]
	}
	return out
}

// nativeItems fills a system menu with items.
func nativeItems(nm *ui.Menu, items []*menuItem) {
	for _, it := range items {
		it := it
		switch {
		case it.separator:
			nm.Separator()
		case it.submenu:
			nm.Submenu(it.label, func(sm *ui.Menu) { nativeItems(sm, it.sub) }).Disabled(it.disabled)
		default:
			ni := nm.Item(it.label).Disabled(it.disabled)
			if it.radio {
				ni.Radio(it.checked)
			}
			if it.shortcut != nil {
				ni.Shortcut(it.shortcut.Mods, it.shortcut.Key)
			}
			if it.danger {
				ni.Danger()
			}
			if it.action != nil {
				ni.OnClick(it.action)
			}
		}
	}
}

// ---- attaching a menu --------------------------------------------------------------------------

// menuSpec says how a context menu opens from the keyboard and what assistive
// technology calls it.
type menuSpec struct {
	// name says the menu's accessible name as it opens, in the language then
	// (locales.X): what made the element keeps no text of the language it was
	// made in.
	name func() string
	// keyAt is where Shift+F10 or the menu key opens it, in window DIPs; nil
	// opens it below the top of the element.
	keyAt func() (x, y float32, ok bool)
	// noKeys leaves Shift+F10 and the menu key to what has the focus inside the
	// element, as a text input with its own editing menu.
	noKeys bool
}

// title is the menu's accessible name as it opens.
func (s menuSpec) title() string {
	if s.name == nil {
		return ""
	}
	return s.name()
}

// contextMenu gives el a context menu, which build fills as it opens: where el
// is right-clicked, or, while the focus is in el, for Shift+F10 or the menu
// key.
func (a *app) contextMenu(el ui.Element, spec menuSpec, build func(m *menuBuilder)) {
	if nativeMenus {
		el.ContextMenu(func(nm *ui.Menu) {
			mb := &menuBuilder{}
			build(mb)
			nativeItems(nm, tidyMenu(mb.items))
		})
		return
	}
	var lastAt ui.Point
	hasAt := false
	el.OnMenuPress(func(at ui.Point) {
		lastAt = at
		hasAt = true
	})
	openKey := func() {
		hasAt = false
		b := el.Bounds()
		x, y := b.X, b.Y+min(b.H, 32)
		if spec.keyAt != nil {
			if kx, ky, ok := spec.keyAt(); ok {
				x, y = kx, ky
			}
		}
		a.openContextMenu(spec.title(), build, x, y, true)
	}
	// mygo finds which element a right-click is for, opening on the button's
	// release on Windows and its press elsewhere. Leaving the system menu empty
	// shows nothing so our in-window menu draws at the pointer. mygo builds a
	// menu as a computation that follows what it reads, where no signal may be
	// written, so the in-window menu opens in the next turn.
	el.ContextMenu(func(*ui.Menu) {
		at, pointer := lastAt, hasAt
		hasAt = false
		a.post(func() {
			switch {
			case pointer:
				a.openContextMenu(spec.title(), build, at.X, at.Y, false)
			case !spec.noKeys:
				openKey()
			default:
				b := el.Bounds()
				a.openContextMenu(spec.title(), build, b.X, b.Y+min(b.H, 32), false)
			}
		})
	})
	if spec.noKeys {
		return
	}
	el.OnShortcut(ui.Shift, ui.KeyF10, openKey)
	el.OnShortcut(0, ui.KeyContextMenu, openKey)
}

func (a *app) openContextMenu(name string, build func(m *menuBuilder), x, y float32, keyboard bool) {
	mb := &menuBuilder{keyboard: keyboard}
	build(mb)
	if a.openMenu("", name, tidyMenu(mb.items), keyboard) {
		a.popup.point, a.popup.x, a.popup.y = true, x, y
		a.menuChanged()
	}
}

// buttonMenu makes el, a button, open a menu below it, which build fills as it
// opens: for a click, Enter or Space, or Down while it has the focus. owner
// tells this button's menu from the others; name is the menu's accessible
// name, the button's label, which it reads as the menu opens: a function of
// the language (locales.X) says it in the language then.
func (a *app) buttonMenu[N ui.StringValue](el ui.Element, owner string, name N, build func(m *menuBuilder)) {
	if nativeMenus {
		el.Menu(func(nm *ui.Menu) {
			mb := &menuBuilder{}
			build(mb)
			nativeItems(nm, tidyMenu(mb.items))
		})
		return
	}
	isOpen := func() bool {
		m := a.menuSig.Get()
		return m.open && m.owner == owner
	}
	el.Role(ui.RoleMenuButton).Expanded(isOpen).Style(
		// The button stays pressed while its menu shows; the menu is the second cue.
		s.When(isOpen, s.Background(s.Palette.SurfacePressed)),
	)
	openFrom := func(keyboard bool) {
		mb := &menuBuilder{keyboard: keyboard}
		build(mb)
		if a.openMenu(owner, readStringValue(name), tidyMenu(mb.items), keyboard) {
			a.popup.anchor = el
			a.menuChanged()
		}
	}
	el.OnClick(func() { openFrom(el.FocusVisible()) })
	el.OnShortcut(0, ui.KeyDown, func() { openFrom(true) })
	ui.OnCleanup(func() {
		if a.menuOpen() && a.popup.owner == owner {
			a.closeMenu()
		}
	})
}

// ---- the in-window menu ------------------------------------------------------------------------

// menuLevel is the root menu or an open submenu.
type menuLevel struct {
	items  []*menuItem
	cur    int // the highlighted row, -1 for none
	parent int // the row of the level above this submenu opened from
	scroll *ui.ScrollState
	reveal bool // scroll the highlighted row into view (the keyboard moved it)
	// ptr is where the pointer last was over the level's list; only a pointer
	// that moves takes the highlight (as in the command palette). ptrSeen is
	// false until the first pointer move.
	ptr      [2]float32
	ptrSeen  bool
	ptrMoved bool
	hoverIdx int
	rects    []ui.Rect    // the rows as last laid out, in window DIPs
	rows     []ui.Element // live row elements for ActiveDescendant / ScrollIntoView / Bounds
	box      ui.Rect      // the panel as last laid out
}

// menuState is the one in-window menu: opening another replaces it.
type menuState struct {
	gen   uint64 // incremented on every openMenu so a replacement remounts cleanly
	owner string // the menu button it belongs to, "" for a context menu
	name  string
	// point is set for a context menu, which opens at (x, y); a button's menu
	// opens below anchor.
	point        bool
	x, y         float32
	anchor       ui.Element
	levels       []*menuLevel
	kbd          int // the level the keyboard moves in
	cancelIntent func()
}

// menuDepth is how many levels of the in-window menu menuShown follows: the
// root and its submenus.
const menuDepth = 4

// menuShown is what the in-window menu's views read of a.popup, as one
// comparable value: which menu is open, the level the keyboard is in, and per
// level the highlighted row and the row of the level above it opened from
// (-1 for none).
type menuShown struct {
	open   bool
	gen    uint64
	owner  string
	kbd    int
	cur    [menuDepth]int
	parent [menuDepth]int
}

// menuOpen reports whether the in-window menu shows (untracked).
func (a *app) menuOpen() bool { return a.menuSig.Peek().open }

// menuChanged hands the menu's state to the views after a change of a.popup.
func (a *app) menuChanged() { a.showMenu(a.menuOpen()) }

// showMenu hands the menu's state to the views, open or closed: menuSig is
// what they read of a.popup, and whether it shows.
func (a *app) showMenu(open bool) {
	m := &a.popup
	st := menuShown{open: open, gen: m.gen, owner: m.owner, kbd: m.kbd}
	for i := range st.cur {
		st.cur[i], st.parent[i] = -1, -1
		if i < len(m.levels) {
			st.cur[i] = m.levels[i].cur
			if i > 0 {
				st.parent[i] = m.levels[i].parent
			}
		}
	}
	a.menuSig.Set(st)
}

func (a *app) cancelMenuIntent() {
	if a.popup.cancelIntent != nil {
		a.popup.cancelIntent()
		a.popup.cancelIntent = nil
	}
}

// openMenu opens items as the in-window menu, replacing any menu open. A menu
// opened from the keyboard highlights its first item. It reports false for a
// menu without items, which does not open.
func (a *app) openMenu(owner, name string, items []*menuItem, keyboard bool) bool {
	if len(items) == 0 {
		return false
	}
	a.cancelMenuIntent()
	lv := &menuLevel{
		items:    items,
		cur:      -1,
		scroll:   ui.NewScrollState(),
		hoverIdx: -1,
		rects:    make([]ui.Rect, len(items)),
	}
	if keyboard {
		lv.cur = nextMenuItem(items, -1, 1)
	}
	gen := a.popup.gen + 1
	a.popup = menuState{
		gen:    gen,
		owner:  owner,
		name:   name,
		levels: []*menuLevel{lv},
	}
	a.showMenu(true)
	return true
}

// closeMenu closes the menu chain, giving focus back to what had it.
func (a *app) closeMenu() {
	a.cancelMenuIntent()
	if !a.menuOpen() {
		return
	}
	a.showMenu(false)
}

// nextMenuItem is the item after cur in direction d (1 or -1) that can be
// chosen, going round and skipping separators and disabled items; cur -1
// starts before the first (d 1) or after the last (d -1). With none, it
// returns cur.
func nextMenuItem(items []*menuItem, cur, d int) int {
	n := len(items)
	start := cur
	if cur < 0 && d < 0 {
		start = 0
	}
	for i := 1; i <= n; i++ {
		j := ((start+d*i)%n + n) % n
		if it := items[j]; !it.separator && !it.disabled {
			return j
		}
	}
	return cur
}

// menuLetter is the next item after cur, going round, whose label starts with
// r (case-insensitively), or cur.
func menuLetter(items []*menuItem, cur int, r rune) int {
	n := len(items)
	for i := 1; i <= n; i++ {
		j := ((cur+i)%n + n) % n
		it := items[j]
		if it.separator || it.disabled {
			continue
		}
		for _, first := range it.label {
			if unicode.IsLetter(first) || unicode.IsDigit(first) {
				if unicode.ToLower(first) == r {
					return j
				}
				break
			}
		}
	}
	return cur
}

// menuHeight is the height of a level's rows with the panel padding.
func menuHeight(items []*menuItem) float32 {
	h := float32(8)
	for _, it := range items {
		if it.separator {
			h += 9
		} else {
			h += listRowH
		}
	}
	return h
}

// openSubmenu opens the submenu of row i of level li, closing what is open
// below li; from the keyboard, its first item is highlighted and the keyboard
// moves into it. Any other row closes what is open below li.
func (a *app) openSubmenu(li, i int, keyboard bool) {
	m := &a.popup
	if li < 0 || li >= len(m.levels) || i < 0 || i >= len(m.levels[li].items) {
		return
	}
	it := m.levels[li].items[i]
	if !it.submenu || it.disabled || len(it.sub) == 0 {
		if len(m.levels) > li+1 {
			m.levels = m.levels[:li+1]
			m.kbd = min(m.kbd, li)
			a.menuChanged()
		}
		return
	}
	if li+1 >= len(m.levels) || m.levels[li+1].parent != i {
		sub := &menuLevel{
			items:    it.sub,
			cur:      -1,
			parent:   i,
			scroll:   ui.NewScrollState(),
			hoverIdx: -1,
			rects:    make([]ui.Rect, len(it.sub)),
		}
		m.levels = append(m.levels[:li+1], sub)
	}
	if keyboard {
		sub := m.levels[li+1]
		if sub.cur < 0 {
			sub.cur = nextMenuItem(sub.items, -1, 1)
		}
		m.kbd = li + 1
	}
	a.menuChanged()
}

// chooseMenuItem is a click or Enter on row i of level li: a submenu opens; an
// item closes the whole chain and runs its action in the next turn, once the
// focus is back where it was, so a dialog the action opens keeps it.
func (a *app) chooseMenuItem(li, i int, keyboard bool) {
	m := &a.popup
	if li < 0 || li >= len(m.levels) || i < 0 || i >= len(m.levels[li].items) {
		return
	}
	it := m.levels[li].items[i]
	if it.separator || it.disabled {
		return
	}
	a.cancelMenuIntent()
	if it.submenu {
		a.openSubmenu(li, i, keyboard)
		return
	}
	a.closeMenu()
	if it.action != nil {
		a.post(it.action)
	}
}

// menuLayer builds the open menu over the window, after the dialogs. A
// transparent modal layer under it takes presses outside the menu, which close
// it and reach nothing else, as the system's menus do on Windows; it is modal,
// so the window's shortcuts wait, focus returns on close, and screen readers
// see only the menu.
func (a *app) menuLayer() {
	c := ui.Current()
	winSize := c.Size()
	winActive := c.WindowActive()

	open := ui.NewMemo(func() bool { return a.menuSig.Get().open })
	ui.Show(open, func() {
		ui.OnCleanup(func() {
			a.cancelMenuIntent()
		})
		initSize := winSize.Peek()
		ui.Watch(winSize.Get, func(sz, _ ui.Size) {
			if sz != initSize && a.menuOpen() {
				a.closeMenu()
			}
		})
		ui.Watch(winActive.Get, func(active, prev bool) {
			if !active && prev && a.menuOpen() {
				a.closeMenu()
			}
		})

		ui.DynamicOn(func() uint64 {
			return a.menuSig.Get().gen
		}, func(uint64) {
			if !a.menuOpen() || len(a.popup.levels) == 0 {
				return
			}
			ui.Overlay(func() {
				layer := ui.Box().Key("menu-layer").
					Style(fillParent).
					Modal().KeepFocus()
				layer.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress {
						a.closeMenu()
					}
				})
				layer.Children(func() {
					// keys has the keyboard while the menu shows. It is the one element
					// of the modal layer that takes the focus, so the layer moves the
					// focus to it as it opens and keeps how the focus showed:
					// Element.Focus would show it as the keyboard's, ringing the menu
					// and, once it closed, the button a click opened it from. It has
					// no size and no ring: the highlighted row says where the keys are.
					gen := a.popup.gen
					keys := ui.Box().Key("menu-keys").
						Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).
						TabStop(false).FocusRing(false).
						OnKey(a.menuOnKey).
						OnFocusLeave(func() {
							if a.menuOpen() && a.popup.gen == gen {
								a.closeMenu()
							}
						})
					a.menuRootAnchor(keys, winSize)
				})
			})
		})
	})
}

// menuRootAnchor places the anchor box inside the modal layer and mounts the
// root menu panel (and recursively any open submenus) via ui.AttachTo. holder
// has the keyboard (menuLayer).
func (a *app) menuRootAnchor(holder ui.Element, winSize ui.Reader[ui.Size]) {
	m := &a.popup
	var target ui.Element
	place := ui.Placement{Side: ui.SideBottom, Align: s.Start, EdgeMargin: menuWindowMargin}
	// PassThrough finds the hover again as it is set, which can leave an element
	// that went (the row of the menu a click just chose from) and so write a
	// signal. Bound to the menu showing (true here), it is set in the binding's
	// apply, not in this body (as a mark's, motion.go).
	shown := func() bool { return a.menuSig.Get().open }
	if m.point {
		target = ui.Box().Key("menu-point").
			Style(s.Position(s.Absolute), s.Left(m.x), s.Top(m.y), s.Width(0), s.Height(0)).
			PassThrough(shown)
	} else {
		r := m.anchor.Bounds()
		target = ui.Box().Key("menu-anchor").
			Style(s.Position(s.Absolute), s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H)).
			PassThrough(shown)
		place.Offset = 4
		winW := winSize.Peek().Width
		if winW > 0 && r.X+menuMaxW > winW-menuWindowMargin && r.X+r.W > winW-r.X {
			place.Align = s.End
		}
	}
	a.renderMenuLevel(0, target, place, holder, winSize)
}

// renderMenuLevel mounts level li attached to target, and recursively mounts
// level li+1 whenever a submenu of level li is open. holder has the keyboard
// (menuLayer): it is told which row the keys are on.
func (a *app) renderMenuLevel(li int, target ui.Element, place ui.Placement, holder ui.Element, winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	m := &a.popup
	if li >= len(m.levels) {
		return
	}
	lv := m.levels[li]
	if lv.scroll == nil {
		lv.scroll = ui.NewScrollState()
	}
	name := m.name
	if li > 0 && li-1 < len(m.levels) {
		name = m.levels[li-1].items[lv.parent].label
	}
	slot := false
	for _, it := range lv.items {
		slot = slot || it.icon != ""
	}
	if len(lv.rects) != len(lv.items) {
		lv.rects = make([]ui.Rect, len(lv.items))
	}
	lv.rows = make([]ui.Element, len(lv.items))

	ui.AttachTo(target, place, func(panel ui.Element) {
		panel.Key("menu-panel:"+strconv.Itoa(li)).
			Role(ui.RoleMenu).
			Label(name).
			Style(
				s.Direction(s.Vertical),
				s.MinWidth(menuMinW),
				s.MaxWidth(menuMaxW),
				s.MaxHeight(func() float32 { return max(listRowH, winSize.Get().Height-2*menuWindowMargin) }),
			)
		if li > 0 {
			panel.Style(s.Margin(-4, 0, 0, 0))
		}
		overlayPanel(panel, overlayPopover)
		fadeIn(panel)
		// Absorb clicks on panel padding so they don't fall through to the backdrop.
		panel.KeepFocus().OnPointer(func(ui.PointerEvent) {})

		tall := func() bool {
			maxH := winSize.Get().Height - 2*menuWindowMargin
			return menuHeight(lv.items) > maxH
		}
		list := ui.ScrollView().TrackScroll(lv.scroll).
			Style(s.Shrink(1), s.MinHeight(0)).
			ScrollbarInsets(s.Pad(0, scrollBarInset, 0, 0))
		list.OnPointerMove(func(x, y float32) {
			if lv.ptrSeen && x == lv.ptr[0] && y == lv.ptr[1] {
				return
			}
			lv.ptr = [2]float32{x, y}
			lv.ptrSeen = true
			lv.ptrMoved = true
			if lv.hoverIdx >= 0 && lv.hoverIdx < len(lv.items) {
				a.menuHoverRow(c, li, lv.hoverIdx)
			}
		})
		list.Children(func() {
			ui.Column().Style(
				s.Padding(4),
				s.PaddingRight(func() float32 {
					if tall() {
						return scrollGutter
					}
					return 4
				}),
			).Children(func() {
				for i, it := range lv.items {
					if it.separator {
						listSeparator()
						continue
					}
					lv.rows[i] = a.menuRow(c, li, i, slot)
				}
			})
		})

		// Capture laid-out geometry once after layout (0 frames at rest) and
		// refresh row rects whenever the list scrolls.
		captureBounds := func() bool {
			b := panel.Bounds()
			if b.W <= 0 {
				return false
			}
			lv.box = b
			for i, r := range lv.rows {
				if r != (ui.Element{}) {
					lv.rects[i] = r.Bounds()
				}
			}
			return true
		}
		ui.OnFrame(func(ui.Frame) bool {
			return !captureBounds()
		})
		ui.Effect(func() {
			lv.scroll.Y()
			captureBounds()
		})

		if li == 0 {
			ui.Effect(func() {
				a.menuSig.Get()
				if !a.menuOpen() || len(m.levels) == 0 {
					return
				}
				kbd := min(m.kbd, len(m.levels)-1)
				curLv := m.levels[kbd]
				if curLv.cur >= 0 && curLv.cur < len(curLv.rows) && curLv.rows[curLv.cur] != (ui.Element{}) {
					holder.ActiveDescendant(curLv.rows[curLv.cur])
					if curLv.reveal {
						curLv.reveal = false
						curLv.rows[curLv.cur].ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
				} else {
					holder.ActiveDescendant(ui.Element{})
				}
			})
		}

		// Recursively mount the next submenu level beside its parent row.
		ui.DynamicOn(func() int {
			if li+1 < menuDepth {
				return a.menuSig.Get().parent[li+1]
			}
			return -1
		}, func(parentIdx int) {
			if parentIdx >= 0 && parentIdx < len(lv.rows) && lv.rows[parentIdx] != (ui.Element{}) {
				subPlace := ui.Placement{Side: ui.SideRight, Align: s.Start, Offset: 4, EdgeMargin: menuWindowMargin}
				a.renderMenuLevel(li+1, lv.rows[parentIdx], subPlace, holder, winSize)
			}
		})
	})
}

// menuHoverRow highlights row i of level li under a moving pointer and starts
// the submenuDelay timer to open its submenu (or close an unrelated submenu).
func (a *app) menuHoverRow(c *ui.Context, li, i int) {
	m := &a.popup
	if !a.menuOpen() || li < 0 || li >= len(m.levels) || i < 0 || i >= len(m.levels[li].items) {
		return
	}
	lv := m.levels[li]
	it := lv.items[i]
	if it.disabled || it.separator {
		return
	}
	if lv.cur == i && m.kbd == li {
		return
	}
	lv.cur, m.kbd = i, li
	for l := li; l > 0; l-- {
		m.levels[l-1].cur = m.levels[l].parent // the rows leading here stay lit
	}
	a.cancelMenuIntent()
	gen := m.gen
	m.cancelIntent = c.After(submenuDelay, func() {
		m.cancelIntent = nil
		if !a.menuOpen() || m.gen != gen || li >= len(m.levels) || m.levels[li].cur != i {
			return
		}
		a.openSubmenu(li, i, false)
	})
	a.menuChanged()
}

// menuOnKey moves the keyboard through the menu: Up and Down (going round,
// skipping separators and disabled items), Home and End, Right or Enter into a
// submenu, Left out of it, Enter or Space to choose, Escape to close the
// innermost level, and a letter to the next item starting with it.
func (a *app) menuOnKey(ev ui.KeyEvent) bool {
	if ev.Mods != 0 {
		return false
	}
	m := &a.popup
	if !a.menuOpen() || len(m.levels) == 0 {
		return false
	}
	m.kbd = min(m.kbd, len(m.levels)-1)
	lv := m.levels[m.kbd]
	move := func(to int) {
		lv.ptrMoved = false
		lv.cur, lv.reveal = to, true
		a.cancelMenuIntent()
		a.menuChanged()
	}
	switch {
	case ev.Key == ui.KeyEscape:
		a.cancelMenuIntent()
		if len(m.levels) > 1 {
			m.levels = m.levels[:len(m.levels)-1]
			m.kbd = min(m.kbd, len(m.levels)-1)
			a.menuChanged()
		} else {
			a.closeMenu()
		}
		return true
	case ev.Key == ui.KeyDown:
		move(nextMenuItem(lv.items, lv.cur, 1))
		return true
	case ev.Key == ui.KeyUp:
		move(nextMenuItem(lv.items, lv.cur, -1))
		return true
	case ev.Key == ui.KeyHome:
		move(nextMenuItem(lv.items, -1, 1))
		return true
	case ev.Key == ui.KeyEnd:
		move(nextMenuItem(lv.items, -1, -1))
		return true
	case ev.Key == ui.KeyLeft:
		a.cancelMenuIntent()
		if m.kbd > 0 {
			m.levels = m.levels[:m.kbd]
			m.kbd--
			a.menuChanged()
		}
		return true
	case ev.Key == ui.KeyRight:
		a.cancelMenuIntent()
		if lv.cur >= 0 && lv.items[lv.cur].submenu {
			a.openSubmenu(m.kbd, lv.cur, true)
		}
		return true
	case ev.Key == ui.KeyEnter, ev.Key == ui.KeySpace:
		a.cancelMenuIntent()
		if lv.cur >= 0 {
			a.chooseMenuItem(m.kbd, lv.cur, true)
		}
		return true
	case ev.Key >= ui.KeyA && ev.Key <= ui.KeyZ:
		move(menuLetter(lv.items, lv.cur, 'a'+rune(ev.Key-ui.KeyA)))
		return true
	case ev.Key >= ui.Key0 && ev.Key <= ui.Key9:
		move(menuLetter(lv.items, lv.cur, '0'+rune(ev.Key-ui.Key0)))
		return true
	}
	return false
}

// menuRow is row i of level li (see listRow): highlighted (ActiveFill) where
// the keyboard or the pointer is, checked with an Accent check, dimmed and
// skipped when disabled, with a chevron when it opens a submenu.
func (a *app) menuRow(c *ui.Context, li, i int, slot bool) ui.Element {
	m := &a.popup
	lv := m.levels[li]
	it := lv.items[i]
	idx := i
	levelIdx := li
	row := ui.Row().Key("menu-item:" + strconv.Itoa(i)).Label(it.label)
	if it.radio {
		row.Role(ui.RoleMenuItemRadio).Checked(it.checked)
	} else {
		row.Role(ui.RoleMenuItem)
	}
	if it.submenu {
		row.Expanded(func() bool {
			return levelIdx+1 < menuDepth && a.menuSig.Get().parent[levelIdx+1] == idx
		})
	}
	var ic *ui.SVG
	if it.icon != "" {
		ic = icons.Get(it.icon)
	}
	shortcut := ""
	if it.shortcut != nil {
		shortcut = it.shortcut.String()
	}
	listRow(row, rowSpec{
		Icon: ic, IconSlot: slot, Label: it.label, Shortcut: shortcut,
		Checked: it.checked, Disabled: it.disabled,
		HighlightedFn: func() bool {
			return levelIdx < menuDepth && a.menuSig.Get().cur[levelIdx] == idx && !it.disabled
		},
		Submenu: it.submenu,
		Danger:  it.danger,
	})
	row.OnHover(func(in bool) {
		if in {
			lv.hoverIdx = idx
			if lv.ptrMoved {
				a.menuHoverRow(c, levelIdx, idx)
			}
		} else if lv.hoverIdx == idx {
			lv.hoverIdx = -1
		}
	})
	row.OnClick(func() {
		a.chooseMenuItem(levelIdx, idx, false)
	})
	return row
}
