package main

import (
	"slices"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/egoist/mygo/ui"
)

// Form controls shared by the account dialog and the settings view. They all
// follow DESIGN.md: 28px high, Surface fill, BorderStrong outline, Focus ring,
// Danger outline when invalid.

// fieldLabel is the 12px subtle caption above a control.
func fieldLabel(c *ui.Context, s string) ui.Element {
	// Labels are essential text: TextMuted (5.6:1), weight 500, so a field's
	// label never reads like its placeholder.
	// The tooltip shows the whole caption when a narrow column cuts it.
	return tipIfCut(ui.Text(c, s).FontSize(sizeSecondary).FontWeight(500).TextColor(tk(c).TextMuted).SingleLine(), s)
}

// inputOpts tune inputBox.
type inputOpts struct {
	password bool
	mono     bool
	invalid  bool
	focus    bool // take the keyboard when it appears
	width    float32
	disabled bool
	suffix   string // a unit after the text, inside the box ("MiB")
}

// inputBox is a 28px single-line text field. It returns the input element for
// Changed / Submitted.
func inputBox(c *ui.Context, value *string, label, placeholder string, o inputOpts) ui.Element {
	k := tk(c)
	row := ui.Row(c.Key("box:"+label)).Height(28).Padding(0, 8).Radius(RadiusControl).AlignItems(ui.Center).Background(k.Surface)
	if o.width > 0 {
		row.Width(o.width).Shrink(0)
	}
	switch {
	case o.invalid:
		row.Border(1, k.Danger)
	case row.FocusWithin():
		row.Border(1, k.Focus)
	default:
		row.Border(1, k.BorderStrong)
	}
	if o.disabled {
		row.Opacity(0.5)
	}
	var in ui.Element
	row.Children(func() {
		in = ui.TextInputBase(c.Key("in:"+label), value).Placeholder(placeholder).Label(label).FontSize(sizeBody).Grow(1).MinWidth(0)
		if o.password {
			in.Password()
		}
		if o.mono {
			mono(in)
		}
		if o.focus {
			in.AutoFocus()
		}
		if o.disabled {
			in.Disabled(true)
		}
		if o.suffix != "" {
			ui.Text(c, o.suffix).FontSize(sizeSecondary).TextColor(k.TextSubtle).SingleLine().Shrink(0).MarginStart(6)
		}
	})
	return in
}

// formField is a labeled control with an optional error line under it.
func formField(c *ui.Context, label, err string, control func()) {
	ui.Column(c.Key("field:" + label)).Gap(4).Children(func() {
		fieldLabel(c, label)
		control()
		if err != "" {
			ui.Text(c, err).FontSize(sizeSecondary).TextColor(tk(c).Danger)
		}
	})
}

// segmented is a two-to-four way choice. It returns true on a new choice.
func segmented(c *ui.Context, sel *int, label string, labels ...string) bool {
	return segmentedOff(c, sel, label, nil, labels...)
}

// The segmented track is as high as the inputs and selects beside it
// (controlH, RadiusControl). Its 1px hairline and 2px padding sit inside that
// height, so a segment is controlH - 2*(border + padding) high, and its radius
// is the track's less that inset: the two corners are concentric.
const (
	segBorder    = 1
	segPad       = 2
	segmentH     = controlH - 2*(segBorder+segPad)
	segmentRadii = RadiusControl - segBorder - segPad
)

// segmentedOff is segmented with some segments switched off (dimmed, not
// choosable); off may be shorter than labels.
//
// The track is a recessed Track well, its border in its own colour so that the
// control has one outline, not two; the current segment is lifted out of it
// and looks like the outlined button it is: Raised fill, BorderStrong outline,
// Text at weight 600. Fill alone would differ by about 1.2:1, so the outline
// and the weight carry the state (DESIGN.md "States").
func segmentedOff(c *ui.Context, sel *int, label string, off []bool, labels ...string) bool {
	k := tk(c)
	seg := ui.SegmentedBase(c.Key("seg:"+label), sel, len(labels))
	seg.Track.Height(controlH).Padding(segPad).Gap(segPad).Radius(RadiusControl).Background(k.Track).Border(segBorder, k.Track).Label(label).Shrink(0)
	thumb := markOf(seg.Track)
	seg.Track.Children(func() {
		for i, l := range labels {
			disabled := i < len(off) && off[i]
			segmentFace(c, thumb, seg.Segment(i), l, i == *sel, disabled)
		}
	})
	return seg.Track.Changed()
}

