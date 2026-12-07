package main

import (
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// kvItem is one editable key/value pair of the metadata or tag lists. Existing
// items keep the value they were loaded with so that the edit can tell what
// changed; mixed means the selected objects do not agree on it. id tells the
// pairs apart for as long as the list lives: a row keeps its text field while
// the pairs around it come and go (kvList).
type kvItem struct {
	id       int
	key, val string
	baseVal  string
	mixed    bool
	isNew    bool
	touched  bool // the value was replaced
	removed  bool
}

// kvSeq numbers the pairs of all lists (UI thread only).
var kvSeq int

func newKVID() int {
	kvSeq++
	return kvSeq
}

func kvItemID(it kvItem) int { return it.id }

// changed reports whether the item differs from what was loaded.
func (it kvItem) changed() bool {
	if it.isNew {
		return strings.TrimSpace(it.key) != ""
	}
	return it.removed || it.touched
}

func anyChanged(items []kvItem) bool {
	for _, it := range items {
		if it.changed() {
			return true
		}
	}
	return false
}

// kvOpts tune kvList.
type kvOpts struct {
	prefix   string // element and edit ids
	editable func() bool
	maxItems int // 0: unlimited
	keyHint  func() string
	addLabel func() string
	errOf    func(items []kvItem, it kvItem) string // a message under a pair, "" for none
	onChange func()                                 // optional callback invoked whenever items change
}

// editSpec describes one label-over-value row in editRow. What changes with the
// form is a function the row reads in its bindings; the row itself is made once.
type editSpec struct {
	key         string // element key and edit id
	label       string
	labelMono   bool
	strike      bool
	value       func() string
	help        func() string // the "?" after the label ("" for none)
	placeholder func() string // shown in TextSubtle when value is empty
	changed     func() bool
	editable    func() bool
	mono        bool
	draft       func() string // the text an edit starts from
	err         func() string
	actions     []rowAction
	onCommit    func(string) // called when an inline edit is committed
}

// rowAction is an icon button of a row's label line; show says when it is there.
type rowAction struct {
	icon  string
	label func() string
	show  func() bool
	run   func()
}

func always() bool { return true }

// boundHelp is helpIcon whose tip follows the language.
func boundHelp(tip func() string) ui.Element {
	b := ui.ButtonBase().Label(tip).Tooltip(tip).Group().Style(
		s.Width(helpHitSize), s.Height(helpHitSize), s.Radius(helpHitSize/2),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Cursor(s.CursorDefault),
	)
	return b.Children(func() {
		ui.Icon(iconOf("circle-help")).Style(
			s.FontSize(helpIconSize),
			s.TextColor(ldTextSubtle),
			s.GroupHover(s.TextColor(s.Palette.TextMuted)),
			s.GroupFocusWithin(s.TextColor(s.Palette.TextMuted)),
		)
	})
}

// boundLabelHelp is labelHelp whose tip follows the language.
func boundLabelHelp(help func() string, label func() ui.Element) {
	ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		label()
		boundHelp(help)
	})
}

// boundIconButton is iconButton whose name and tip follow the language.
func boundIconButton(icon string, label func() string) ui.Element {
	b := iconButton(iconOf(icon), label())
	b.Label(label)
	b.Tooltip(label)
	return b
}

