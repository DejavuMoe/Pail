package main

import (
	"sync"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tokens is a set of design tokens: the colours of one
// theme. Pail has one palette per theme: Paper for the light theme (lightTokens)
// and Graphite for the dark one (darkTokens). This file is the only place in
// cmd/pail-desktop that names colors; views read the ones their window shows
// through s.Palette.*, ld*, or the helpers below.
//
// Color discipline: neutrals carry the interface. The accent appears only in
// primary buttons, controls that are on (switch, checkbox, check mark), links,
// focus, progress / active indicators and folder icons; Danger only on
// destructive actions. Icons are otherwise monochrome. What is current or
// chosen (a row, a nav item, a menu's cursor) is ActiveFill everywhere; the
// Selection hue is for selected text, the marquee and drop targets.
//
// State discipline: a selected or "on" state never relies
// on a fill alone. Neutral fills differ by too little (about 1.2:1), so every
// on-state adds a second cue: a raised segment with a border, an Accent mark,
// or Text (and a heavier weight) instead of TextMuted.
// theme_test.go enforces the contrast floors for both palettes.
type tokens struct {
	Background, Sidebar, Surface         s.Color // canvas, source list, inputs and buttons
	Card                                 s.Color // a group of rows set on the canvas (Settings); controls on it stay Surface
	SurfaceHover, SurfacePressed         s.Color
	ActiveFill                           s.Color // the current or chosen row anywhere, active toggle (always with a second cue)
	Track, Raised                        s.Color // segmented-control track and its selected segment
	ControlOff                           s.Color // switch track while off
	Border, BorderStrong                 s.Color // hairlines; input and button outlines
	Text, TextMuted, TextSubtle          s.Color // TextSubtle: placeholders, counts, separators only
	Accent, AccentHover, AccentPressed   s.Color
	AccentText                           s.Color
	Selection, Focus, FolderIcon         s.Color // Selection: selected text, marquee, drop target; never a row
	Danger, DangerText, Warning, Success s.Color
	Scrim, ScrimSoft                     s.Color // modal backdrop; the lighter one behind the command palette

	// Overlay surfaces (overlay.go). A shadow token
	// is the colour of the shadow; its geometry lives in overlay.go. Where the
	// token is transparent (the dark theme, where a shadow is invisible on a
	// dark backdrop) overlayPanel draws a 1px BorderStrong outline instead.
	ShadowPopover, ShadowDialog s.Color
	// Inverse and InverseText fill and colour tooltips and toasts: the theme
	// turned over, so that they stand out from what they float above.
	Inverse, InverseText s.Color
	// Knob and KnobShadow are the thumb of a switch and its shadow.
	Knob, KnobShadow s.Color
}

// Radii: 6 controls, 8 panels (select popups,
// menus, toasts), 10 dialogs; 4 for the small keycap. A shape nested close
// inside a rounded one is concentric: its radius is the outer radius less the
// inset, so the two curves run parallel (RadiusRow in a popover).
const (
	RadiusControl = 6
	RadiusPopover = 8
	RadiusDialog  = 10
	RadiusKeycap  = 4

	// popoverPad is the inset of the rows of a popover (menu, select popup,
	// recent operations), and RadiusRow the radius of those rows: concentric
	// with the panel. The command palette's rows take it too.
	popoverPad = 4
	RadiusRow  = RadiusPopover - popoverPad

	// Small shapes that are not a control: badges, the check box, a drop-target
	// highlight (4); the progress bar (2); the About icon (12). Views name them
	// here instead of writing a number. A 2px indicator line is square.
	RadiusSmall = 4
	RadiusBar   = 2
	RadiusAbout = 12
)

// controlH is the height of a control: input, select, button, segmented track.
const controlH = 28

// Paper and Graphite are Pail's palettes: warm paper whites under a graphite
// ink, and the same graphite turned over for the dark theme. Their accent is
// the steel blue of the icon.
var lightTokens = tokens{
	Background: s.Hex("#FBFAF8"), Sidebar: s.Hex("#F3F1EC"), Surface: s.Hex("#FFFFFF"), Card: s.Hex("#FFFFFF"),
	SurfaceHover: s.Hex("#EFEDE8"), SurfacePressed: s.Hex("#E5E3DE"), ActiveFill: s.Hex("#E1DFD9"),
	Track: s.Hex("#E9E7E2"), Raised: s.Hex("#FFFFFF"), ControlOff: s.Hex("#B6B3AD"),
	Border: s.Hex("#E6E4E0"), BorderStrong: s.Hex("#C2BFB9"),
	Text: s.Hex("#1D1C1A"), TextMuted: s.Hex("#65615A"), TextSubtle: s.Hex("#857F75"),
	Accent: s.Hex("#34598F"), AccentHover: s.Hex("#2B4B79"), AccentPressed: s.Hex("#243F66"),
	AccentText: s.Hex("#FFFFFF"),
	Selection:  s.Hex("#D6E1EF"), Focus: s.Hex("#5C82BA"), FolderIcon: s.Hex("#6F8BB3"),
	Danger: s.Hex("#A93A29"), DangerText: s.Hex("#FFFFFF"),
	Warning: s.Hex("#A0691A"), Success: s.Hex("#3B7653"),
	Scrim: s.Hex("#141311").Alpha(0.32), ScrimSoft: s.Hex("#141311").Alpha(0.12),
	// A shadow on paper is warm, as the paper is.
	ShadowPopover: s.Hex("#2E2413").Alpha(0.16), ShadowDialog: s.Hex("#2E2413").Alpha(0.22),
	Inverse: s.Hex("#2A2926"), InverseText: s.Hex("#F5F3EE"),
	Knob: s.Hex("#FFFFFF"), KnobShadow: s.RGBA(0, 0, 0, 0.3),
}

var darkTokens = tokens{
	Background: s.Hex("#1C1C1A"), Sidebar: s.Hex("#151412"), Surface: s.Hex("#252422"), Card: s.Hex("#21201E"),
	SurfaceHover: s.Hex("#2D2D2A"), SurfacePressed: s.Hex("#353431"), ActiveFill: s.Hex("#373734"),
	Track: s.Hex("#151412"), Raised: s.Hex("#3F3E3B"), ControlOff: s.Hex("#57554F"),
	Border: s.Hex("#33322F"), BorderStrong: s.Hex("#51504B"),
	Text: s.Hex("#EAE8E3"), TextMuted: s.Hex("#A6A29A"), TextSubtle: s.Hex("#85817A"),
	Accent: s.Hex("#86A8D8"), AccentHover: s.Hex("#9DBAE3"), AccentPressed: s.Hex("#7096CB"),
	AccentText: s.Hex("#12161C"),
	Selection:  s.Hex("#2A3747"), Focus: s.Hex("#86A8D8"), FolderIcon: s.Hex("#7E9BC2"),
	Danger: s.Hex("#EA8F7B"), DangerText: s.Hex("#1A1A18"),
	Warning: s.Hex("#D7A955"), Success: s.Hex("#82BE98"),
	Scrim: s.Hex("#000000").Alpha(0.5), ScrimSoft: s.Hex("#000000").Alpha(0.28),
	ShadowPopover: s.Transparent, ShadowDialog: s.Transparent,
	Inverse: s.Hex("#EAE8E3"), InverseText: s.Hex("#1A1A18"),
	Knob: s.Hex("#FFFFFF"), KnobShadow: s.RGBA(0, 0, 0, 0.3),
}

// Static LightDark pairs for Pail-specific tokens not in style.Palette. Safe
// inside static styles and state pseudo-classes (s.Hover, s.Pressed, s.Focused,
// s.Checked, s.Disabled).
var (
	ldSidebar       = s.LightDark(lightTokens.Sidebar, darkTokens.Sidebar)
	ldCard          = s.LightDark(lightTokens.Card, darkTokens.Card)
	ldActiveFill    = s.LightDark(lightTokens.ActiveFill, darkTokens.ActiveFill)
	ldTrack         = s.LightDark(lightTokens.Track, darkTokens.Track)
	ldRaised        = s.LightDark(lightTokens.Raised, darkTokens.Raised)
	ldControlOff    = s.LightDark(lightTokens.ControlOff, darkTokens.ControlOff)
	ldTextSubtle    = s.LightDark(lightTokens.TextSubtle, darkTokens.TextSubtle)
	ldFolderIcon    = s.LightDark(lightTokens.FolderIcon, darkTokens.FolderIcon)
	ldDangerText    = s.LightDark(lightTokens.DangerText, darkTokens.DangerText)
	ldScrim         = s.LightDark(lightTokens.Scrim, darkTokens.Scrim)
	ldScrimSoft     = s.LightDark(lightTokens.ScrimSoft, darkTokens.ScrimSoft)
	ldShadowPopover = s.LightDark(lightTokens.ShadowPopover, darkTokens.ShadowPopover)
	ldShadowDialog  = s.LightDark(lightTokens.ShadowDialog, darkTokens.ShadowDialog)
	ldKnob          = s.LightDark(lightTokens.Knob, darkTokens.Knob)
	ldKnobShadow    = s.LightDark(lightTokens.KnobShadow, darkTokens.KnobShadow)
)

// tokensFor returns the palette of a theme.
func tokensFor(dark bool) tokens {
	if dark {
		return darkTokens
	}
	return lightTokens
}

// each calls fn with every colour of k, in the order of the fields.
// TestEachTokenIsListed keeps the list whole.
func (k *tokens) each(fn func(i int, c *s.Color)) {
	for i, c := range [...]*s.Color{
		&k.Background, &k.Sidebar, &k.Surface, &k.Card, &k.SurfaceHover, &k.SurfacePressed, &k.ActiveFill,
		&k.Track, &k.Raised, &k.ControlOff, &k.Border, &k.BorderStrong, &k.Text, &k.TextMuted, &k.TextSubtle,
		&k.Accent, &k.AccentHover, &k.AccentPressed, &k.AccentText, &k.Selection, &k.Focus, &k.FolderIcon,
		&k.Danger, &k.DangerText, &k.Warning, &k.Success, &k.Scrim, &k.ScrimSoft,
		&k.ShadowPopover, &k.ShadowDialog, &k.Inverse, &k.InverseText, &k.Knob, &k.KnobShadow,
	} {
		fn(i, c)
	}
}

var darkTokenList = func() []s.Color {
	d := darkTokens
	var list []s.Color
	d.each(func(_ int, c *s.Color) { list = append(list, *c) })
	return list
}()

// mixTokens blends lightTokens into darkTokens at progress p (0..1) in Oklab.
func mixTokens(p float32) tokens {
	if p <= 0 {
		return lightTokens
	}
	if p >= 1 {
		return darkTokens
	}
	out := lightTokens
	out.each(func(i int, c *s.Color) { *c = c.MixOklab(darkTokenList[i], p) })
	return out
}

// Type scale: 13 body, 12 secondary, 11 section labels, 15 titles.
// Weights are 400 / 500 / 600 only.
const (
	sizeBody      = 13
	sizeSecondary = 12
	sizeLabel     = 11
	sizeTitle     = 15
)

// Style tokens: bundles of constant attributes (s.Of) that views take whole,
// named for their role. A bundle is resolved once; later attributes still win
// over it, s.Of(secondaryText, s.TextColor(...)) recolours it.
var (
	// secondaryText is the 12px muted text of captions, counts and details.
	secondaryText = s.Of(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted))
	// shrinkLine keeps a text on one line that shrinks with its row, below
	// its content (cut, with tipIfCut for the whole of it).
	shrinkLine = s.Of(s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
	// fillParent lays an element over the whole of its parent.
	fillParent = s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0))
)

