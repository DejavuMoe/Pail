package main

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Motion. A change of state is committed in the
// frame it happens: the text, the weight, the icon and the layout of the new
// state are all there, and nothing waits for an animation. What eases is what
// shows where the state went, and none of it moves a text or the layout:
//
//   - the mark of the current item travels to it from the one before
//     (arrive): the raised thumb of a segmented control, the fill of a row in
//     a list of sections or in the sidebar, the underline of a tab, the ring
//     of a picture in Settings; a switch's knob slides (slideTo);
//   - colours cross-fade: the whole window as the theme or its palette changes
//     (themeProgress), a switch's track as it turns on (fadeTo);
//   - an overlay coming in (dialog and its scrim, command palette, select
//     popup, menu, submenu, popover, toast) fades in where it rests (fadeIn);
//     nothing scales or slides, and it goes at once when it closes;
//   - the fill of a progress bar does not move over time: it snaps to each
//     report (an ease that the next report interrupts never settles, and the
//     window would draw for as long as a transfer runs);
//   - a page travels to the section chosen from its list of sections
//     (glideTo), so that where it went is seen.
//
// Hover and press fills, the selection of rows, check boxes, panels opening
// and counts show at once: they answer the pointer, and an answer that eases
// reads as lag.
//
// Marks travel at paint time via LivePose so they stay smooth over a large
// table with zero view rebuilds; fades are declared transitions (ui.Animate)
// that MyGo plays on the element itself. With the system's "reduce motion"
// preference nothing travels: marks and knobs are at their place at once, the
// page is at its section at once, and only the fades of colour and opacity
// remain. TestOnlyTheTokenMoves keeps every other file from animating.

// The three tokens. baseAnim brings an overlay in and carries the page;
// moveAnim carries a mark, and starts faster because it answers
// a click; tintAnim changes a colour.
const (
	durBase = 250 * time.Millisecond
	durMove = 220 * time.Millisecond
	durTint = 180 * time.Millisecond
)

// easeOut is CSS ease-out, a quick start that settles softly. easeMove leaves
// at once and spends most of its time arriving, as a thing set down by hand.
var (
	easeOut  = ui.CubicBezier(0, 0, 0.58, 1)
	easeMove = ui.CubicBezier(0.2, 0, 0, 1)
)

var (
	baseAnim = ui.Animation{Duration: durBase, Ease: easeOut}
	fadeAnim = ui.Animation{Duration: durBase, Ease: easeOut, NonMotion: true}
	moveAnim = ui.Animation{Duration: durMove, Ease: easeMove}
	// Oklab keeps two colours of unlike lightness from meeting in a muddy
	// middle, which is what a light theme turning dark would pass through.
	tintAnim = ui.Animation{Duration: durTint, Ease: easeOut, Oklab: true, NonMotion: true}
)

// isStill reports whether animations are disabled for the current window
// (either for this frame via Context.DisableAnimations or permanently via
// themedRoot's still flag).
func isStill() bool {
	return ui.Current().Instant() || themeStill()
}

// themeProgress drives the 0..1 Oklab cross-fade progress between lightTokens
// and darkTokens over tintAnim (180ms, NonMotion). When still is true it jumps
// immediately with zero frames requested.
func themeProgress(targetDark *ui.Memo[bool], still bool) *ui.Animated {
	val := func() float32 {
		if targetDark.Get() {
			return 1
		}
		return 0
	}
	if still {
		a := ui.NewAnimated(ui.Untrack(val), tintAnim)
		ui.Watch(val, func(v, _ float32) { a.Jump(v) })
		return a
	}
	return ui.AnimateTo(val, tintAnim)
}

// countText is a count in the secondary size and colour col, with digits of
// equal width so that a changing number does not move what stands next to it.
func countText[V ui.StringValue](key string, v V, col s.Color) ui.Element {
	el := ui.Text(v).Style(
		s.FontSize(sizeSecondary), s.TextColor(col),
		s.SingleLine(true), s.FontFeatures("tnum"),
	)
	if key != "" {
		el.Key(key)
	}
	return el
}

// playAnim returns an Animated value that plays once from from to to along a
// and holds to at rest, without writing a signal in a view's body.
func playAnim(from, to float32, a ui.Animation) *ui.Animated {
	return ui.Keyframes(
		[]ui.Keyframe{
			{At: 0, Value: from},
			{At: a.Duration, Value: to, Ease: a.Ease},
		},
		ui.KeyframeOptions{NonMotion: a.NonMotion},
	)
}

// overlayIn is how an overlay comes in, declared: it enters from transparent
// where it rests (s.Enter) and its opacity alone animates over fadeAnim (250ms,
// NonMotion, so reduce motion keeps it); it leaves at once (a negative
// ExitDuration: no Exit pose, no frames after it closes). The window's
// DisableAnimations (still) shows it at rest.
var overlayIn = s.Of(
	s.Enter(s.Opacity(0)),
	ui.Animate(&ui.Transition{Animation: fadeAnim, Opacity: true, ExitDuration: -1}),
)