// editRow draws one label-over-value row. The label line carries the row's
// action icons; the value is click-to-edit and calls spec.onCommit on commit.
func editRow(e *inlineEdit, spec editSpec) {
	editing := e.is(spec.key)
	editable := spec.editable
	if editable == nil {
		editable = func() bool { return false }
	}
	edit := func() string { return locales.KveditEdit(spec.label) }
	ui.Column().Key(spec.key).Style(s.Gap(1)).Children(func() {
		ui.Row().Style(s.Height(24), s.Gap(2), s.Align(s.Center)).Children(func() {
			// The label and its "?" share one growing box. The label itself must
			// not Grow: that also sets a 0 basis, which freezes a single-line text
			// (whose min-content is 0) at no width, leaving only an ellipsis.
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				l := tipIfCut(ui.Text(spec.label).Style(secondaryText, shrinkLine), spec.label)
				if spec.labelMono {
					mono(l)
				}
				if spec.strike {
					l.Style(s.Strikethrough(true))
				}
				if spec.help != nil {
					boundHelp(spec.help)
				}
			})
			ui.Show(func() bool { return !editing() }, func() {
				ui.Show(editable, func() {
					boundIconButton("pencil", edit).OnClick(func() {
						e.start(spec.key, spec.draft())
					})
				})
				for _, act := range spec.actions {
					act := act
					show := act.show
					if show == nil {
						show = always
					}
					ui.Show(show, func() {
						boundIconButton(act.icon, act.label).OnClick(func() {
							act.run()
						})
					})
				}
			})
		})
		ui.Show(editing, func() {
			invalid := func() bool { return spec.err != nil && spec.err() != "" }
			inlineInput(e, spec.label, ui.Untrack(spec.placeholder), inputOpts{mono: spec.mono, invalidFn: invalid}, func(draft string, keep bool) {
				e.stop()
				if keep && spec.onCommit != nil {
					spec.onCommit(draft)
				}
			})
		}, func() {
			text := func() string {
				if v := spec.value(); v != "" {
					return v
				}
				return spec.placeholder()
			}
			subtle := func() bool { return spec.value() == "" && !spec.changed() }
			b := valueButton(spec.key+":v", text, subtle, spec.mono, editable, edit)
			b.OnClick(func() {
				e.start(spec.key, spec.draft())
			})
		})
		if spec.err != nil {
			ui.Show(func() bool { return spec.err() != "" }, func() {
				ui.Text(spec.err).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			})
		}
	})
}

// kvList draws the rows of items and the "Add" button. A row is made once for a
// pair and follows it as it changes: a pair that is edited, or whose neighbour
// is read afresh, keeps its text field, caret and draft.
func kvList(e *inlineEdit, items *ui.Store[[]kvItem], o kvOpts) {
	e.init()
	ui.Column().Key(o.prefix + "list").Style(s.Gap(8)).Children(func() {
		ui.Show(items.Select(func(l *[]kvItem) bool { return len(*l) == 0 }), func() {
			mutedText(locales.CommonNone())
		})
		ui.ForStore(items, kvItemID, func(row *ui.Store[kvItem]) {
			kvRowView(e, items, row, o)
		})
		if o.editable == nil {
			return
		}
		ui.Show(o.editable, func() {
			add := ghostButton(iconOf("plus"), o.addLabel, o.addLabel, false).
				Disabled(items.Select(func(l *[]kvItem) bool { return o.maxItems > 0 && len(*l) >= o.maxItems })).
				Style(s.AlignSelf(s.Start))
			add.OnClick(func() {
				it := kvItem{id: newKVID(), isNew: true}
				items.Update(func(l *[]kvItem) { *l = append(*l, it) })
				e.start(o.prefix+strconv.Itoa(it.id)+"k", "")
				if o.onChange != nil {
					o.onChange()
				}
			})
		})
	})
}

// kvRowKind is the shape of a pair's row: the key still to be typed, a pair
// marked for removal, or the usual label over value.
type kvRowKind int

const (
	kvRowNewKey kvRowKind = iota
	kvRowRemoved
	kvRowPlain
)

