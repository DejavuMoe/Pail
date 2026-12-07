package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The "?" help icon: a 14px circle-help icon at the
// right of a label that is not self-explanatory. TextSubtle at rest, TextMuted
// on hover and keyboard focus; the tooltip shows on hover and on keyboard
// focus, and the help text is the control's accessible label, so a screen
// reader reads it when the icon is reached.

const (
	helpIconSize = 14
	helpHitSize  = 20 // the clickable box around the icon
)

// helpIcon is the "?" for text (1–2 sentences, already localized). It is a
// focusable button without an action: Tab reaches it and shows the tip.
func helpIcon(text string) ui.Element {
	b := ui.ButtonBase().Label(text).Tooltip(text).Group().Style(
		s.Width(helpHitSize), s.Height(helpHitSize), s.Radius(helpHitSize/2),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Cursor(s.CursorDefault),
	)
	return b.Children(func() {
		ui.Icon(icons.Get("circle-help")).Style(
			s.FontSize(helpIconSize),
			s.TextColor(ldTextSubtle),
			s.GroupHover(s.TextColor(s.Palette.TextMuted)),
			s.GroupFocusWithin(s.TextColor(s.Palette.TextMuted)),
		)
	})
}

// labelHelp is a caption followed by its "?"; label draws the caption and
// help is the tip ("" draws the caption alone).
func labelHelp(help string, label func() ui.Element) {
	if help == "" {
		label()
		return
	}
	ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		label()
		helpIcon(help)
	})
}

// fieldLabelHelp is fieldLabel with a "?" when help is not empty.
func fieldLabelHelp(label, help string) {
	labelHelp(help, func() ui.Element { return fieldLabel(label) })
}

// formFieldHelp is formField with a "?" next to the label.
func formFieldHelp[E ui.StringValue](label, help string, err E, control func()) {
	ui.Column().Key("field:" + label).Style(s.Gap(4)).Children(func() {
		fieldLabelHelp(label, help)
		control()
		if str, ok := any(err).(string); ok {
			if str != "" {
				ui.Text(str).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			}
		} else {
			ui.Show(func() bool { return readStringValue(err) != "" }, func() {
				ui.Text(err).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			})
		}
	})
}

// switchRowHelp is switchRow with a "?" after the label.
func switchRowHelp(label, help string, on *ui.Signal[bool]) ui.Element {
	var sw ui.Element
	ui.Row().Key("switch:"+label).Style(s.Height(28), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(label).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			if help != "" {
				helpIcon(help)
			}
		})
		sw = switchControl(on, label)
	})
	return sw
}

// checkboxRowHelp is a checkbox with a "?" after its label.
func checkboxRowHelp(checked *ui.Signal[bool], label, help string) ui.Element {
	var cb ui.Element
	ui.Row().Key("cbh:"+label).Style(s.Gap(2), s.Align(s.Center)).Children(func() {
		cb = checkboxControl(checked, label)
		if help != "" {
			helpIcon(help)
		}
	})
	return cb
}
