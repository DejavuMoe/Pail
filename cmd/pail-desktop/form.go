package main

import (
	"slices"
	"strconv"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Form controls shared by the account dialog and the settings view. They all
// are 28px high, Surface fill, BorderStrong outline, Focus ring,
// Danger outline when invalid.

// fieldLabel is the 12px subtle caption above a control.
func fieldLabel[V ui.StringValue](v V) ui.Element {
	// Labels are essential text: TextMuted (5.6:1), weight 500, so a field's
	// label never reads like its placeholder.
	// The tooltip shows the whole caption when a narrow column cuts it.
	return tipIfCut(ui.Text(v).Style(s.FontSize(sizeSecondary), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)), v)
}

// inputOpts tune inputBox and textAreaBox.
type inputOpts struct {
	password   bool
	mono       bool
	invalid    bool
	invalidFn  func() bool // optional reactive invalid state
	focus      bool        // take the keyboard when it appears
	width      float32
	disabled   bool
	disabledFn func() bool // optional reactive disabled state
	suffix     string      // a unit after the text, inside the box ("MiB")
}

// inputBox is a 28px single-line text field. It returns the *ui.TextInputElement
// so callers can attach .OnChange, .OnSubmit, .OnShortcut, etc.
func inputBox(value *ui.Signal[string], label, placeholder string, o inputOpts) *ui.TextInputElement {
	row := ui.Row().Key("box:"+label).Style(
		s.Height(controlH), s.Padding(0, 8), s.Radius(RadiusControl), s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.FocusWithin(s.BorderColor(s.Palette.Focus)),
		s.Invalid(s.BorderColor(s.Palette.Danger)),
		s.Disabled(s.Opacity(0.5)),
	)
	if o.width > 0 {
		row.Style(s.Width(o.width), s.NoShrink(true))
	}
	if o.invalidFn != nil {
		row.Invalid(o.invalidFn)
	} else if o.invalid {
		row.Invalid(true)
	}
	if o.disabledFn != nil {
		row.Disabled(o.disabledFn)
	} else if o.disabled {
		row.Disabled(true)
	}
	var in *ui.TextInputElement
	row.Children(func() {
		in = ui.TextInputBase(value).Placeholder(placeholder)
		if o.password {
			in.Password(true)
		}
		if o.focus {
			in.AutoFocus()
		}
		if o.disabledFn != nil {
			in.Disabled(o.disabledFn).DimDisabled(false)
		} else if o.disabled {
			in.Disabled(true).DimDisabled(false)
		}
		in.Key("in:"+label).Label(label).Style(s.FontSize(sizeBody), s.Grow(1), s.MinWidth(0))
		if o.mono {
			mono(in.Element)
		}
		if o.suffix != "" {
			ui.Text(o.suffix).Style(s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true), s.NoShrink(true), s.MarginStart(6))
		}
	})
	return in
}

