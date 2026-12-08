package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The shared controls every view builds from: buttons, labels, banners, wells
// and search boxes. Their colours and radii come from theme.go.

func readStringValue[V ui.StringValue](v V) string {
	switch x := any(v).(type) {
	case string:
		return x
	case func() string:
		return x()
	case ui.Reader[string]:
		return x.Get()
	default:
		return ""
	}
}

// errorBanner is the inline failure strip above a list or a tool body: a
// Danger wash with a Danger hairline, 12px outside, 8/12 inside, an alert icon,
// the message and a Retry button. margin overrides the outside margin (top,
// right, bottom, left) when it has four values.
func errorBanner[M ui.StringValue, D ui.BoolValue](margin []float32, msg M, retryOff D, retry func()) {
	marginAttr := s.Margin(12)
	if len(margin) == 4 {
		marginAttr = s.Margin(margin[0], margin[1], margin[2], margin[3])
	}
	ui.Row().Style(
		marginAttr, s.Padding(8, 12), s.Gap(10), s.Align(s.Center), s.Radius(RadiusControl), s.NoShrink(true),
		s.Background(s.Palette.Danger.Alpha(0.10)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.35)),
	).Children(func() {
		ui.Icon(icons.Get("circle-alert")).Style(s.TextColor(s.Palette.Danger))
		ui.Text(msg).Style(s.Grow(1), s.MinWidth(0), s.TextColor(s.Palette.Text))
		secondaryButton(locales.CommonRetry(), false).Disabled(retryOff).OnClick(retry)
	})
}

// sectionTitle is a 15px region heading.
func sectionTitle[V ui.StringValue](v V) ui.Element {
	return ui.Text(v).Style(s.FontSize(sizeTitle), s.FontWeight(600), s.SingleLine(true))
}

// sectionLabel is a 12px weight-500 source-list group label ("BUCKETS", "TOOLS").
func sectionLabel[V ui.StringValue](v V) ui.Element {
	return ui.Text(v).Style(s.FontSize(sizeSecondary), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
}

// mutedText is 12px secondary text.
func mutedText[V ui.StringValue](v V) ui.Element {
	return ui.Text(v).Style(secondaryText)
}

// subtleText is 12px tertiary text (regions, timestamps, hints).
func subtleText[V ui.StringValue](v V) ui.Element {
	return ui.Text(v).Style(s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }))
}

// loadingLine is a 14px Spinner followed by muted text ("Loading…").
func loadingLine[V ui.StringValue](v V) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Spinner().Style(s.Width(14), s.Height(14))
		mutedText(v)
	})
}

// busySpinner is a spinner of size that stays made while there is nothing to
// wait for: busy unfolds it (Collapse) rather than making it, so that a busy
// mark coming and going makes no node, and folded it paints nothing, so it
// asks for no frame. inset is the room it keeps on either side while shown.
func busySpinner(busy func() bool, size, inset float32) {
	ui.Box().Style(s.Collapse(func() bool { return !busy() })).Children(func() {
		ui.Spinner().Style(s.Width(size), s.Height(size), s.Margin(0, inset, 0, inset))
	})
}

// mono switches an element to the monospace family (keys, ETags, version ids).
func mono(e ui.Element) ui.Element { return e.Style(s.Font("monospace")) }

// noText reports whether v is the empty string: a function or a signal says
// something, as far as a builder can tell before it runs.
func noText[V ui.StringValue](v V) bool {
	s, ok := any(v).(string)
	return ok && s == ""
}

// The buttons below take their label and tooltip as a string, or as a function
// or signal of one (locales.X, a func() string): those are bindings, which
// follow the language in place.

// iconButton is a 24x24 borderless icon button with hover and pressed
// states, for places outside a ui.Toolbar (rows, headers).
func iconButton[L ui.StringValue](icon *ui.SVG, label L) ui.Element {
	return iconButtonOff(icon, label, false)
}

// iconButtonTip is iconButton whose tooltip says more than its name.
func iconButtonTip[L, T ui.StringValue](icon *ui.SVG, label L, tip T) ui.Element {
	return iconButtonFull(icon, label, tip, false)
}

// iconButtonOff is iconButton that can be disabled: 0.4 opacity and no hover.
func iconButtonOff[L ui.StringValue](icon *ui.SVG, label L, disabled bool) ui.Element {
	return iconButtonFull(icon, label, label, disabled)
}