// tintFade animates a fill's opacity bound to a state over tintAnim (180ms,
// NonMotion): a switch's track as it turns on and off.
var tintFade = ui.Animate(&ui.Transition{Animation: tintAnim, Opacity: true})

// fadeIn fades el, an overlay, in where it rests (overlayIn). el is what
// appears: the root of its layer, as an Enter plays on the element inserted.
func fadeIn(el ui.Element) ui.Element {
	if isStill() {
		return el
	}
	return el.Style(overlayIn)
}

// glideTo scrolls the container st tracks until y is at its top, over baseAnim:
// the answer to choosing a section from a list of sections. st.Scrolling() says
// that it is on its way; the user scrolling stops it, and with reduced motion
// or still mode it is there at once.
func glideTo(st *ui.ScrollState, y float32) {
	if isStill() {
		st.ScrollTo(st.X(), y)
		return
	}
	st.ScrollTo(st.X(), y, baseAnim)
}

// modalLayer shows a modal dialog built on ui.DialogBase (backdrop takes
// outside presses and Escape, traps keyboard focus and restores it on close).
// The scrim, and the panel in it, fade in over fadeAnim (overlayIn) and close
// at once in the frame open becomes false.
func modalLayer(key string, open *ui.Signal[bool], scrim s.Color, fn func(backdrop, panel ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Key("scrim:" + key)
		if scrim.IsSet() {
			backdrop.Style(s.Background(scrim))
		}
		fadeIn(backdrop)
		panel.Key("modal:" + key)
		fn(backdrop, panel)
	})
}

// markReach is how far a mark travels. To an item farther off than this it
// does not cross the window: it is there at once.
const markReach = 320

type markKey struct{}

// markGroup holds the shared travel state for one group of items (the segments
// of a control, the rows of a list of sections or the sidebar, the tabs of a
// strip, the theme picture cards in Settings). Zero value is ready to use.
type markGroup struct {
	activeID   any
	activeItem ui.Element
	activeMark *activeMarkState
	hasPrev    bool
	prevRect   ui.Rect
	leftAt     time.Time
}

// newMarkGroup returns a fresh markGroup for a group of items.
func newMarkGroup() *markGroup { return &markGroup{} }

type activeMarkState struct {
	base   ui.Rect // LayoutBounds of activeItem when animation started
	d      ui.Rect // initial delta (from - to)
	ax, ay *ui.Animated
	prog   *ui.Animated
}

