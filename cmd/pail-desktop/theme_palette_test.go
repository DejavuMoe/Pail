package main

import (
	"image/color"
	"os"
	"reflect"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Every colour of the tokens is in the list easeTokens walks: one that is not
// would keep the colour of the first palette shown.
func TestEachTokenIsListed(t *testing.T) {
	t.Parallel()
	var k tokens
	v := reflect.ValueOf(&k).Elem()
	colorT := reflect.TypeOf(s.Color{})
	n := 0
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Type() != colorT {
			t.Fatalf("tokens.%s is a %s: each lists colours only", v.Type().Field(i).Name, v.Field(i).Type())
		}
		n++
		v.Field(i).Set(reflect.ValueOf(s.RGB(uint8(n), 0, 0)))
	}
	seen := map[uint8]bool{}
	k.each(func(i int, c *s.Color) {
		if i != len(seen) {
			t.Errorf("each numbers a colour %d, want %d", i, len(seen))
		}
		seen[c.R] = true
	})
	if len(seen) != n {
		t.Errorf("each visits %d of the %d colours of tokens", len(seen), n)
	}
}

// Paper is the light theme's palette and Graphite the dark one's.
func TestTokensForTheme(t *testing.T) {
	t.Parallel()
	if tokensFor(false) != lightTokens || tokensFor(true) != darkTokens {
		t.Error("the palettes are not Paper and Graphite")
	}
}

// In "system" mode, themedRoot follows host appearance changes via SetDark and
// cross-fades cleanly in Oklab to rest with zero frames requested.
func TestSystemThemeFollowsOSDark(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	mode := ui.NewSignal("system")
	view := func() {
		themedRoot(mode, false, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background))
		})
	}
	tt := ui.NewTester(view, 120, 80)
	tt.Frame()
	if got := tt.Image().RGBAAt(40, 40); !near(got, lightTokens.Background, 1) {
		t.Fatalf("system light canvas = %v, want %v", got, lightTokens.Background)
	}
	tt.SetDark(true)
	tt.Advance(durTint / 2)
	tt.Frame()
	mid := tt.Image().RGBAAt(40, 40)
	if near(mid, lightTokens.Background, 1) || near(mid, darkTokens.Background, 1) {
		t.Errorf("system dark mid-fade = %v, want between %v and %v", mid, lightTokens.Background, darkTokens.Background)
	}
	tt.Advance(time.Second)
	tt.Frame()
	if got := tt.Image().RGBAAt(40, 40); !near(got, darkTokens.Background, 1) || tt.FrameRequested() {
		t.Errorf("system dark rest = %v (pending %v), want %v", got, tt.FrameRequested(), darkTokens.Background)
	}
	tt.SetDark(false)
	tt.Advance(time.Second)
	tt.Frame()
	if got := tt.Image().RGBAAt(40, 40); !near(got, lightTokens.Background, 1) || tt.FrameRequested() {
		t.Errorf("system light rest = %v (pending %v), want %v", got, tt.FrameRequested(), lightTokens.Background)
	}
}

// The other theme comes in as a cross-fade of every colour: halfway
// the canvas is between the two, and at rest it is the new one and the window
// asks for no more frames. Nothing moves meanwhile.
func TestColoursCrossFade(t *testing.T) {
	t.Parallel()
	h := newMotionHarness(t, "light")
	h.rest()
	canvas := func() color.RGBA { return h.tt.Image().RGBAAt(700, 300) }
	if !near(canvas(), lightTokens.Background, 1) {
		t.Fatalf("the canvas starts as %v", canvas())
	}
	row := h.rectOf("manifest.json")
	change := func(what string, to tokens, do func()) {
		t.Helper()
		from := canvas()
		do()
		h.tt.Frame()
		h.step(durTint / 2)
		mid := canvas()
		if mid == from || near(mid, to.Background, 1) {
			t.Errorf("%s: halfway the canvas is %v (from %v to %v): it does not fade", what, mid, from, to.Background)
		}
		if got := h.rectOf("manifest.json"); got != row {
			t.Errorf("%s: a row moved while the colours changed: %+v, was %+v", what, got, row)
		}
		h.rest()
		if !near(canvas(), to.Background, 1) {
			t.Errorf("%s: at rest the canvas is %v, want %v", what, canvas(), to.Background)
		}
		if h.tt.FrameRequested() {
			t.Errorf("%s: the window still asks for frames after the colours arrived", what)
		}
	}
	change("light to dark", darkTokens, func() { h.a.setThemeMode("dark") })
	change("dark to light", lightTokens, func() { h.a.setThemeMode("light") })

	// Reduced motion keeps the fade (nothing moves in it); with the animations
	// off the colours are there in the frame of the change.
	h.tt.SetReduceMotion(true)
	h.tt.Frame()
	change("reduced motion", darkTokens, func() { h.a.setThemeMode("dark") })

	still := newHarness(t, "light")
	still.a.setThemeMode("dark")
	still.tt.Frame()
	if got := still.tt.Image().RGBAAt(700, 300); !near(got, darkTokens.Background, 1) || still.tt.FrameRequested() {
		t.Errorf("with the animations off the canvas is %v in the frame of the change (pending %v)", got, still.tt.FrameRequested())
	}
}

// TestInactiveWindowKeepsCurrentFill pins that the current row of a list of
// sections (sidebar, Settings rail) is the neutral ActiveFill, and that losing
// window focus never overwrites it with Accent.
func TestInactiveWindowKeepsCurrentFill(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode string
		want tokens
	}{
		{"light", lightTokens},
		{"dark", darkTokens},
	} {
		h := newHarness(t, tc.mode)
		h.a.openTool("settings")
		h.settle()
		r, ok := h.tt.Find("Appearance")
		if !ok {
			t.Fatalf("%s: Appearance rail row not found", tc.mode)
		}
		px, py := int(r.X+r.W-4), int(r.Y+r.H/2)
		if got := h.tt.Image().RGBAAt(px, py); !near(got, tc.want.ActiveFill, 2) {
			t.Fatalf("%s active: rail fill = %v, want ActiveFill %v", tc.mode, got, tc.want.ActiveFill)
		}
		h.tt.SetWindowActive(false)
		h.tt.Frame()
		if got := h.tt.Image().RGBAAt(px, py); !near(got, tc.want.ActiveFill, 2) {
			t.Errorf("%s inactive: rail fill = %v, want ActiveFill %v (must not become Accent %v)", tc.mode, got, tc.want.ActiveFill, tc.want.Accent)
		}
	}
}

// TestPaletteSnapshots draws the browser and Settings in both themes, when
// PAIL_UI_SNAPSHOT_DIR is set: for looking at them.
func TestPaletteSnapshots(t *testing.T) {
	t.Parallel()
	if os.Getenv("PAIL_UI_SNAPSHOT_DIR") == "" {
		t.Skip("PAIL_UI_SNAPSHOT_DIR is not set")
	}
	for _, mode := range []string{"light", "dark"} {
		{
			h := newHarness(t, mode)
			seedTasks(h)
			h.mustClick("manifest.json")
			h.settle()
			h.snap("palette-" + mode + "-browse")
			h.a.openNewFolder()
			h.settle()
			h.snap("palette-" + mode + "-dialog")
			h.a.setNewFolderOpen(false)
			h.a.openTool("settings")
			h.settle()
			h.snap("palette-" + mode + "-settings")
		}
	}
}
