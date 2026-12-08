package main

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
)

// hoverFill moves the pointer to dy below the top of the element showing name,
// a spot of its row clear of the texts and boxes, and returns the fill there.
func (h *harness) hoverFill(name string, dy float32) color.Color {
	h.t.Helper()
	r := h.rectOf(name)
	p := ui.Point{X: r.X + r.W/2, Y: r.Y + dy}
	h.tt.MoveTo(p)
	h.tt.Frame()
	return px(h.tt.Image(), p.X, p.Y)
}

// The row under the pointer fills with SurfaceHover; a chosen row keeps its
// ActiveFill, pointer over it or not: never SurfaceHover, never Selection (Rule
// 3 of docs/dev/design-principles.md). MyGo 1.0 paints no row hover fill of its
// own, so rowHover supplies it to the object table and to the tool tables.
func TestObjectRowHoverAndChosenFill(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			h := newHarness(t, theme)
			k := tokensFor(theme == "dark")
			if got := h.hoverFill("README.txt", 2); !near(got, k.SurfaceHover, 1) {
				t.Errorf("hovered row shows %v, want SurfaceHover %v", got, k.SurfaceHover)
			}
			h.mustClick("README.txt") // chosen, the pointer still over it
			h.settle()
			if got := h.hoverFill("README.txt", 2); !near(got, k.ActiveFill, 1) {
				t.Errorf("chosen hovered row shows %v, want ActiveFill %v (SurfaceHover %v, Selection %v)", got, k.ActiveFill, k.SurfaceHover, k.Selection)
			}
			// The pointer moves on: the new row hovers, the chosen one keeps its fill.
			if got := h.hoverFill("manifest.json", 2); !near(got, k.SurfaceHover, 1) {
				t.Errorf("hovered row shows %v, want SurfaceHover %v", got, k.SurfaceHover)
			}
			r := h.rectOf("README.txt")
			if got := px(h.tt.Image(), r.X+r.W/2, r.Y+2); !near(got, k.ActiveFill, 1) {
				t.Errorf("chosen row, pointer away, shows %v, want ActiveFill %v", got, k.ActiveFill)
			}
		})
	}
}

// The tool tables (anyTable) show the same hover fill, and keep ActiveFill on the
// chosen row (CloudFront's distributions here).
func TestToolTableRowHoverAndChosenFill(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			h := newHarness(t, theme)
			k := tokensFor(theme == "dark")
			h.openCloudFront()
			if got := h.hoverFill("E2DEF", 2); !near(got, k.SurfaceHover, 1) {
				t.Errorf("hovered tool row shows %v, want SurfaceHover %v", got, k.SurfaceHover)
			}
			h.mustClick("E2DEF")
			h.settle()
			if got := h.hoverFill("E2DEF", 2); !near(got, k.ActiveFill, 1) {
				t.Errorf("chosen hovered tool row shows %v, want ActiveFill %v (SurfaceHover %v, Selection %v)", got, k.ActiveFill, k.SurfaceHover, k.Selection)
			}
		})
	}
}
