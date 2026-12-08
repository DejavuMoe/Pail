package main

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Width breakpoints. Each one collapses below threshold-hysteresis and expands
// again above threshold+hysteresis, so a window being dragged across it does
// not flip the layout back and forth.
const (
	// tbLabelsNeed is the toolbar width, without the room of the window buttons,
	// that the labelled Upload, New folder and Download buttons need beside the
	// icon-only ones, with every selection button showing (a selection and
	// something on the clipboard); narrower toolbars drop the labels. It is
	// measured with the longest labels (the en-XA pseudo-locale, Inter on
	// Linux), so the smallest window always shows icons only
	// (TestToolbarFitsAtItsLabelBreakpointWithEveryButton).
	tbLabelsNeed = 800
	// compactBelow is the center column width under which the path bar drops the
	// text of its toggles.
	compactBelow = 560
	// colsAllNeed and colsFourNeed are the table widths that show all five data
	// columns and the first four, next to the check box column; narrower
	// tables show Name, Size and Modified.
	colsAllNeed  = 720 + checkColW
	colsFourNeed = 560 + checkColW

	hysteresis = 12

	dividerW   = 1  // the line of a Split
	splitMinPn = 40 // a Split keeps this much of either pane (10 spacing units)
)

// breakpoint is one width threshold that remembers which side it is on.
type breakpoint struct {
	at    float32
	below bool
	set   bool
}

// update returns whether w is below the threshold. It changes its answer only
// once w has moved more than hysteresis past the threshold; the first call
// answers by the threshold itself.
func (b *breakpoint) update(w float32) bool {
	switch {
	case !b.set:
		b.below, b.set = w < b.at, true
	case b.below && w > b.at+hysteresis:
		b.below = false
	case !b.below && w < b.at-hysteresis:
		b.below = true
	}
	return b.below
}

// layoutMetrics is what the views need to know about widths, worked out from
// the window size and the pane widths the app holds. Reading the boxes of the
// last frame instead (Element.Bounds) would lay out one frame late during a
// window resize.
type layoutMetrics struct {
	sidebarW  float32 // the sidebar pane as the Split lays it out
	inspW     float32 // the inspector pane, 0 when it is not shown
	barW      float32 // the top bar: everything right of the sidebar
	centerW   float32 // the path bar and table: the main column minus the inspector
	tbCompact bool    // the toolbar drops its labels
	compact   bool    // the path bar drops the text of its toggles
	colTier   int     // 0 all table columns, 1 four, 2 three
}

// layoutIn is what layoutMetrics are computed from.
type layoutIn struct {
	winW            float32
	sidebarW, inspW float32 // the widths asked for (stored, dragged by the user)
	inspector       bool    // the inspector is shown
	barRight        float32 // the room of the window buttons in the top bar
}

// layoutState keeps the breakpoints' memory across resizes.
type layoutState struct {
	toolbar, path, colsAll, colsFour breakpoint
}

func newLayoutState() layoutState {
	return layoutState{
		toolbar:  breakpoint{at: tbLabelsNeed},
		path:     breakpoint{at: compactBelow},
		colsAll:  breakpoint{at: colsAllNeed},
		colsFour: breakpoint{at: colsFourNeed},
	}
}

// fitPane is a Split's first pane for the size asked: the Split keeps
// splitMinPn of either side of its divider.
func fitPane(want, total float32) float32 {
	return max(min(want, total-dividerW-splitMinPn), splitMinPn)
}

// metrics works out the layout for one window size / pane configuration.
func (st *layoutState) metrics(in layoutIn) layoutMetrics {
	var m layoutMetrics
	m.sidebarW = fitPane(in.sidebarW, in.winW)
	m.barW = in.winW - m.sidebarW - dividerW
	m.centerW = m.barW
	if in.inspector {
		first := fitPane(m.barW-dividerW-in.inspW, m.barW)
		m.centerW = first
		m.inspW = m.barW - dividerW - first
	}
	m.tbCompact = st.toolbar.update(m.barW - in.barRight)
	m.compact = st.path.update(m.centerW)
	if st.colsAll.update(m.centerW) {
		m.colTier = 1
		if st.colsFour.update(m.centerW) {
			m.colTier = 2
		}
	} else {
		st.colsFour.update(m.centerW) // keeps its memory while the wider one decides
	}
	return m
}

// splitFx identifies one Split divider on appPanes.
type splitFx struct{}

// splitDragHold is how long after its last move a divider still counts as
// dragged: the Split does not say whether the pointer is still down.
const splitDragHold = 200 * time.Millisecond

// split is ui.Split or ui.SplitVertical, filling the room it is given, with the
// divider colours of the design (BorderStrong at hover, TextSubtle while
// dragged or with the keyboard on it) instead of Accent and Focus. The panes are built under the real theme via
// ui.Themed so zero c.SetTheme calls happen inside the view body.
func (a *app) split(_ *splitFx, vertical bool, sizeSig *ui.Signal[float32], first, second func()) *ui.SplitElement {
	c := ui.Current()
	dragging := ui.NewSignal(false)
	var cancelHold func()
	ui.OnCleanup(func() {
		if cancelHold != nil {
			cancelHold()
			cancelHold = nil
		}
	})
	seen := false
	ui.Watch(sizeSig.Get, func(_, _ float32) {
		if !seen {
			seen = true
			return
		}
		dragging.Set(true)
		if cancelHold != nil {
			cancelHold()
		}
		cancelHold = c.After(splitDragHold, func() {
			cancelHold = nil
			dragging.Set(false)
		})
	})

	readTheme := themeReader()
	readTok := tokensReader()
	realThemeMemo := ui.NewMemo(func() *ui.Theme {
		return readTheme()
	})
	splitThemeMemo := ui.NewMemo(func() *ui.Theme {
		base := readTheme()
		k := readTok()
		th := *base
		// The divider's focus ring is a line the length of the window: neutral,
		// as the line of a drag is.
		th.Focus = k.TextSubtle
		if dragging.Get() {
			th.Accent = k.TextSubtle
		} else {
			th.Accent = k.BorderStrong
		}
		return &th
	})

	under := func(fn func()) func() {
		return func() {
			ui.Themed(realThemeMemo).Style(
				s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
				s.Background(s.Transparent),
			).Children(fn)
		}
	}

	var sp *ui.SplitElement
	ui.Themed(splitThemeMemo).Style(
		s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0),
		s.Background(s.Transparent),
	).Children(func() {
		if vertical {
			sp = ui.SplitVertical(sizeSig, under(first), under(second))
		} else {
			sp = ui.Split(sizeSig, under(first), under(second))
		}
		sp.Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	})
	return sp
}
