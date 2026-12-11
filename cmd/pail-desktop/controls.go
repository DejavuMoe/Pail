package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Controls whose mygo look cannot carry the two cues a state needs:
// ui.Switch draws its off track from Border, which is nearly the card color,
// and ui.Checkbox draws a 1px hairline box. These are built on the bases.

const (
	switchW, switchH = 36, 20
	checkSize        = 16
)

// raisedShadow lifts the thumb of a segmented control off its track, as the
// knob of a switch is lifted: a soft drop, a hairline around it, and the light
// along its top edge (RaisedShadow, RaisedSheen).
var raisedShadow = s.Shadow(
	s.BoxShadow{Y: 0.5, Blur: 1, Color: ldRaisedShadow},
	s.BoxShadow{Spread: 0.5, Color: ldRaisedShadow},
	s.BoxShadow{Y: 1, Inset: true, Color: ldRaisedSheen},
)

// switchControl is a 36x20 switch: ControlOff track while off, Accent while
// on, a white knob at the side of its state. on changes in the frame of the
// click; the knob slides to its side and the Accent fades over the track
// (slideTo, fadeTo), both at paint time with zero layout work.
func switchControl(on *ui.Signal[bool], label string) ui.Element {
	const in = 2 // between the track's edge and the knob
	const d = switchH - 2*in
	sw := ui.SwitchBase(on).Label(label).FocusRing(false).Group().Style(
		s.Width(switchW), s.Height(switchH), s.Radius(switchH/2),
		bgTok(func(k tokens) s.Color { return k.ControlOff }),
	)
	sw.Children(func() {
		full := func() ui.Element {
			return ui.Box().PassThrough(true).Style(
				fillParent,
				s.Radius(switchH/2),
			)
		}
		fadeTo(full().Style(s.Background(s.Palette.Accent)), on.Get)
		full().Style(
			s.GroupHover(s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong.Alpha(0.5))),
		)
		knob := ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute), s.Left(in), s.Top(in),
			s.Width(d), s.Height(d), s.Radius(d/2),
			s.Background(ldKnob),
			s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: ldKnobShadow}),
		)
		slideTo(knob, func() float32 {
			if on.Get() {
				return switchW - switchH
			}
			return 0
		})
	})
	sw.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if sw.FocusVisible() {
			p.FocusRing(r, switchH/2)
		}
	})
	return sw
}

// checkState is what a check box shows.
type checkState int8

const (
	checkOff checkState = iota
	checkOn
	checkMixed // some of what it stands for: the select-all header
)

// checkBox is the 16px box of a check box driven by reactive state: a 1.5px
// BorderStrong outline on Surface while off (TextMuted under the pointer when
// its parent has .Group()), an Accent fill with an AccentText check mark or
// dash while on/mixed. If ring is a valid focusable element, draws its focus
// ring around the box when ring.FocusVisible() is true.
func checkBox(state func() checkState, ring ui.Element) ui.Element {
	box := ui.Box().Checked(func() bool { return state() != checkOff }).Style(
		s.Width(checkSize), s.Height(checkSize), s.Radius(RadiusSmall), s.NoShrink(true),
		s.BorderWidth(1.5), s.Background(s.Palette.Surface), s.BorderColor(s.Palette.BorderStrong),
		s.GroupHover(s.BorderColor(s.Palette.TextMuted)),
		s.Checked(s.Background(s.Palette.Accent), s.BorderColor(s.Palette.Accent)),
	)
	ui.Watch(state, func(_, _ checkState) { box.Repaint() })
	if ring.Valid() {
		ring.OnFocus(func(bool) { box.Repaint() })
	}
	box.DrawOver(func(p *ui.Painter, r ui.Rect) {
		st := ui.Untrack(state)
		if st != checkOff {
			at := func(fx, fy float32) (float32, float32) { return r.X + r.W*fx, r.Y + r.H*fy }
			var path ui.Path
			if st == checkMixed {
				path.MoveTo(at(0.27, 0.5)).LineTo(at(0.73, 0.5))
			} else {
				path.MoveTo(at(0.24, 0.52)).LineTo(at(0.43, 0.71)).LineTo(at(0.77, 0.31))
			}
			p.StrokePath(&path, 1.75, p.Theme().AccentText)
		}
		if ring.Valid() && ring.FocusVisible() {
			p.FocusRing(r, RadiusSmall)
		}
	})
	return box
}

// checkboxControl is a 16px check box with a label (checkBox).
func checkboxControl(checked *ui.Signal[bool], label string) ui.Element {
	row := ui.CheckboxBase(checked).Label(label).FocusRing(false).Group().Style(s.Gap(8), s.Align(s.Center))
	row.Children(func() {
		checkBox(func() checkState {
			if checked.Get() {
				return checkOn
			}
			return checkOff
		}, row)
		ui.Text(label).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text))
	})
	return row
}

// buttonRow is the right-aligned row of dialog buttons.
func buttonRow(children func()) ui.Element {
	return ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Align(s.Center)).Children(children)
}

// confirmButtons is the usual dialog footer: Cancel, then one solid button,
// primaryButton or dangerButton, labelled action and disabled while off.
// Cancel runs cancel; the solid button runs submit.
func confirmButtons[D ui.BoolValue](solid func(string, bool) ui.Element, action string, off D, cancel, submit func()) {
	buttonRow(func() {
		secondaryButton(locales.CommonCancel(), false).OnClick(cancel)
		solid(action, false).Disabled(off).OnClick(submit)
	})
}
