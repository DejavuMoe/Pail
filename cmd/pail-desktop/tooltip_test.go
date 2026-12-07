package main

import (
	"strings"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tooltips are mygo's own (Element.Tooltip): its delay, place, radius and
// shadow, in the theme's Inverse and InverseText (applyTheme). The tip waits
// for the pointer to rest, then shows on an Inverse chip.
func TestTooltipIsMygosOwnInTheInverseColours(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	const tip = "Calculate folder sizes"
	for _, theme := range []string{"light", "dark"} {
		k := tokensFor(theme == "dark")
		view := func() {
			themedTestRoot(theme, func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background), style.Padding(80)).Children(func() {
					ui.ButtonBase().Label("calc").Tooltip(tip).Style(style.Width(28), style.Height(28), style.Background(style.Palette.Surface))
				})
			})
		}
		tt := ui.NewTester(view, 320, 200)
		tt.Frame()
		r, ok := tt.Find("calc")
		if !ok {
			t.Fatalf("%s: no button", theme)
		}
		tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		if _, shown := tt.Find(tip); shown {
			t.Fatalf("%s: the tip shows before the pointer has rested", theme)
		}
		tt.Advance(800 * time.Millisecond)
		tt.Frame()
		tr, shown := tt.Find(tip)
		if !shown {
			t.Fatalf("%s: the tip never showed; have %q", theme, tt.Texts())
		}
		// Inside the chip's padding, left of the text.
		if got := px(tt.Image(), tr.X-3, tr.Y+tr.H/2); !near(got, k.Inverse, 3) {
			t.Errorf("%s: tip fill %v, want Inverse %v", theme, got, k.Inverse)
		}
	}
}

// ---- help icons --------------------------------------------------------------

// helpIcons lists the help texts of the "?" icons on screen: a help icon is a
// button of exactly helpHitSize square whose accessible label is its text.
func (h *harness) helpIcons() []string {
	h.t.Helper()
	h.tt.Frame()
	var out []string
	seen := map[string]bool{}
	for _, s := range h.tt.Texts() {
		if seen[s] || len(s) < 20 {
			continue
		}
		seen[s] = true
		if r, ok := h.tt.Find(s); ok && r.W == helpHitSize && r.H == helpHitSize {
			out = append(out, s)
		}
	}
	return out
}

// hover rests the pointer on the element with text and lets the tooltip delay
// pass, so its tip is drawn.
func (h *harness) hover(text string) {
	h.t.Helper()
	h.tt.Frame()
	r, ok := h.tt.Find(text)
	if !ok {
		h.t.Fatalf("no element with text %q; have %q", text, h.tt.Texts())
	}
	h.tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	h.tt.Frame()
	h.tt.Advance(800 * time.Millisecond)
	h.tt.Frame()
}

// tipShown reports whether text is drawn twice: once as the icon's accessible
// label and once in the open tooltip.
func (h *harness) tipShown(text string) bool {
	return count(h.tt.Texts(), text) >= 2
}

// hoverHelp hovers the "?" icon whose accessible label is help, fails unless
// its tip shows, and moves the pointer away again.
func (h *harness) hoverHelp(help string) {
	h.t.Helper()
	h.hover(help)
	if !h.tipShown(help) {
		h.t.Errorf("the tip %q is not shown on hover; have %q", help, h.tt.Texts())
	}
	h.tt.MoveTo(ui.Point{})
	h.tt.Frame()
}

// A disabled toggle still says why it is off when the pointer rests on it,
// with the tip of the disabled button itself (mygo shows it from v0.11).
func TestDisabledToggleShowsWhyItIsOff(t *testing.T) {
	h := newHarness(t, "light")
	h.settle()
	st, ok := h.a.versioningOf(h.a.accountIDSig.Peek(), h.a.scopeSig.Peek().Bucket)
	if !ok || st == "Enabled" || st == "Suspended" {
		t.Fatalf("bucket %q: versioning %q (known %v), want a known unversioned bucket", h.a.scopeSig.Peek().Bucket, st, ok)
	}
	h.hover(locales.PathbarShowDeleted())
	if !h.tipShown(locales.PathbarNoVersionsTip()) && !h.tt.HasText(locales.PathbarNoVersionsTip()) {
		t.Errorf("no tip says why %q is off; have %q", locales.PathbarShowDeleted(), h.tt.Texts())
	}
}

// A disabled toolbar button names itself when the pointer rests on it, as an
// enabled one does (mygo shows a disabled element's tip from v0.11): Rename
// with two rows chosen.
func TestDisabledToolbarButtonShowsItsTip(t *testing.T) {
	h := newHarness(t, "light")
	h.mustClick("acme-assets")
	h.mustClick("manifest.json")
	h.tt.Key(ui.Shift, ui.KeyDown)
	h.settle()
	rename := h.a.cmd("rename")
	if h.a.enabled(rename) {
		t.Fatal("Rename is enabled with two rows chosen")
	}
	h.hover(rename.text())
	if !h.tt.HasText(rename.tooltip()) {
		t.Errorf("no tip %q on the disabled Rename button; have %q", rename.tooltip(), h.tt.Texts())
	}
}

// A name the table cuts with an ellipsis shows whole in its tooltip; a name
// that fits has none repeating it (mygo Truncated, from v0.11).
func TestCutNameShowsWholeInItsTip(t *testing.T) {
	h := newHarness(t, "light")
	long := "a-very-long-object-name-that-the-name-column-cannot-show-in-full-at-this-width-" + strings.Repeat("x", 60) + ".txt"
	h.env.Srv.PutObject("acme-assets", long, []byte("x"), "", nil)
	h.a.reload()
	h.settle()
	// tips counts the name's texts once the pointer has rested on its cell, less
	// those before: the row's own label and text are there either way.
	tips := func(name string) int {
		h.tt.MoveTo(ui.Point{})
		h.tt.Frame()
		h.tt.Advance(800 * time.Millisecond)
		h.tt.Frame()
		before := count(h.tt.Texts(), name)
		r, ok := h.a.rowRects[name]
		if !ok {
			t.Fatalf("no name cell for %q", name)
		}
		h.tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		h.tt.Frame()
		h.tt.Advance(800 * time.Millisecond)
		h.tt.Frame()
		return count(h.tt.Texts(), name) - before
	}
	if n := tips(long); n != 1 {
		t.Errorf("the cut name shows %d tips, want 1; have %q", n, h.tt.Texts())
	}
	if n := tips("README.txt"); n != 0 {
		t.Errorf("a name that fits shows %d tips, want 0", n)
	}
}