// labelWidth estimates the width of a 13px label at weight 600: Latin letters
// about 8.2px, wide (CJK, kana, full-width) characters about 14px.
func labelWidth(s string) float32 {
	var w float32
	for _, r := range s {
		if r >= 0x2E80 {
			w += 14
		} else {
			w += 8.2
		}
	}
	return w
}

// segmentFace styles one segment: see segmentedOff for the look. The raised
// thumb of the chosen one is its first child, and comes from the segment that
// was chosen before (arrive); g is the control's mark.
func segmentFace(c *ui.Context, g *markState, s ui.Element, label string, on, disabled bool) {
	k := tk(c)
	s.Grow(1).Shrink(0).Height(segmentH).Padding(0, 14).Radius(segmentRadii).Center().Label(label).Disabled(disabled).
		MinWidth(labelWidth(label) + 34) // never ellipsize a short label
	w, col := 500, k.TextMuted
	switch {
	case disabled:
		s.Opacity(0.4)
		on = false
	case on:
		w, col = 500, k.Text
	case s.Hovered():
		s.Background(k.SurfaceHover)
		col = k.Text
	}
	s.Children(func() {
		if on {
			// The segment goes under its neighbours and the thumb under the
			// segment's label: it passes under every label it crosses.
			s.ZIndex(-1)
			arrive(c, g, label, s, func(thumb ui.Element) {
				thumb.ZIndex(-1).Radius(segmentRadii).Background(k.Raised).Border(1, k.BorderStrong)
			})
		}
		ui.Text(c, label).FontSize(sizeBody).FontWeight(w).TextColor(col).SingleLine()
	})
}

// segmentedAction is the look of segmented for a choice that starts something
// (a dialog, a move) instead of recording a value. cur is the segment that is
// really in effect; it is shown every frame and never changed here. It returns
// the segment the user activated, if it is not cur.
//
// It is built from plain buttons, not from a radio group, on purpose: a radio
// group "selects" every segment the focus moves to, so an arrow key (or a
// stale Changed report from the throwaway local that such a control edits)
// would start the action without anyone having asked for it. Here only a
// click, Enter or Space on a segment does.
func segmentedAction(c *ui.Context, cur int, label string, labels ...string) (int, bool) {
	k := tk(c)
	chosen := -1
	track := ui.Row(c.Key("segact:"+label)).Height(controlH).Padding(segPad).Gap(segPad).Radius(RadiusControl).Background(k.Track).Border(segBorder, k.Track).Label(label).Shrink(0)
	thumb := markOf(track)
	track.Children(func() {
		for i, l := range labels {
			s := ui.ButtonBase(c.Key("segact:" + label + ":" + l))
			segmentFace(c, thumb, s, l, i == cur, false)
			if s.Clicked() && i != cur {
				chosen = i
			}
		}
	})
	return chosen, chosen >= 0
}

// choice is one option of selectBox.
type choice struct{ Value, Label string }

// choiceDetail is a selectBox option with optional secondary text (such as a
// profile's authentication method and region).
type choiceDetail struct{ Value, Label, Secondary string }

// plainChoices offers names as they are; keep, when set and not among them (a
// value saved earlier), is added at the end so the box can still show it.
func plainChoices(names []string, keep string) []choice {
	opts := make([]choice, 0, len(names)+1)
	for _, n := range names {
		opts = append(opts, choice{n, n})
	}
	if keep != "" && !slices.Contains(names, keep) {
		opts = append(opts, choice{keep, keep})
	}
	return opts
}

