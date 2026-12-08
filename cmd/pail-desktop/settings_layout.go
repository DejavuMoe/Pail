package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The shape of the Settings page: a rail of
// sections beside one scrolling column of groups. A group is a titled card of
// rows. A row has its label at the left and its control at the right edge of
// the card, so the controls of a group end on one line whatever their widths.

const (
	settingsColW     = 720 // the column of groups, at most
	settingsRailW    = 176 // the rail of sections
	settingsRailNeed = 880 // the page width that has room for the rail beside the column
	settingsPad      = 24  // around the column; the scrollbar's slot is inside it
	settingsGroupGap = 20  // above a group's title
	settingsRowH     = 44  // a row with a 28px control and 8px above and below
	settingsRowPad   = 14  // the inset of a row in its card
	settingsWideW    = 320 // a path, an address
	settingsSelW     = 220 // a drop-down
	settingsNumW     = 112 // a number and its unit
	settingsSpyLead  = 32  // how far above the top of the page a section already counts as current
)

// settingsSec is one section of the page: a group and its row in the rail.
type settingsSec struct {
	id    string
	title func() string
}

// settingsSecs are the sections in the order of the page.
var settingsSecs = []settingsSec{
	{"appearance", locales.SettingsAppearance},
	{"transfers", locales.SettingsTransfers},
	{"downloads", locales.SettingsDownloads},
	{"network", locales.SettingsNetwork},
	{"security", locales.VaultSecurity},
	{"diagnostics", locales.SettingsDiagnostics},
	{"updates", locales.SettingsUpdates},
	{"about", locales.SettingsAbout},
}

// settingsRail is what the page remembers between frames: how far it is
// scrolled, whether the rail shows, and which section the rail marks.
type settingsRail struct {
	scroll *ui.ScrollState
	bp     breakpoint
	// pin is the section last chosen in the rail. It stays the current one until
	// the page is scrolled by hand: the last sections cannot reach the top of
	// the page, and the rail must still mark the one that was asked for. pinY is
	// where the page came to rest for it.
	pin    string
	pinSig *ui.Signal[string]
	pinY   float32
	pinSet bool
	// want is a section to go to once the page is laid out (openUpdates).
	want    string
	wantSig *ui.Signal[int]
	// tops is where each section starts in the content, measured from the
	// mounted section elements (els) relative to pageEl. It says where the page
	// scrolls to and which row the rail marks; nothing is laid out from it.
	tops     map[string]float32
	els      map[string]ui.Element
	pageEl   ui.Element
	railMark markGroup
	rows     int // the rows drawn so far in the card being built
}

func (n *settingsRail) scrollState() *ui.ScrollState {
	if n.scroll == nil {
		n.scroll = ui.NewScrollState()
	}
	return n.scroll
}

func (n *settingsRail) pinSignal() *ui.Signal[string] {
	if n.pinSig == nil {
		n.pinSig = ui.NewSignal(n.pin)
	}
	return n.pinSig
}

// wantSignal wakes the page when a section is asked for (ask).
func (n *settingsRail) wantSignal() *ui.Signal[int] {
	if n.wantSig == nil {
		n.wantSig = ui.NewSignal(0)
	}
	return n.wantSig
}

// ask has the page go to section id once it is laid out; a page that is up
// hears it at once, one made later finds want when it is built.
func (n *settingsRail) ask(id string) {
	n.want = id
	n.wantSignal().Update(func(v int) int { return v + 1 })
}

// measure updates tops from the laid-out bounds of the mounted section columns.
// Sections do not move relative to content while gliding, so callers skip this
// while scrolling programmatically unless a section has not been measured yet.
func (n *settingsRail) measure(scrollY float32) {
	if len(n.els) == 0 {
		return
	}
	pb := n.pageEl.Bounds()
	if pb.H <= 0 {
		return
	}
	if n.tops == nil {
		n.tops = map[string]float32{}
	}
	for id, el := range n.els {
		if b := el.Bounds(); b.H > 0 {
			n.tops[id] = b.Y - pb.Y + scrollY
		}
	}
}

// syncPin updates the pinned section after the scroll position or glide state
// changes (called from ui.Watch in settingsView so signal writes stay legal).
func (n *settingsRail) syncPin(y float32, scrolling bool) {
	if !scrolling {
		n.measure(y)
	}
	if n.pin == "" {
		return
	}
	switch {
	case scrolling:
		n.pinSet = false
	case !n.pinSet:
		n.pinSet, n.pinY = true, y
	case y < n.pinY-1 || y > n.pinY+1:
		n.pin = ""
		n.pinSignal().Set("")
	}
}

// goTo brings a section to the top of the page, as far as the page goes, and
// marks it in the rail.
func (n *settingsRail) goTo(id string) {
	st := n.scrollState()
	n.measure(st.Y())
	top, ok := n.tops[id]
	if !ok {
		return // not laid out yet: there was no frame to choose it in either
	}
	n.pin, n.pinSet = id, false
	n.pinSignal().Set(id)
	glideTo(st, top)
}

