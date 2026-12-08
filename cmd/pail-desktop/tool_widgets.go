package main

import (
	"reflect"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Widgets shared by the tool views (rules, MIME, multipart, CloudFront, sync).

// tableThemeMemo derives a reactive *ui.Theme for tables: ActiveFill as Accent
// (the fill of a chosen row, with Text on it: neutral, as the current row of
// the sidebar; the row's Accent check box is its second cue), 8 spacing units
// (30px) per row, and secondary text size. When edges is false (the object table), Border is transparent so
// column resize edges do not show at rest; tableHeaderLine draws the header's
// 1px bottom hairline instead.
func tableThemeMemo(edges bool) *ui.Memo[*ui.Theme] {
	readTok := tokensReader()
	readTheme := themeReader()
	return ui.NewMemo(func() *ui.Theme {
		k := readTok()
		rowTheme := *readTheme()
		if !edges {
			rowTheme.Border = s.Transparent
		}
		rowTheme.Accent, rowTheme.AccentText = k.ActiveFill, k.Text
		rowTheme.Spacing = tableSpacing
		rowTheme.FontSize = sizeSecondary
		return &rowTheme
	})
}

// themedTable wraps body in a reactive ui.Themed container configured for Pail
// tables (ActiveFill highlight, 30px row height, 12px cells).
func themedTable(edges bool, body func()) ui.Element {
	return ui.Themed(tableThemeMemo(edges)).Style(
		s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Background(s.Transparent),
	).Children(body)
}

// toolTable builds a MyGo ui.Table of a tool's rows inside Pail's table theme
// (30px rows, ActiveFill highlight, 12px cells) and returns the
// *ui.TableElement for chaining .Select, .SelectMany, .Label, etc. items
// returns the tool's immutable snapshot of rows, key a row's stable key (the
// selection's), cell a row's cell, label (when not nil) its name for screen
// readers.
//
// Every tool table is a ui.Table[any, string] of stableRows: one instantiation
// of the table and its list for all of them, rather than one per row type,
// which would each add some 150 KB of code and metadata to the program.
func toolTable[T any](items func() []T, key func(T) string, cols []ui.TableColumn, cell func(item T, col int), label func(T) string) *ui.TableElement[any, string] {
	rows := stableRows(items, key, func(a, b T) bool { return reflect.DeepEqual(a, b) })
	tb := anyTable(rows, func(r any) string { return key(*r.(*T)) }, cols, func(r any, col int) { cell(*r.(*T), col) })
	if label != nil {
		tb.RowLabel(func(r any) string { return label(*r.(*T)) })
	}
	return tb
}

// stableRows returns the rows of a ui.List or ui.Table of anys over items, a
// snapshot keyed by key: a row is a *T into the snapshot, the same pointer
// while its value stays the same (same), so a new snapshot makes again only
// the rows that changed, as a list of T values would. A snapshot is not changed
// in place: the same one again gives the same rows. Call the result tracked, as
// the list does.
func stableRows[T any](items func() []T, key func(T) string, same func(a, b T) bool) func() []any {
	var (
		last    map[string]*T
		lastSnp []T
		lastOut []any
	)
	return func() []any {
		snap := items()
		if len(snap) == len(lastSnp) && (len(snap) == 0 || &snap[0] == &lastSnp[0]) && lastOut != nil {
			return lastOut
		}
		next := make(map[string]*T, len(snap))
		out := make([]any, len(snap))
		for i := range snap {
			k := key(snap[i])
			p := last[k]
			if p == nil || !same(*p, snap[i]) {
				p = &snap[i]
			}
			next[k], out[i] = p, p
		}
		last, lastSnp, lastOut = next, snap, out
		return out
	}
}

// keyedRows is ui.ForStore over the stableRows of items, keyed by key: a row is
// made once per key, with its item as it was then (first) and item, which,
// read tracked, wakes it as its item changes. Every such list shares the one
// ui.ForStore of anys, rather than a ForStore and the stores of its rows for
// each type of item, some 40 KB of program each.
func keyedRows[T any](items func() []T, key func(T) string, row func(first T, item func() T)) {
	rows := stableRows(items, key, func(a, b T) bool { return reflect.DeepEqual(a, b) })
	ui.ForStore(rows, func(r any) string { return key(*r.(*T)) }, func(s *ui.Store[any]) {
		row(*s.Peek().(*T), func() T { return *s.Get().(*T) })
	})
}

// anyTable is toolTable's one ui.Table.
func anyTable(rows func() []any, key func(any) string, cols []ui.TableColumn, cell func(row any, col int)) *ui.TableElement[any, string] {
	var tb *ui.TableElement[any, string]
	themedTable(true, func() {
		tb = ui.Table(rows, key, cols, cell).RowHeight(tableRowH)
		tb.Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
		quietRows(tb.Rows.Element)
		tb.Rows.RowStyle(rowHover())
		tb.HeaderCell(func(cell ui.Element, _ int) { ringInside(cell) })
	})
	return tb
}

// quietRows turns off the focus ring of a table's rows: the table clips it to
// a stray line under the header, and the chosen rows say where the keys are.
func quietRows(rows ui.Element) { rows.FocusRing(false) }

// rowHover is the RowStyle of a table: the row under the pointer fills with
// SurfaceHover (MyGo 1.0 paints no hover fill of its own). A chosen row is
// ActiveFill, the pointer over it or not and the table focused or not: Checked,
// declared after Hover, takes over from both Hover and MyGo's SurfacePressed.
func rowHover() s.Attr {
	return s.Of(
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(s.Palette.Accent)),
	)
}