// formField is a labeled control with an optional error line under it.
func formField[E ui.StringValue](label string, err E, control func()) {
	ui.Column().Key("field:" + label).Style(s.Gap(4)).Children(func() {
		fieldLabel(label)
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

// segmented is a two-to-four way choice. Returns the segmented group element
// so callers can attach .OnChange(...) or watch sel. Each label is a function
// saying it in the language shown now (a locales function, or lit): the
// segments say it again in place as the language changes.
func segmented(sel *ui.Signal[int], label string, labels ...func() string) ui.Element {
	return segmentedOff(sel, label, nil, labels...)
}

// The segmented track is as high as the inputs and selects beside it
// (controlH, RadiusControl). Its 3px padding sits inside that height, so a
// segment is controlH - 2*padding high, and its radius is the track's less
// that inset: the two corners are concentric. Between two segments stands a
// 1px hairline segDividerH high.
const (
	segPad       = 3
	segmentH     = controlH - 2*segPad
	segmentRadii = RadiusControl - segPad
	segDividerH  = 12
)

// segTrack is the look of a segmented control's track: a recessed Track well
// with no outline of its own.
func segTrack() s.Attr {
	return s.Of(
		s.Height(controlH), s.Padding(segPad), s.Radius(RadiusControl),
		bgTok(func(k tokens) s.Color { return k.Track }),
		s.NoShrink(true),
	)
}

// segmentedOff is segmented with some segments switched off (dimmed, not
// choosable); off may be shorter than labels.
//
// The track is a recessed Track well; the current segment is lifted out of it
// on a soft shadow (raisedShadow): Raised fill, Text at weight 500, where the
// others are TextMuted at 400. Fill alone would differ by about 1.2:1, so the
// shadow and the text carry the state. A hairline parts two segments neither
// of which is chosen.
func segmentedOff(sel *ui.Signal[int], label string, off []bool, labels ...func() string) ui.Element {
	seg := ui.SegmentedBase(sel)
	seg.Group.Key("seg:" + label).Label(label).Style(segTrack())
	thumb := newMarkGroup()
	width := segWidth(labels)
	seg.Group.Children(func() {
		actives := make([]func() bool, len(labels))
		for i, l := range labels {
			idx := i
			disabled := idx < len(off) && off[idx]
			actives[idx] = func() bool { return !disabled && sel.Get() == idx }
			if idx > 0 {
				segDivider(actives[idx-1], actives[idx])
			}
			segmentFace(thumb, seg.Segment(), l, width, idx, actives[idx], disabled)
		}
	})
	return seg.Group
}

// segDivider is the hairline between two segments, shown while neither of
// them is the chosen one: beside the thumb, its lift parts them already.
func segDivider(left, right func() bool) {
	ui.Box().PassThrough(true).Style(
		s.Width(1), s.Height(segDividerH), s.NoShrink(true), s.AlignSelf(s.Center),
		s.Background(s.Palette.BorderStrong),
		s.When(func() bool { return left() || right() }, s.Opacity(0)),
	)
}

// labelWidth estimates the width of a 13px label at weight 600: Latin letters
// about 8.2px, wide (CJK, kana, full-width) characters about 14px.
func labelWidth(text string) float32 {
	var w float32
	for _, r := range text {
		if r >= 0x2E80 {
			w += 14
		} else {
			w += 8.2
		}
	}
	return w
}

// segWidth is the width of each segment of a track: that of its widest label,
// so that the segments are alike also where the track is only as wide as they
// need, and no label is ever cut.
func segWidth(labels []func() string) func() float32 {
	return func() float32 {
		var w float32
		for _, l := range labels {
			w = max(w, labelWidth(l()))
		}
		return w + 34
	}
}

// segmentFace styles one segment, width wide (segWidth) or as wide as its
// share of a track set wider: see segmentedOff for the look. The raised
// thumb of the chosen one is its first child, and comes from the segment that
// was chosen before (arrive); g is the control's mark.
func segmentFace(g *markGroup, item ui.Element, label func() string, width func() float32, id int, active func() bool, disabled bool) {
	item.Label(label).Group().Style(
		s.Grow(1), s.NoShrink(true), s.Height(segmentH), s.Padding(0, 14),
		s.Radius(segmentRadii), s.Align(s.Center), s.Justify(s.Center),
		s.MinWidth(width),
		s.When(active, s.ZIndex(-1)),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(s.Transparent)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent)),
	)
	if disabled {
		item.Disabled(true)
	}
	item.Children(func() {
		arrive(g, id, active, item, func(thumb ui.Element) {
			thumb.Style(
				s.ZIndex(-1), s.Radius(segmentRadii),
				bgTok(func(k tokens) s.Color { return k.Raised }),
				raisedShadow,
			)
		})
		ui.Text(label).Style(
			s.FontSize(sizeBody), s.FontWeight(400), s.SingleLine(true),
			s.TextColor(s.Palette.TextMuted),
			s.GroupHover(s.TextColor(s.Palette.Text)),
			s.When(active, s.FontWeight(500), s.TextColor(s.Palette.Text)),
		)
	})
}

// segmentedAction is the look of segmented for a choice that starts something
// (a dialog, a move) instead of recording a value. cur returns the segment
// currently in effect; activating another segment invokes onPick with its index.
//
// It is built from plain buttons, not from a radio group, on purpose: a radio
// group "selects" every segment the focus moves to, so an arrow key would start
// the action without anyone having asked for it. Here only a click, Enter or
// Space on a segment does.
func segmentedAction(cur func() int, label string, onPick func(int), labels ...func() string) ui.Element {
	track := ui.Row().Key("segact:" + label).Label(label).Style(segTrack())
	thumb := newMarkGroup()
	width := segWidth(labels)
	track.Children(func() {
		actives := make([]func() bool, len(labels))
		for i, l := range labels {
			idx := i
			actives[idx] = func() bool { return cur() == idx }
			active := actives[idx]
			if idx > 0 {
				segDivider(actives[idx-1], active)
			}
			btn := ui.ButtonBase().Key("segact:" + label + ":" + strconv.Itoa(idx)).Checked(active)
			segmentFace(thumb, btn, l, width, idx, active, false)
			btn.OnClick(func() {
				if ui.Untrack(cur) != idx && onPick != nil {
					onPick(idx)
				}
			})
		}
	})
	return track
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

// selectBox is a drop-down styled like an input. Returns the trigger element
// so callers can attach .OnChange(...) or watch value.
func selectBox(label string, value *ui.Signal[string], opts []choice, width float32) ui.Element {
	detailed := details(opts)
	return selectBoxDetail(label, value, detailed, "", width)
}

// selectBoxFn is selectBox whose options opts says in the language shown now:
// the box says them again in place as the language changes.
func selectBoxFn(label string, value *ui.Signal[string], opts func() []choice, width float32) ui.Element {
	return selectBoxDetailFn(label, value, func() []choiceDetail { return details(opts()) }, "", width)
}

// details are opts without secondary texts.
func details(opts []choice) []choiceDetail {
	out := make([]choiceDetail, len(opts))
	for i, o := range opts {
		out[i] = choiceDetail{Value: o.Value, Label: o.Label}
	}
	return out
}

// lit is a constant as a binding: a label said the same in every language, as a name or a code.
func lit(s string) func() string { return func() string { return s } }

// selectBoxDetail is selectBox with per-option secondary text and an optional
// placeholder when value is empty and matches no option.
func selectBoxDetail(label string, value *ui.Signal[string], opts []choiceDetail, placeholder string, width float32) ui.Element {
	return selectBoxDetailFn(label, value, func() []choiceDetail { return opts }, placeholder, width)
}

// selectBoxDetailFn is selectBoxDetail whose option list is supplied by a
// reactive function.
func selectBoxDetailFn(label string, value *ui.Signal[string], opts func() []choiceDetail, placeholder string, width float32) ui.Element {
	sel := ui.SelectBase(value)
	// The box shows the keyboard as a text field does, by its Focus outline: a
	// ring around that outline would be a second one.
	sel.Trigger.Key("sel:"+label).Label(label).FocusRing(false).Style(
		s.Height(controlH), s.Padding(0, 8), s.Gap(6), s.Radius(RadiusControl),
		s.Align(s.Center), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Focused(s.BorderColor(s.Palette.Focus)),
		s.FocusWithin(s.BorderColor(s.Palette.Focus)),
	)
	if width > 0 {
		sel.Trigger.Style(s.Width(width), s.NoShrink(true))
	}
	shown := func() (string, bool) {
		cur := value.Get()
		for _, o := range opts() {
			if o.Value == cur {
				return o.Label, false
			}
		}
		if cur == "" && placeholder != "" {
			return placeholder, true
		}
		return cur, false
	}
	readTok := tokensReader()
	sel.Trigger.Children(func() {
		ui.Text(func() string {
			txt, _ := shown()
			return txt
		}).Style(
			s.FontSize(sizeBody), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			s.TextColor(func() s.Color {
				if _, isPh := shown(); isPh {
					return readTok().TextSubtle
				}
				return readTok().Text
			}),
		)
		ui.Icon(icons.Get("chevron-down")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(s.Padding(popoverPad))
		overlayPanel(panel, overlayPopover)
		fadeIn(panel)
		cur := value.Peek()
		for _, o := range ui.Untrack(opts) {
			// The row with the keyboard is the highlighted one (FocusHighlight):
			// it needs no ring as well.
			item := sel.Item(o.Value).FocusRing(false)
			listRow(item, rowSpec{
				Label:          o.Label,
				Secondary:      o.Secondary,
				Checked:        o.Value == cur,
				FocusHighlight: true,
			})
		}
	}, ui.Placement{Side: ui.SideBottom, Offset: 4, MatchWidth: true})
	return sel.Trigger
}

// switchRow is a label with a switch at the right. Returns the switch element
// so callers can attach .OnChange(...).
func switchRow(label string, on *ui.Signal[bool]) ui.Element {
	var sw ui.Element
	ui.Row().Key("switch:"+label).Style(s.Height(controlH), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Text(label).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.Grow(1), s.SingleLine(true))
		sw = switchControl(on, label)
	})
	return sw
}

// emptyBlock is a centered empty state: 32px icon, 13px title, 12px subtitle.
func emptyBlock[T, S ui.StringValue](icon string, title T, sub S, height float32) {
	sizeAttr := s.Grow(1)
	if height > 0 {
		sizeAttr = s.Height(height)
	}
	ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(4), sizeAttr).Children(func() {
		emptyLines(icon, title, sub)
	})
}

// emptyLines is the content of an empty state: icon, title, subtitle.
func emptyLines[T, S ui.StringValue](icon string, title T, sub S) {
	ui.Icon(icons.Get(icon)).Style(s.FontSize(32), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.Margin(4, 0, 4, 0))
	ui.Text(title).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text))
	if !noText(sub) {
		ui.Text(sub).Style(secondaryText, s.TextAlign(s.Center))
	}
}

// emptyAction is the one empty state of a list-and-detail tool whose list has
// no items yet: centred over the whole body (the list pane and the detail pane
// together), with a primary button that creates the first item: it is the
// one thing to do there. A tool shows
// it instead of the split, so there is no list header and no second empty
// state beside it.
func emptyAction(icon, title, sub, action string, create func()) {
	ui.Column().Key("empty-action").Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
		emptyLines(icon, title, sub)
		primaryButton(action, false).Style(s.Margin(12, 0, 0, 0)).OnClick(create)
	})
}