// selectBox is a drop-down styled like an input. It returns true on a new
// choice.
func selectBox(c *ui.Context, label string, value *string, opts []choice, width float32) bool {
	detailed := make([]choiceDetail, len(opts))
	for i, o := range opts {
		detailed[i] = choiceDetail{Value: o.Value, Label: o.Label}
	}
	return selectBoxDetail(c, label, value, detailed, "", width)
}

// selectBoxDetail is selectBox with per-option secondary text and an optional
// placeholder when *value is empty and matches no option.
func selectBoxDetail(c *ui.Context, label string, value *string, opts []choiceDetail, placeholder string, width float32) bool {
	k := tk(c)
	sel := ui.SelectBase(c.Key("sel:"+label), value)
	shown, matched := *value, false
	for _, o := range opts {
		if o.Value == *value {
			shown, matched = o.Label, true
			break
		}
	}
	ink := k.Text
	if !matched && shown == "" && placeholder != "" {
		shown, ink = placeholder, k.TextSubtle
	}
	sel.Trigger.Height(28).Padding(0, 8).Gap(6).Radius(RadiusControl).AlignItems(ui.Center).Background(k.Surface).Label(label)
	if width > 0 {
		sel.Trigger.Width(width).Shrink(0)
	}
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(k.SurfaceHover)
	}
	if sel.Trigger.FocusWithin() {
		sel.Trigger.Border(1, k.Focus)
	} else {
		sel.Trigger.Border(1, k.BorderStrong)
	}
	sel.Trigger.Children(func() {
		ui.Text(c, shown).FontSize(sizeBody).TextColor(ink).SingleLine().Grow(1).MinWidth(0)
		ui.Icon(c, icons.Get("chevron-down")).FontSize(14).TextColor(k.TextMuted)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Margin(4, 0, 0, 0).Padding(popoverPad)
		overlayPanel(c, panel, overlayPopover)
		fadeIn(c, panel)
		for _, o := range opts {
			// The row under the pointer or the arrows is highlighted (ActiveFill);
			// the current option is a different cue: an Accent check.
			item := sel.Item(o.Value)
			listRow(c, item, rowSpec{Label: o.Label, Secondary: o.Secondary, Checked: o.Value == *value, Highlighted: item.Highlighted()})
		}
	})
	return sel.Trigger.Changed()
}

// switchRow is a label with a switch at the right.
func switchRow(c *ui.Context, label string, on *bool) bool {
	k := tk(c)
	var changed bool
	ui.Row(c.Key("switch:" + label)).Height(28).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Text(c, label).FontSize(sizeBody).TextColor(k.Text).Grow(1).SingleLine()
		changed = switchControl(c, on, label).Changed()
	})
	return changed
}

// emptyBlock is a centered empty state: 32px icon, 13px title, 12px subtitle.
func emptyBlock(c *ui.Context, icon, title, sub string, height float32) {
	col := ui.Column(c).Center().Gap(4)
	if height > 0 {
		col.Height(height)
	} else {
		col.Grow(1)
	}
	col.Children(func() { emptyLines(c, icon, title, sub) })
}

// emptyLines is the content of an empty state: icon, title, subtitle.
func emptyLines(c *ui.Context, icon, title, sub string) {
	k := tk(c)
	ui.Icon(c, icons.Get(icon)).FontSize(32).TextColor(k.TextSubtle).MarginY(4)
	ui.Text(c, title).FontSize(sizeBody).FontWeight(500).TextColor(k.Text)
	if sub != "" {
		ui.Text(c, sub).FontSize(sizeSecondary).TextColor(k.TextMuted).TextAlign(ui.Center)
	}
}

// emptyAction is the one empty state of a list-and-detail tool whose list has
// no items yet: centred over the whole body (the list pane and the detail pane
// together), with a primary button that creates the first item: it is the
// one thing to do there. A tool shows
// it instead of the split, so there is no list header and no second empty
// state beside it.
func emptyAction(c *ui.Context, icon, title, sub, action string, create func()) {
	ui.Column(c.Key("empty-action")).Grow(1).MinHeight(0).Center().Gap(4).Children(func() {
		emptyLines(c, icon, title, sub)
		if primaryButton(c, action, false).Margin(12, 0, 0, 0).Clicked() {
			create()
		}
	})
}