// tableHeaderLine is the 1px line under a table's header, for a table built
// without the theme's Border (themedTable(false, ...)): it spans the table's
// width.
func tableHeaderLine() {
	ui.Box().Key("headline").Style(
		s.Position(s.Absolute), s.Top(tableHeaderH), s.Left(0), s.Right(0), s.Height(1),
		s.Background(s.Palette.Border),
	).PassThrough(true)
}

// textAreaBox is a multi-line field styled like inputBox.
func textAreaBox(value *ui.Signal[string], label, placeholder string, height float32, o inputOpts) *ui.TextAreaElement {
	box := ui.Column().Key("tabox:"+label).Style(
		s.Height(height), s.Padding(6, 8), s.Radius(RadiusControl),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.FocusWithin(s.BorderColor(s.Palette.Focus)),
		s.Invalid(s.BorderColor(s.Palette.Danger)),
		s.Disabled(s.Opacity(0.5)),
	)
	if o.invalidFn != nil {
		box.Invalid(o.invalidFn)
	} else if o.invalid {
		box.Invalid(true)
	}
	if o.disabledFn != nil {
		box.Disabled(o.disabledFn)
	} else if o.disabled {
		box.Disabled(true)
	}
	var in *ui.TextAreaElement
	box.Children(func() {
		in = ui.TextAreaBase(value).Placeholder(placeholder)
		if o.disabledFn != nil {
			in.Disabled(o.disabledFn).DimDisabled(false)
		} else if o.disabled {
			in.Disabled(true).DimDisabled(false)
		}
		in.Key("ta:"+label).Label(label).Style(s.FontSize(sizeBody), s.Grow(1), s.MinHeight(0))
		if o.mono {
			mono(in.Element)
		}
	})
	return in
}

// selectNone is selectBox for a value that may be "" (the none choice).
// MyGo 1.0 SelectBase handles "" natively as a comparable string option.
func selectNone(label string, value *ui.Signal[string], opts []choice, width float32) ui.Element {
	return selectBox(label, value, opts, width)
}

