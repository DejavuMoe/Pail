package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Overlays: everything that floats above the
// window shares one surface style (overlayPanel) and, when it lists choices,
// one row (listRow). The dialogs, the command palette, the select popup, the
// toasts and the in-window menus (ctxmenu.go) all go through here, so a radius,
// a shadow or a highlight is decided in one place.

// overlayKind is the kind of surface overlayPanel draws.
type overlayKind int

const (
	// overlayDialog is a modal card: dialogs and the command palette. Radius 10.
	overlayDialog overlayKind = iota
	// overlayPopover is a panel anchored to an element: the select popup and
	// menus. Radius 8.
	overlayPopover
	// overlayTip is the inverse chip of a toast. Radius 8.
	overlayTip
)

// Shadow geometry (x, y, blur, spread). The colour is a token
// (tokens.ShadowPopover, tokens.ShadowDialog); the dark theme has none.
const (
	shadowPopoverY, shadowPopoverBlur = 8, 24
	shadowDialogY, shadowDialogBlur   = 12, 32
)

// overlayPanel styles panel as an overlay surface of the given kind and
// returns it: fill, radius, and the edge. In the light theme the edge is a
// soft shadow (ShadowPopover or ShadowDialog); in the dark theme, where a
// shadow cannot be seen, it is a 1px BorderStrong outline (the shadow token is
// transparent there). The edge is neutral in both and never the Focus colour:
// a panel that takes the keyboard (a menu, a dialog) turns its focus ring off.
// Callers add their own size and padding.
//
// A toast (overlayTip) is filled with Inverse in both themes, which already
// stands out from the window, so it gets no outline in the dark theme.
func overlayPanel(panel ui.Element, kind overlayKind) ui.Element {
	radius := float32(RadiusPopover)
	y, blr := float32(shadowPopoverY), float32(shadowPopoverBlur)
	if kind == overlayDialog {
		radius, y, blr = RadiusDialog, shadowDialogY, shadowDialogBlur
	}
	base := []s.Attr{s.Radius(radius)}
	if kind == overlayTip {
		base = append(base, s.Background(s.Palette.Inverse), s.TextColor(s.Palette.InverseText))
	} else {
		base = append(base, s.Background(s.Palette.Surface))
	}
	readTok := tokensReader()
	panel.Style(base...).Style(s.Dynamic(func() s.Attr {
		k := readTok()
		sh := k.ShadowPopover
		if kind == overlayDialog {
			sh = k.ShadowDialog
		}
		if sh.A > 0 {
			return s.Of(
				s.Shadow(s.BoxShadow{X: 0, Y: y, Blur: blr, Spread: 0, Color: sh}),
				s.BorderWidth(0),
			)
		}
		if kind != overlayTip {
			return s.Of(
				s.Shadow(s.BoxShadow{}),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.BorderStrong),
			)
		}
		return s.Of(s.Shadow(s.BoxShadow{}), s.BorderWidth(0))
	}))
	return panel
}

// listRowH is the height of a row of a list overlay.
const listRowH = 28

// rowSpec is what a listRow shows. Only Label is required.
type rowSpec struct {
	Icon      *ui.SVG // 14px, TextMuted; nil leaves none
	IconSlot  bool    // reserve the icon's room when Icon is nil, so labels of a list line up
	Label     string  // 13px Text
	Secondary string  // 12px TextMuted after the label (a group, a region)
	Shortcut  string  // "Ctrl+Shift+P" or "⌘⇧P": 12px text, TextSubtle (TextMuted on the cursor row)
	Checked   bool    // the current value: an Accent check
	CheckedFn func() bool
	Disabled  bool // opacity 0.4, no hover, not clickable
	// Highlighted is the cursor: the row the keyboard is on or the pointer is
	// over, one look for both (ActiveFill, a step deeper than a hover, so the
	// keyboard's cursor is easy to find), as native menus do. It is not the
	// current value (Checked) and does not use Selection.
	Highlighted    bool
	HighlightedFn  func() bool
	FocusHighlight bool // highlight while row has Focused state (e.g. SelectBase.Item)
	Submenu        bool // a trailing chevron: activating the row opens a submenu
	Danger         bool // a destructive action: icon and label in Danger
}