// buildUITheme maps a Pail tokens snapshot onto a full *ui.Theme covering all
// 20 style.Palette fields plus metrics and font preferences.
func buildUITheme(k tokens, dark bool, textScale float32) *ui.Theme {
	t := *ui.LightTheme()
	if dark {
		t = *ui.DarkTheme()
	}
	t.Dark = dark
	t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = k.Background, k.Surface, k.SurfaceHover, k.SurfacePressed
	t.Border, t.BorderStrong = k.Border, k.BorderStrong
	t.Text, t.TextMuted = k.Text, k.TextMuted
	t.Accent, t.AccentHover, t.AccentPressed, t.AccentText = k.Accent, k.AccentHover, k.AccentPressed, k.AccentText
	// Leave InactiveAccent unset so MyGo's inactive-window dimmer does not
	// overwrite opaque Selection tokens with Accent when the window loses focus.
	t.InactiveAccent = s.Color{}
	t.Selection, t.Focus = k.Selection, k.Focus
	t.Danger, t.Warning, t.Success = k.Danger, k.Warning, k.Success
	// Tooltips (mygo's own, see overlay.go) and toasts take these two.
	t.Inverse, t.InverseText = k.Inverse, k.InverseText
	t.Scrollbar = k.TextSubtle.Alpha(0.5)
	t.Radius, t.Spacing = RadiusControl, 4
	t.FontSize = sizeBody * max(1, textScale)
	if uiFont != "" {
		t.Font = uiFont
	}
	return &t
}