// current is the section the rail marks: the pinned one, or the one the page
// stands in.
func (n *settingsRail) current() string {
	st := n.scrollState()
	y := st.Y()
	scrolling := st.Scrolling()
	pin := n.pinSignal().Get()
	if pin != "" && n.pin != "" {
		if scrolling || !n.pinSet || (y >= n.pinY-1 && y <= n.pinY+1) {
			return pin
		}
	}
	return n.spied()
}

// spied is the section the page stands in: the last one that starts at or
// above the top of the page; at the end of the page, the last one.
func (n *settingsRail) spied() string {
	st := n.scrollState()
	y := st.Y()
	maxY := st.MaxY()
	if !st.Scrolling() {
		n.measure(y)
	}
	cur, last := settingsSecs[0].id, ""
	for _, sec := range settingsSecs {
		top, ok := n.tops[sec.id]
		if !ok {
			continue
		}
		last = sec.id
		if top <= y+settingsSpyLead {
			cur = sec.id
		}
	}
	if last != "" && maxY > 0 && y >= maxY-1 {
		cur = last
	}
	return cur
}

// navRow is one row of a list of sections (the Settings rail, the nav of the
// bucket settings dialog): 28px high, ActiveFill and Text for the current
// one, TextMuted for the others (two cues). The fill comes from the row that
// was current before; g is the list's mark.
func navRow(g *markGroup, key, label string, on func() bool) ui.Element {
	row := ui.ButtonBase().Key(key).Label(label).Style(
		style.Height(28), style.Padding(0, 8), style.Radius(RadiusControl),
		style.Align(style.Center), style.Justify(style.Start),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		style.When(on, style.Background(style.Transparent)),
	)
	ringInside(row)
	return row.Children(func() {
		currentFill(g, key, on, row)
		ui.Text(label).Style(
			style.FontSize(sizeBody),
			style.TextColor(style.Palette.TextMuted),
			style.When(on, style.TextColor(style.Palette.Text)),
			style.SingleLine(true),
		)
	})
}

// settingsRailView is the rail: one navRow per section. Choosing one glides
// the page to it.
func (a *app) settingsRailView(cur *ui.Memo[string]) {
	n := &a.srail
	rail := ui.Column().Key("settings-rail").Style(
		style.Width(settingsRailW), style.NoShrink(true),
		style.Padding(settingsPad, 0, settingsPad, 16), style.Gap(2),
	).Label(locales.SettingsSections())
	fill := &n.railMark
	rail.Children(func() {
		for _, sec := range settingsSecs {
			id := sec.id
			navRow(fill, "srail:"+id, sec.title(), func() bool {
				return cur.Get() == id
			}).OnClick(func() {
				n.goTo(id)
			})
		}
	})
}

// settingsGroup is one section of the page: its title and what body draws
// under it (a settingsCard, and any notice above it).
func (a *app) settingsGroup(id string, body func()) {
	n := &a.srail
	title := id
	for _, sec := range settingsSecs {
		if sec.id == id {
			title = sec.title()
		}
	}
	col := ui.Column().Key("ssec:"+id).Style(style.Padding(settingsGroupGap, 0, 0, 0), style.Gap(8))
	if n.els == nil {
		n.els = map[string]ui.Element{}
	}
	n.els[id] = col
	col.Children(func() {
		sectionLabel(title).Style(style.MarginStart(2))
		body()
	})
}

// settingsCard is the card of a group: the Card fill with a hairline outline.
// Its rows part themselves with hairlines.
func (a *app) settingsCard(rows func()) {
	a.srail.rows = 0
	ui.Column().Style(
		style.Radius(RadiusPopover),
		bgTok(func(k tokens) style.Color { return k.Card }),
		style.BorderWidth(1),
		style.BorderColor(style.Palette.Border),
	).Children(rows)
}

// settingsRow is a row of a card without a "?".
func (a *app) settingsRow[E ui.StringValue](label string, err E, control func()) {
	a.settingsRowHelp(label, "", err, control)
}

// settingsRowHelp is a row of a card: the label and its "?" (when help is set)
// at the left, what control draws at the right. notes are muted lines under
// the label, for a fact about the setting as it is now; err, why the last edit
// was not saved, comes under them.
func (a *app) settingsRowHelp[E ui.StringValue](label, help string, err E, control func(), notes ...string) {
	if a.srail.rows > 0 {
		hairline()
	}
	a.srail.rows++
	row := ui.Row().Key("srow:"+label).Group().Style(
		style.MinHeight(settingsRowH), style.Padding(8, settingsRowPad),
		style.Gap(16), style.Align(style.Center),
	)
	row.Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			ui.Row().Style(style.Gap(2), style.MinHeight(helpHitSize), style.Align(style.Center)).Children(func() {
				tipIfCut(ui.Text(label).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Shrink(1), style.MinWidth(0)), label)
				if help != "" {
					// The "?" of every row at once is noise: it shows on the row
					// under the pointer or with the keyboard on it, and keeps its
					// room meanwhile, so nothing moves.
					helpIcon(help).Style(
						style.Opacity(0),
						style.GroupHover(style.Opacity(1)),
						style.FocusVisible(style.Opacity(1)),
					)
				}
			})
			for _, note := range notes {
				ui.Text(note).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
			}
			if str, ok := any(err).(string); ok {
				if str != "" {
					ui.Text(str).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
				}
			} else {
				ui.Show(func() bool { return readStringValue(err) != "" }, func() {
					ui.Text(err).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
				})
			}
		})
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Justify(style.End), style.Shrink(1), style.MinWidth(0)).Children(control)
	})
}