func iconButtonFull[L, T ui.StringValue](icon *ui.SVG, label L, tip T, disabled bool) ui.Element {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Width(24), s.Height(24), s.Radius(RadiusControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent)),
	)
	if disabled {
		b.Disabled(true)
	}
	return b.Children(func() {
		ui.Icon(icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
	})
}

// hairline is a 1px separator in the border color.
func hairline() ui.Element {
	return ui.Box().Style(s.Height(1), s.Background(s.Palette.Border))
}

// vline is a 1px vertical separator of a given height.
func vline(h float32) ui.Element {
	return ui.Box().Style(s.Width(1), s.Height(h), s.Background(s.Palette.Border))
}

// headerAction is a ghost button for the right end of a dialog's title row
// (dialogHeader's extra): a muted 14px icon and a 13px label, 24px high. Its
// negative margins keep the row as high as the title alone (one more at the
// bottom than the top puts its label on the title's baseline), and the one on
// the right puts the label's end on the dialog's content edge, as the
// ghost button's padding would otherwise push it in.
func headerAction(icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase().Key("ha:"+label).Label(label).Style(
		s.Height(24), s.Padding(0, 6), s.Gap(6), s.Radius(RadiusControl),
		s.Align(s.Center), s.AlignSelf(s.Center), s.Margin(-1, -6, -3, 0), s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	return b.Children(func() {
		ui.Icon(icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
		ui.Text(label).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true))
	})
}

// ghostButton is the toolbar-style button: no fill, no border, 28px high,
// a muted 14px icon and a 13px label. icon or label may be empty; a label-
// less button is square. Hover and pressed use the neutral surfaces.
func ghostButton[L, T ui.StringValue](icon *ui.SVG, label L, tip T, disabled bool) ui.Element {
	sizeAttr := s.Padding(0, 8)
	if noText(label) {
		sizeAttr = s.Width(controlH)
	}
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Radius(RadiusControl), s.Height(controlH), s.Gap(6),
		s.Align(s.Center), s.Justify(s.Center), sizeAttr,
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent)),
	)
	if disabled {
		b.Disabled(true)
	}
	return b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
		}
		if !noText(label) {
			ui.Text(label).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true))
		}
	})
}

// linkButton is a ghostButton that opens a page: a Lucide icon for what the
// page is, then the text. The icon sits 1px lower than a toolbar icon would:
// its box centres on the text's line box (a 2px top margin moves it 1px),
// and the line box's descender room puts the glyphs' middle a pixel lower.
// quiet draws a secondary link: 12px muted text and a 12px icon.
func linkButton(icon *ui.SVG, label, tip string, quiet bool) ui.Element {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Radius(RadiusControl), s.Height(controlH), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	return b.Children(func() {
		iconSize, textSize, col := float32(14), float32(sizeBody), s.Palette.Text
		if quiet {
			iconSize, textSize, col = 12, sizeSecondary, s.Palette.TextMuted
		}
		ui.Icon(icon).Style(s.FontSize(iconSize), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.Margin(2, 0, 0, 0))
		ui.Text(label).Style(s.FontSize(textSize), s.TextColor(col), s.SingleLine(true))
	})
}

// toggleIconButton is an icon-only panel toggle: ActiveFill, 1px BorderStrong
// outline (second cue), and a Text icon while on; a muted icon otherwise.
func toggleIconButton[L, T ui.StringValue, B s.BoolValue](icon *ui.SVG, label L, tip T, on B) ui.Element {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Checked(on).Style(
		s.Width(controlH), s.Height(controlH), s.Radius(RadiusControl),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Checked(s.Background(ldActiveFill), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong)),
	)
	return b.Children(func() {
		ui.Icon(icon).Style(
			s.FontSize(14), s.TextColor(s.Palette.TextMuted),
			s.When(on, s.TextColor(s.Palette.Text)),
		)
	})
}

// buttonShell is the shared 28px, radius 6 frame of the outlined and solid
// buttons.
func buttonShell(label string, disabled bool) ui.Element {
	b := ui.ButtonBase().Label(label).Style(
		s.Height(controlH), s.Padding(0, 12), s.Radius(RadiusControl),
		s.Align(s.Center), s.Justify(s.Center),
	)
	if disabled {
		b.Disabled(true)
	}
	return b
}

func buttonLabel(label string, col s.Color) {
	ui.Text(label).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(col), s.SingleLine(true))
}

// secondaryButton is the outlined button: Surface fill, BorderStrong outline.
func secondaryButton(label string, disabled bool) ui.Element {
	return buttonShell(label, disabled).Style(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Palette.Surface)),
	).Children(func() { buttonLabel(label, s.Palette.Text) })
}