// themeScope holds the reactive theme memos for one window while themedRoot is
// mounted. A fast atomic pointer handles the single-window common case; a mutex
// map supports parallel headless tests.
type themeScope struct {
	c      *ui.Context
	tokens *ui.Memo[tokens]
	theme  *ui.Memo[*ui.Theme]
	still  bool
}

var (
	lastThemeScope atomic.Pointer[themeScope]
	themeScopesMu  sync.RWMutex
	themeScopes    = map[*ui.Context]*themeScope{}
)

func registerThemeScope(sc *themeScope) {
	themeScopesMu.Lock()
	themeScopes[sc.c] = sc
	themeScopesMu.Unlock()
	lastThemeScope.Store(sc)
}

func unregisterThemeScope(sc *themeScope) {
	themeScopesMu.Lock()
	if themeScopes[sc.c] == sc {
		delete(themeScopes, sc.c)
	}
	themeScopesMu.Unlock()
	lastThemeScope.CompareAndSwap(sc, nil)
}

func themeScopeOf() *themeScope {
	c := ui.Current()
	if sc := lastThemeScope.Load(); sc != nil && sc.c == c {
		return sc
	}
	themeScopesMu.RLock()
	sc := themeScopes[c]
	themeScopesMu.RUnlock()
	if sc != nil {
		lastThemeScope.Store(sc)
	}
	return sc
}