func (m *activeMarkState) visualRect(fallback ui.Rect) ui.Rect {
	base := m.base
	if base.W == 0 {
		base = fallback
	}
	if m.prog != nil {
		a := m.prog.Peek()
		return ui.Rect{
			X: base.X + m.d.X*a,
			Y: base.Y + m.d.Y*a,
			W: base.W + m.d.W*a,
			H: base.H + m.d.H*a,
		}
	}
	var ox, oy float32
	if m.ax != nil {
		ox = m.ax.Peek()
	}
	if m.ay != nil {
		oy = m.ay.Peek()
	}
	return ui.Rect{X: base.X + ox, Y: base.Y + oy, W: base.W, H: base.H}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// arrive mounts the active indicator inside item while active() is true and
// animates it from the previously active item in g over moveAnim.
//
// Between items of equal size, travel runs purely at paint time via LivePose
// (zero layout, zero restyle, zero frames at rest). Between items of unlike
// sizes (such as segmented control options of different widths), the box eases
// both position and size smoothly over moveAnim. Jumps exceeding markReach,
// transitions from an empty group, ReduceMotion, and still mode snap at once.
func arrive(g *markGroup, id any, active func() bool, item ui.Element, styleFn func(mark ui.Element)) {
	c := ui.Current()
	still := themeStill()
	ui.Show(active, func() {
		now := c.Now()
		to := item.LayoutBounds()
		var from ui.Rect
		hasFrom := false
		switch {
		case g.activeMark != nil && g.activeID != id:
			cur := g.activeItem.LayoutBounds()
			if cur.W > 0 {
				g.activeMark.base = cur
			}
			from = g.activeMark.visualRect(cur)
			hasFrom = from.W > 0
		case g.hasPrev && g.leftAt == now:
			from = g.prevRect
			hasFrom = from.W > 0
		}

		st := &activeMarkState{base: to}
		reduce := ui.Untrack(func() bool { return c.Preferences().ReduceMotion })
		var markAttrs []s.Attr
		if hasFrom && to.W > 0 && !still && !c.Instant() && !reduce {
			d := ui.Rect{
				X: from.X - to.X, Y: from.Y - to.Y,
				W: from.W - to.W, H: from.H - to.H,
			}
			cx, cy := d.X+d.W/2, d.Y+d.H/2
			if abs32(cx) <= markReach && abs32(cy) <= markReach &&
				(abs32(d.X) >= 0.5 || abs32(d.Y) >= 0.5 || abs32(d.W) >= 0.5 || abs32(d.H) >= 0.5) {
				st.d = d
				if abs32(d.W) < 0.5 && abs32(d.H) < 0.5 {
					var pose ui.AnimatedPose
					if abs32(d.X) >= 0.5 {
						st.ax = playAnim(d.X, 0, moveAnim)
						pose.X = st.ax
					}
					if abs32(d.Y) >= 0.5 {
						st.ay = playAnim(d.Y, 0, moveAnim)
						pose.Y = st.ay
					}
					markAttrs = append(markAttrs, s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), ui.LivePose(pose))
				} else {
					st.prog = playAnim(1, 0, moveAnim)
					p := st.prog
					markAttrs = append(markAttrs,
						s.Left(func() float32 { return d.X * p.Get() }),
						s.Top(func() float32 { return d.Y * p.Get() }),
						s.Right(func() float32 { return -(d.X + d.W) * p.Get() }),
						s.Bottom(func() float32 { return -(d.Y + d.H) * p.Get() }),
					)
				}
			}
		}
		if len(markAttrs) == 0 {
			markAttrs = []s.Attr{s.Left(0), s.Top(0), s.Right(0), s.Bottom(0)}
		}

		g.activeID = id
		g.activeItem = item
		g.activeMark = st
		g.hasPrev = false

		ui.OnCleanup(func() {
			if g.activeMark == st {
				cur := item.LayoutBounds()
				if cur.W > 0 {
					st.base = cur
				}
				vr := st.visualRect(cur)
				if vr.W > 0 {
					g.prevRect = vr
					g.hasPrev = true
					g.leftAt = c.Now()
				}
				g.activeID = nil
				g.activeItem = ui.Element{}
				g.activeMark = nil
			}
		})

		// PassThrough finds the hover again as it is set, which can show a
		// tooltip: a write. Bound to active (true here), it is set in the
		// binding's apply, not in this body, which a list's row runs as the
		// list lays out with the pointer already over it.
		mark := ui.Box().Key(markKey{}).Style(s.Position(s.Absolute)).Style(markAttrs...).PassThrough(active)
		styleFn(mark)
	})
}

// tabIndicator is the 2px Accent underline pinned to the bottom of tab while
// active() is true, travelling from the previously active tab in g.
func tabIndicator(g *markGroup, id any, active func() bool, tab ui.Element) {
	arrive(g, id, active, tab, func(m ui.Element) {
		m.Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
				s.Height(2), s.Background(s.Palette.Accent),
			).PassThrough(true)
		})
	})
}

// rowMark is the ActiveFill behind the current row of a list (the sidebar, a
// list of sections), built inside row as its first child: the neutral fill of
// a menu's cursor row, so that what is current looks the same everywhere. The
// row adds the second cue (Text in place of TextMuted). The active row goes
// under its neighbours (ZIndex -1) and the fill under the row's own content, so
// it passes under every label on its way.
func rowMark(g *markGroup, id any, active func() bool, row ui.Element) {
	row.Style(s.When(active, s.ZIndex(-1)))
	arrive(g, id, active, row, func(m ui.Element) {
		m.Style(s.ZIndex(-1), s.Radius(RadiusControl), s.Background(ldActiveFill))
	})
}

// ringMark is the 2px Accent outline around the active picture card in
// Settings, drawn 1px outside the card's 1px border so it covers it cleanly.
func ringMark(g *markGroup, id any, active func() bool, item ui.Element) {
	item.Style(s.When(active, s.ZIndex(1)))
	arrive(g, id, active, item, func(m ui.Element) {
		m.Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Left(-1), s.Top(-1), s.Right(-1), s.Bottom(-1),
				s.Radius(RadiusControl), s.BorderWidth(2), s.BorderColor(s.Palette.Accent),
			).PassThrough(true)
		})
	})
}

// slideTo moves el horizontally to x() over moveAnim at paint time via
// LivePose. Under ReduceMotion or still mode it snaps immediately.
func slideTo(el ui.Element, x func() float32) ui.Element {
	if isStill() {
		return el.Style(ui.LivePose(func() s.Transform { return s.Transform{X: x()} }))
	}
	ax := ui.AnimateTo(x, moveAnim)
	return el.Style(ui.LivePose(ui.AnimatedPose{X: ax}))
}

// fadeTo shows or hides el (a fill laid over another colour) by fading its
// opacity, bound to shown, over tintAnim (tintFade). Under ReduceMotion the
// fade remains (NonMotion); under still mode it snaps immediately.
func fadeTo(el ui.Element, shown func() bool) ui.Element {
	return el.Style(s.Opacity(func() float32 { return b2f(shown()) }), tintFade)
}