// primaryButton is the solid Accent button.
func primaryButton(label string, disabled bool) ui.Element {
	return buttonShell(label, disabled).Style(
		s.Background(s.Palette.Accent),
		s.Hover(s.Background(s.Palette.AccentHover)),
		s.Pressed(s.Background(s.Palette.AccentPressed)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Palette.Accent)),
	).Children(func() { buttonLabel(label, s.Palette.AccentText) })
}

// dangerButton is the solid Danger button for destructive confirmations.
func dangerButton(label string, disabled bool) ui.Element {
	return buttonShell(label, disabled).Style(
		s.Background(s.Palette.Danger),
		s.Hover(s.Background(s.Palette.Danger.Alpha(0.9))),
		s.Pressed(s.Background(s.Palette.Danger.Alpha(0.8))),
		s.Disabled(s.Opacity(0.4), s.Background(s.Palette.Danger)),
	).Children(func() { buttonLabel(label, ldDangerText) })
}

// dangerOutlineButton is the outlined button of a destructive action that
// opens a confirmation: Danger text and outline on Surface. It is not a solid
// button, so it can sit beside the page's one solid button.
func dangerOutlineButton(label string, disabled bool) ui.Element {
	return buttonShell(label, disabled).Style(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Danger),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Palette.Surface)),
	).Children(func() { buttonLabel(label, s.Palette.Danger) })
}

// currentFill is an alias for rowMark: the ActiveFill behind the current row
// of a list (sidebar, section rail).
func currentFill(g *markGroup, id any, active func() bool, row ui.Element) {
	rowMark(g, id, active, row)
}

// well styles el as a block of read-only content set into a surface (a list
// of keys, a URL): the surface's own fill and a 1px Border outline
// at RadiusControl. It never takes the Sidebar fill: a second neutral inside a
// card splits it into two tones.
func well(el ui.Element) ui.Element {
	return el.Style(s.Radius(RadiusControl), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
}

// searchBox is a 28px text field: Surface fill, BorderStrong outline (Focus
// when the text has the keyboard), a leading icon and an inline clear
// button. If ref is non-nil it captures the input element.
func searchBox[L, P ui.StringValue](value *ui.Signal[string], ref *ui.Element, label L, placeholder P, width float32, icon *ui.SVG, clearIcon *ui.SVG) *ui.TextInputElement {
	return searchBoxFit(value, ref, label, placeholder, width, false, icon, clearIcon)
}

// searchBoxFit is searchBox that can keep its width: with fixed, the box does
// not give way to its neighbours (the filter someone just asked for).
func searchBoxFit[L, P ui.StringValue](value *ui.Signal[string], ref *ui.Element, label L, placeholder P, width float32, fixed bool, icon *ui.SVG, clearIcon *ui.SVG) *ui.TextInputElement {
	row := ui.Row().Style(
		s.Height(controlH), s.Padding(0, 4, 0, 8), s.Gap(6), s.Radius(RadiusControl), s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.FocusWithin(s.BorderColor(s.Palette.Focus)),
	)
	switch {
	case width > 0 && fixed:
		row.Style(s.Width(width), s.NoShrink(true))
	case width > 0:
		// A preferred width that gives way in a narrow window.
		row.Style(s.Basis(width), s.Shrink(1), s.MinWidth(min(width, 120)))
	}
	var in *ui.TextInputElement
	row.Children(func() {
		ui.Icon(icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
		in = ui.TextInputBase(value).Placeholder(placeholder)
		if ref != nil {
			in.Ref(ref)
		}
		in.Label(label).Style(s.FontSize(sizeBody), s.Grow(1), s.MinWidth(0))
		ui.Show(func() bool { return value.Get() != "" }, func() {
			iconButton(clearIcon, locales.ThemeClear).Style(s.Width(20), s.Height(20)).OnClick(func() {
				value.Set("")
				in.SetChanged()
			})
		})
	})
	return in
}

// tipIfCut gives el the tooltip tip only while el.Truncated() reports true:
// a name that fits needs no tip repeating it.
func tipIfCut[V ui.StringValue](el ui.Element, tip V) ui.Element {
	cut := el.Truncated()
	return el.Tooltip(func() string {
		if !cut.Get() {
			return ""
		}
		return readStringValue(tip)
	})
}

// ringInside draws el's focus ring inside its edge. A ring outside is cut
// where the element touches its neighbours or the edge of what clips it: a row
// of a list, a tab in its strip, a table's header cell, the account button.
func ringInside(el ui.Element) ui.Element { return el.FocusRingOffset(-2) }