func themeStill() bool {
	if sc := themeScopeOf(); sc != nil {
		return sc.still
	}
	return false
}

// themedRoot mounts body under Pail's reactive Paper/Graphite theme with 180ms
// Oklab cross-fade. modeSig holds "system", "light", or "dark"; when still is
// true animations snap immediately.
func themedRoot(modeSig *ui.Signal[string], still bool, body func()) {
	c := ui.Current()
	if still {
		c.DisableAnimations()
	}
	// Read OS dark mode via c.Theme().Dark outside ui.Themed so "system" mode
	// follows host appearance reactively.
	targetDark := ui.NewMemo(func() bool {
		switch modeSig.Get() {
		case "light":
			return false
		case "dark":
			return true
		default:
			return c.Theme().Dark
		}
	})
	prog := themeProgress(targetDark, still)
	blendedTokens := ui.NewMemo(func() tokens {
		return mixTokens(prog.Get())
	})
	blendedTheme := ui.NewMemo(func() *ui.Theme {
		return buildUITheme(blendedTokens.Get(), targetDark.Get(), c.Preferences().TextScale)
	})
	sc := &themeScope{
		c:      c,
		tokens: blendedTokens,
		theme:  blendedTheme,
		still:  still,
	}
	registerThemeScope(sc)
	ui.OnCleanup(func() { unregisterThemeScope(sc) })

	ui.Themed(blendedTheme).Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(body)
}

// themedTestRoot wraps a standalone test view in themedRoot with animations off.
func themedTestRoot(mode string, body func()) {
	themedRoot(ui.NewSignal(mode), true, body)
}

// tkPeek returns the current window's tokens without subscribing.
func tkPeek() tokens {
	if sc := themeScopeOf(); sc != nil {
		return sc.tokens.Peek()
	}
	return tokensFor(ui.Untrack(func() bool { return ui.Current().Theme().Dark }))
}

// tokensReader captures the current window's reactive tokens getter at
// component-build time so it is safe to call inside style bindings, memos,
// and dynamic closures even when a signal flushes outside a window turn.
func tokensReader() func() tokens {
	sc := themeScopeOf()
	c := ui.Current()
	return func() tokens {
		if sc != nil {
			return sc.tokens.Get()
		}
		return tokensFor(c.Theme().Dark)
	}
}

// themeReader captures the current window's reactive *ui.Theme getter at
// component-build time so it is safe inside ui.NewMemo and style bindings.
func themeReader() func() *ui.Theme {
	sc := themeScopeOf()
	c := ui.Current()
	return func() *ui.Theme {
		if sc != nil {
			return sc.theme.Get()
		}
		return c.Theme()
	}
}

// bgTok binds a reactive background colour derived from Pail's blended tokens.
func bgTok(fn func(tokens) s.Color) s.Attr {
	read := tokensReader()
	return s.Background(func() s.Color { return fn(read()) })
}

// fgTok binds a reactive text/icon colour derived from Pail's blended tokens.
func fgTok(fn func(tokens) s.Color) s.Attr {
	read := tokensReader()
	return s.TextColor(func() s.Color { return fn(read()) })
}

// borderTok binds a reactive border width and colour derived from Pail's
// blended tokens.
func borderTok(w float32, fn func(tokens) s.Color) s.Attr {
	read := tokensReader()
	return s.Of(s.BorderWidth(w), s.BorderColor(func() s.Color { return fn(read()) }))
}
