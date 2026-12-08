package main

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func near(got color.Color, want s.Color, tol int) bool {
	r, g, b, _ := got.RGBA()
	d := func(a uint32, b uint8) int {
		x := int(a>>8) - int(b)
		if x < 0 {
			x = -x
		}
		return x
	}
	return d(r, want.R) <= tol && d(g, want.G) <= tol && d(b, want.B) <= tol
}

// A chosen row keeps its neutral ActiveFill when the window goes inactive: it
// never turns to the Accent, and the text on it stays readable.
func TestChosenRowKeepsFillInactive(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			h := newHarness(t, theme)
			k := tokensFor(theme == "dark")
			h.mustClick("manifest.json")
			h.settle()
			for _, active := range []bool{true, false} {
				h.tt.SetWindowActive(active)
				h.settle()
				r := h.a.rowRects["manifest.json"]
				if got := px(h.tt.Image(), r.X+r.W/2, r.Y+2); !near(got, k.ActiveFill, 3) {
					t.Errorf("active=%v: the chosen row is %v, want ActiveFill %v", active, got, k.ActiveFill)
				}
			}
		})
	}
}

// TestSwitchAndCheckboxStatesAreDistinct renders the switch and the check box
// on and off in both themes and reads the pixels: the off switch track is
// ControlOff, the on track Accent, a checked box is Accent filled and an
// unchecked one is not.
func TestSwitchAndCheckboxStatesAreDistinct(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		on := ui.NewSignal(true)
		off := ui.NewSignal(false)
		checked := ui.NewSignal(true)
		unchecked := ui.NewSignal(false)
		view := func() {
			themedTestRoot(theme, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Surface), s.Padding(20), s.Gap(12)).Children(func() {
					switchControl(on, "sw-on")
					switchControl(off, "sw-off")
					checkboxControl(checked, "cb-on")
					checkboxControl(unchecked, "cb-off")
				})
			})
		}
		tt := ui.NewTester(view, 240, 200)
		tt.Frame()
		tt.Frame()
		k := tokensFor(dark)
		img := tt.Image()
		find := func(label string) ui.Rect {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%s: no element %q; have %q", theme, label, tt.Texts())
			}
			return r
		}
		// Sample the track on the side the knob is not on.
		ron, roff := find("sw-on"), find("sw-off")
		if got := img.At(int(ron.X)+5, int(ron.Y+ron.H/2)); !near(got, k.Accent, 6) {
			t.Errorf("%s: on switch track %v, want Accent %v", theme, got, k.Accent)
		}
		if got := img.At(int(roff.X+roff.W)-5, int(roff.Y+roff.H/2)); !near(got, k.ControlOff, 6) {
			t.Errorf("%s: off switch track %v, want ControlOff %v", theme, got, k.ControlOff)
		}
		if ron.W != switchW || ron.H != switchH {
			t.Errorf("%s: switch is %vx%v, want %dx%d", theme, ron.W, ron.H, switchW, switchH)
		}
		// The box sits at the left of its row: sample inside it, off the check mark.
		cbOn, cbOff := find("cb-on"), find("cb-off")
		if got := img.At(int(cbOn.X)+8, int(cbOn.Y)+3); !near(got, k.Accent, 6) {
			t.Errorf("%s: checked box %v, want Accent %v", theme, got, k.Accent)
		}
		if got := img.At(int(cbOff.X)+8, int(cbOff.Y+cbOff.H/2)); !near(got, k.Surface, 6) {
			t.Errorf("%s: unchecked box interior %v, want Surface %v", theme, got, k.Surface)
		}
		if got := img.At(int(cbOff.X), int(cbOff.Y+cbOff.H/2)); near(got, k.Surface, 4) {
			t.Errorf("%s: unchecked box has no outline", theme)
		}
	}
}

// themedTestRoot wraps a standalone test view in themedRoot with animations off.
func themedTestRoot(mode string, body func()) {
	themedRoot(ui.NewSignal(mode), true, body)
}