// settingsActions is the last row of a card for what applies the rows above
// it: buttons at the right, under the controls.
func (a *app) settingsActions(key string, body func()) {
	if a.srail.rows > 0 {
		hairline()
	}
	a.srail.rows++
	ui.Column().Key(key).Style(style.Padding(8, settingsRowPad), style.Gap(4), style.Align(style.End)).Children(body)
}

// The theme pictures: a window in miniature, in the colours of the theme it
// stands for. They are drawn from the tokens, so they follow the palette.
const (
	thumbW, thumbH = 60, 38
	thumbPad       = 3                        // between the picture and the ring around it
	thumbRadii     = RadiusControl - thumbPad // concentric with the ring
	thumbSide      = 16                       // the sidebar of the picture
)

// themePick is one picture of a themePicker: its name and the palette it is
// drawn in. With half it shows two, the left half in k and the right in half:
// the desktop's own theme, which is either.
type themePick struct {
	label string
	k     tokens
	half  *tokens
}

// themePicker is a choice among themes or palettes: a picture of each with its
// name under it, one radio group. The current one has an Accent ring, which
// comes from the picture chosen before (ringMark), and its name in Text at
// weight 500 (two cues). Returns the group element for .OnChange(...).
func themePicker(sel *ui.Signal[int], label string, picks []themePick) ui.Element {
	seg := ui.SegmentedBase(sel)
	seg.Group.Key("seg:"+label).Label(label).Style(style.Gap(8), style.NoShrink(true))
	ring := newMarkGroup()
	seg.Group.Children(func() {
		for i, pk := range picks {
			idx := i
			on := func() bool { return sel.Get() == idx }
			item := seg.Segment().Group().Label(pk.label).Style(
				style.Direction(style.Vertical), style.Gap(4), style.Align(style.Center),
				style.Radius(RadiusControl), style.NoShrink(true),
				style.When(on, style.ZIndex(1)),
			)
			item.Children(func() {
				card := ui.Row().Style(
					style.Width(thumbW+2*thumbPad), style.Height(thumbH+2*thumbPad),
					style.Padding(thumbPad), style.Radius(RadiusControl),
					style.BorderWidth(1), style.BorderColor(style.Palette.BorderStrong),
					style.GroupHover(style.BorderColor(ldTextSubtle)),
				)
				card.Children(func() {
					// Over the 1px edge, which every picture keeps so that none
					// changes size as it is chosen, and over the pictures it
					// crosses.
					ringMark(ring, idx, on, card)
					ui.Row().Style(style.Grow(1), style.Radius(thumbRadii), style.Overflow(style.Clip)).Children(func() {
						themeThumb(pk.k, true)
						if pk.half != nil {
							themeThumb(*pk.half, false)
						}
					})
				})
				ui.Text(pk.label).Style(
					style.FontSize(sizeSecondary), style.FontWeight(500),
					style.TextColor(style.Palette.TextMuted),
					style.When(on, style.TextColor(style.Palette.Text)),
					style.SingleLine(true),
				)
			})
		}
	})
	return seg.Group
}

// themeThumb is a window in t's colours: a sidebar (with side) and a list
// with one row chosen: ActiveFill, and its checkbox in the palette's Accent.
func themeThumb(t tokens, side bool) {
	bar := func(w float32, col style.Color) {
		ui.Box().Style(style.Width(w), style.Height(3), style.Background(col))
	}
	// MinWidth(0) and Clip: two of them share the picture half and half,
	// whatever their content would take.
	ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Overflow(style.Clip), style.Background(t.Background)).Children(func() {
		if side {
			ui.Column().Style(style.Width(thumbSide), style.NoShrink(true), style.Background(t.Sidebar), style.Padding(6, 4), style.Gap(3)).Children(func() {
				bar(8, t.TextSubtle)
				bar(6, t.BorderStrong)
				bar(7, t.BorderStrong)
			})
		}
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(6, 5), style.Gap(3)).Children(func() {
			bar(14, t.TextMuted)
			ui.Row().Style(style.Height(5), style.Background(t.ActiveFill)).Children(func() {
				ui.Box().Style(style.Width(5), style.Background(t.Accent))
			})
			bar(18, t.BorderStrong)
			bar(11, t.BorderStrong)
		})
	})
}