// listRow styles row as a list row and fills it. row is an element the caller
// made, with its own key and behaviour: a ui.ButtonBase for a command or menu
// item, or sel.Item(value) for a select option. The row is 28px high with 8px
// side padding, radius RadiusRow (concentric with a popover), and from left to
// right shows the icon, the label, the secondary text, the shortcut, the check
// and the submenu chevron.
func listRow(row ui.Element, spec rowSpec) ui.Element {
	attrs := []s.Attr{
		s.Height(listRowH), s.Padding(0, 8), s.Gap(8), s.Radius(RadiusRow),
		s.Align(s.Center), s.NoShrink(true),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent)),
	}
	switch {
	case spec.FocusHighlight:
		attrs = append(attrs, s.Focused(s.Background(ldActiveFill)))
	case spec.HighlightedFn != nil:
		attrs = append(attrs, s.When(spec.HighlightedFn, s.Background(ldActiveFill)))
	case spec.Highlighted:
		attrs = append(attrs, s.Background(ldActiveFill))
	}
	row.Style(attrs...)
	if spec.Disabled {
		row.Disabled(true)
	}
	if spec.Shortcut != "" {
		row.Description(spec.Shortcut)
	}
	return row.Children(func() {
		iconCol, ink := s.Palette.TextMuted, s.Palette.Text
		if spec.Danger {
			iconCol, ink = s.Palette.Danger, s.Palette.Danger
		}
		switch {
		case spec.Icon != nil:
			ui.Icon(spec.Icon).Style(s.FontSize(14), s.TextColor(iconCol), s.NoShrink(true))
		case spec.IconSlot:
			ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true))
		}
		ui.Text(spec.Label).Style(s.FontSize(sizeBody), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if spec.Secondary != "" {
			mutedText(spec.Secondary).Style(shrinkLine)
		}
		if spec.Shortcut != "" {
			scAttrs := []s.Attr{s.FontSize(sizeSecondary), s.SingleLine(true), s.NoShrink(true), s.FontFeatures("tnum")}
			switch {
			case spec.HighlightedFn != nil:
				// TextSubtle on ActiveFill falls under its 3.5:1 floor, so the cursor row uses TextMuted.
				scAttrs = append(scAttrs, s.TextColor(ldTextSubtle), s.When(spec.HighlightedFn, s.TextColor(s.Palette.TextMuted)))
			case spec.Highlighted:
				scAttrs = append(scAttrs, s.TextColor(s.Palette.TextMuted))
			default:
				scAttrs = append(scAttrs, s.TextColor(ldTextSubtle))
			}
			ui.Text(spec.Shortcut).Style(scAttrs...)
		}
		if spec.CheckedFn != nil {
			ui.Show(spec.CheckedFn, func() {
				ui.Icon(icons.Get("check")).Style(s.FontSize(14), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			})
		} else if spec.Checked {
			ui.Icon(icons.Get("check")).Style(s.FontSize(14), s.TextColor(s.Palette.Accent), s.NoShrink(true))
		}
		if spec.Submenu {
			ui.Icon(icons.Get("chevron-right")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		}
	})
}

// keycap is a key to press, drawn as a key (the Esc of the command palette's
// search box): 12px TextSubtle in a 20px-high box with a 1px outline and
// radius 4. Shortcuts in menus are plain text (listRow).
func keycap[L ui.StringValue](label L) ui.Element {
	return ui.Row().Style(
		s.Height(20), s.MinWidth(20), s.Padding(0, 4), s.Radius(RadiusKeycap),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true))
	})
}

// listSeparator is the 1px Border line between groups of rows, with 4px above
// and below.
func listSeparator() ui.Element {
	return ui.Box().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(4, 0), s.NoShrink(true))
}

// toastViewport installs Pail's custom toast viewport in place of mygo's:
// an overlayTip chip at the bottom centre, 13px text, an optional action. It
// keeps mygo's timing, pausing and stacking (the newest three). Call it once
// in the view.
//
// Tooltips are not drawn here: they are mygo's own (Element.Tooltip), with its
// delay, place, radius and shadow, in the theme's Inverse colours (theme.go).
func toastViewport() {
	c := ui.Current()
	winSize := c.Size()
	readTheme := themeReader()
	ui.ToastViewportBase(func(viewport ui.Element) {
		viewport.Style(
			s.Margin(s.AutoMargin, s.AutoMargin, statusBarH+8, s.AutoMargin),
			s.Align(s.Center), s.Gap(8),
		)
	}, func(t ui.ToastParts) {
		// ToastViewportBase mounts in its own top-level layer outside themedRoot's
		// ui.Themed wrapper, and labels t.Root with t.Title. Put Pail's themed
		// chip inside t.Root and clear t.Root's duplicate label so Find(t.Title)
		// locates the text inside the padded chip while RoleStatus keeps its text.
		t.Root.Label("")
		fadeIn(t.Root) // where it rests; it goes at once
		chip := ui.Themed(readTheme).Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(16), s.Padding(8, 16),
			s.MaxWidth(func() float32 { return max(240, winSize.Get().Width-48) }),
		)
		overlayPanel(chip, overlayTip)
		chip.Children(func() {
			if t.Description == "" {
				ui.Text(t.Title).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.InverseText), s.Shrink(1), s.MinWidth(0))
			} else {
				ui.Column().Style(s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(t.Title).Style(s.FontSize(sizeBody), s.FontWeight(600), s.TextColor(s.Palette.InverseText))
					ui.Text(t.Description).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.InverseText.Alpha(0.75)))
				})
			}
			if t.Action == "" {
				return
			}
			t.ActionButton().Style(
				s.Height(24), s.Padding(0, 8), s.Radius(RadiusControl),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Margin(0, -8, 0, 0),
				s.Hover(s.Background(s.Palette.InverseText.Alpha(0.14))),
			).Children(func() {
				ui.Text(t.Action).Style(s.FontSize(sizeBody), s.FontWeight(600), s.TextColor(s.Palette.InverseText), s.SingleLine(true))
			})
		})
	})
}