// kvRowView is the row of one pair.
func kvRowView(e *inlineEdit, items *ui.Store[[]kvItem], row *ui.Store[kvItem], o kvOpts) {
	id0 := row.Peek().id
	id := o.prefix + strconv.Itoa(id0)
	changed := func() {
		if o.onChange != nil {
			o.onChange()
		}
	}
	editable := o.editable
	if editable == nil {
		editable = func() bool { return false }
	}
	kind := row.Select(func(it *kvItem) kvRowKind {
		switch {
		case it.isNew && it.key == "":
			return kvRowNewKey
		case it.removed:
			return kvRowRemoved
		}
		return kvRowPlain
	})
	// The row for a pair that is only being named.
	ui.DynamicOn(kind.Get, func(k kvRowKind) {
		switch k {
		case kvRowNewKey:
			// A new pair: the key is typed first, then its value.
			ui.Show(editable, func() {
				ui.Column().Key(id).Style(s.Gap(1)).Children(func() {
					ui.Text(func() string { return locales.KveditNew(o.keyHint()) }).Style(
						s.FontSize(sizeSecondary),
						fgTok(func(k tokens) s.Color { return k.TextSubtle }),
						s.Height(24),
					)
					hint := o.keyHint() // said once, shown twice: both follow the language
					inlineInput(e, hint, hint, inputOpts{mono: true}, func(draft string, keep bool) {
						e.stop()
						key := strings.TrimSpace(draft)
						if keep && key != "" {
							row.Update(func(it *kvItem) { it.key = key })
							e.start(id, "")
						} else {
							items.Update(func(l *[]kvItem) { *l = removeKV(*l, id0) })
						}
						changed()
					})
				})
			})
		case kvRowRemoved:
			keyOf := row.Select(func(it *kvItem) string { return it.key })
			editRow(e, editSpec{
				key:         id,
				label:       keyOf.Peek(),
				labelMono:   true,
				strike:      true,
				value:       func() string { return locales.KveditRemoved() },
				placeholder: func() string { return "" },
				changed:     func() bool { return false },
				actions: []rowAction{{
					icon:  "undo-2",
					label: func() string { return locales.KveditKeep(keyOf.Peek()) },
					run: func() {
						row.Update(func(it *kvItem) { it.removed = false })
						changed()
					},
				}},
			})
		default:
			key := row.Peek().key
			shown := row.Select(func(it *kvItem) string {
				if it.mixed && !it.touched {
					return ""
				}
				return it.val
			})
			var acts []rowAction
			acts = append(acts, rowAction{
				icon:  "x",
				label: func() string { return locales.KveditRemove(key) },
				show:  editable,
				run: func() {
					if row.Peek().isNew {
						items.Update(func(l *[]kvItem) { *l = removeKV(*l, id0) })
					} else {
						row.Update(func(it *kvItem) { it.removed = true })
					}
					changed()
				},
			})
			errMemo := ui.NewMemo(func() string {
				if o.errOf == nil {
					return ""
				}
				return o.errOf(items.Get(), row.Get())
			})
			editRow(e, editSpec{
				key:       id,
				label:     key,
				labelMono: true,
				value:     shown.Get,
				placeholder: func() string {
					if row.Select(func(it *kvItem) bool { return it.mixed && !it.touched }).Get() {
						return locales.KveditMixed()
					}
					return locales.KveditEmpty()
				},
				changed:  row.Select(func(it *kvItem) bool { return it.touched || it.isNew }).Get,
				editable: editable,
				draft:    shown.Peek,
				err:      errMemo.Get,
				actions:  acts,
				onCommit: func(nv string) {
					nv = strings.TrimSpace(nv)
					row.Update(func(cur *kvItem) {
						switch {
						case cur.isNew:
							cur.val, cur.touched = nv, true
						case cur.mixed && !cur.touched && nv == "":
							// An empty answer for a value the objects disagree on keeps it.
						case !cur.mixed && nv == cur.baseVal:
							cur.val, cur.touched = cur.baseVal, false
						default:
							cur.val, cur.touched = nv, true
						}
					})
					changed()
				},
			})
		}
	})
}

// removeKV is items without the pair id.
func removeKV(items []kvItem, id int) []kvItem {
	out := make([]kvItem, 0, len(items))
	for _, it := range items {
		if it.id != id {
			out = append(out, it)
		}
	}
	return out
}