// paneBar is the 40px strip above a list or table: ghost buttons on the left.
func paneBar(key string, children func()) {
	ui.Row().Key(key).Style(s.Height(40), s.Padding(0, 8), s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(children)
}

// paneCreate is the create action of a list header: a ghost button with the
// plus icon and a visible label. Every tool's list header starts with one.
func paneCreate[L, T ui.StringValue](label L, tip T) ui.Element {
	return ghostButton(icons.Get("plus"), label, tip, false)
}

// paneIcon is any other action of a list header: an icon-only ghost button
// (28x28) with a Tooltip; label is its name for assistive technology.
func paneIcon[L, T ui.StringValue](icon string, label L, tip T, disabled bool) ui.Element {
	return ghostButton(icons.Get(icon), "", tip, disabled).Label(label)
}

// footerBar is the 48px action strip under a form, with a hairline above it.
func footerBar(key string, children func()) {
	ui.Row().Key(key).Style(
		s.Height(48), s.Padding(0, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0),
	).Children(children)
}

// cell wraps a form field so that it shares a Row evenly with its siblings.
func cell(key string, children func()) {
	ui.Box().Key(key).Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(children)
}

// chip is a small summary tag: an icon and a 12px label. col tints both; it
// has a 1px Border outline, or a Danger wash when danger is set.
func chip(icon, text string, col s.Color, danger bool) {
	edge := s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	if danger {
		edge = s.Background(s.Palette.Danger.Alpha(0.10))
	}
	ui.Row().Key("chip:"+icon+text).Style(
		s.Height(24), s.Padding(0, 8), s.Gap(6), s.Radius(RadiusControl),
		s.Align(s.Center), s.NoShrink(true), edge,
	).Children(func() {
		ui.Icon(icons.Get(icon)).Style(s.FontSize(12), s.TextColor(col))
		ui.Text(text).Style(s.FontSize(sizeSecondary), s.TextColor(col), s.SingleLine(true))
	})
}

// toolListRow is the frame of a row in a tool's left-hand list: 8px outside,
// 12px inside, ActiveFill when chosen, as the sidebar's current row (a row with
// an icon steps it up to Text, as syncRow does). Returns the row for
// .OnClick(...).
func toolListRow[B ui.BoolValue](key string, on B) ui.Element {
	return ringInside(ui.Row().Key(key).Checked(on).Style(
		s.Margin(0, 8), s.Padding(8, 12), s.Gap(8), s.Radius(RadiusControl), s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(ldActiveFill)),
	))
}

// paneScroll is the scrolling body of a pane: it takes the height left and
// keeps its bar 2px in from the right edge.
func paneScroll(children func()) {
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).ScrollbarInsets(s.Pad(0, 2, 0, 0)).Children(children)
}

// toolListScroll is the scrolling list of a tool's left pane: rows 2px apart,
// 8px of room under the last one.
func toolListScroll(rows func()) {
	paneScroll(func() {
		ui.Column().Style(s.Gap(2), s.Padding(0, 0, 8, 0)).Children(rows)
	})
}

// testStrip is the 48px strip at the foot of a tool where a draft is tried
// out: a hairline above, a 12px / 600 title with its "?", then body.
func testStrip(title, help string, body func()) {
	ui.Row().Style(
		s.Height(48), s.Padding(0, 16), s.Gap(12), s.Align(s.Center), s.NoShrink(true),
		s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		labelHelp(help, func() ui.Element {
			return ui.Text(title).Style(s.FontSize(sizeSecondary), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		body()
	})
}

// toolPane is a fixed-width left pane with a hairline on its right.
func toolPane(key string, w float32, children func()) {
	ui.Column().Key(key).Style(
		s.Width(w), s.NoShrink(true), s.MinHeight(0),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 1, 0, 0),
	).Children(children)
}

// onAnswer calls apply, on the UI thread, with each answer of r as it lands
// (and with its error, which a viewAsync hands over as a value). It is how a
// tool keeps what a read brought in its own store: the store is what the view
// binds to, the read is how it got there, and a superseded or unmounted read
// never gets here.
func onAnswer[T any](r viewRead[T], apply func(T, error)) {
	onLanding(r.x, func(v any, err error) {
		t, _ := v.(T)
		apply(t, err)
	})
}

// onLanding is onAnswer's watch, the same for every kind of answer.
func onLanding(x *ui.Async[answer], apply func(any, error)) {
	ui.Watch(func() uint64 { return x.Get().n }, func(uint64, uint64) {
		l := x.Peek()
		apply(l.val, l.err)
	})
}

// fetching reports, tracked, whether r is fetching for a key that changed
// while it still shows the answer of the last (a refresh is quiet). It holds
// its binding until r has a first answer, so ask it only once one landed.
func fetching[T any](r viewRead[T]) bool {
	return ui.IsPending(func() { r.value() })
}

// boundResultLine is resultLine whose message is bound: an icon and a line of
// text that says what msg says now.
func boundResultLine(icon string, col s.Color, msg func() string) {
	ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(s.FontSize(14), s.TextColor(col), s.NoShrink(true), s.Margin(1, 0, 1, 0))
		ui.Text(msg).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
	})
}
