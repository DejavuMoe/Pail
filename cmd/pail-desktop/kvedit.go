package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// kvItem is one editable key/value pair of the metadata or tag lists. Existing
// items keep the value they were loaded with so that the edit can tell what
// changed; mixed means the selected objects do not agree on it.
type kvItem struct {
	key, val string
	baseVal  string
	mixed    bool
	isNew    bool
	touched  bool // the value was replaced
	removed  bool
}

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
	editable bool
	maxItems int // 0: unlimited
	keyHint  string
	addLabel string
	errAt    func(i int) string // a message under item i, "" for none
	rev      *ui.Signal[uint64] // optional external refresh signal
	onChange func()             // optional callback invoked whenever items change
}

// editSpec describes one label-over-value row in editRow.
type editSpec struct {
	key         string // element key and edit id
	label       string
	labelMono   bool
	strike      bool
	value       string
	help        string // the "?" after the label ("" for none)
	placeholder string // shown in TextSubtle when value is empty
	changed     bool
	editable    bool
	mono        bool
	draft       string // the text an edit starts from
	err         string
	actions     []rowAction
	onCommit    func(string) // called when an inline edit is committed
}

type rowAction struct {
	icon, label string
	run         func()
}

// editRow draws one label-over-value row. The label line carries the row's
// action icons; the value is click-to-edit and calls spec.onCommit on commit.
func editRow(e *inlineEdit, spec editSpec) {
	editing := func() bool { return e.on(spec.key) }
	ui.Column().Key(spec.key).Style(s.Gap(1)).Children(func() {
		ui.Row().Style(s.Height(24), s.Gap(2), s.Align(s.Center)).Children(func() {
			// The label and its "?" share one growing box. The label itself must
			// not Grow: that also sets a 0 basis, which freezes a single-line text
			// (whose min-content is 0) at no width, leaving only an ellipsis.
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				l := tipIfCut(ui.Text(spec.label).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)), spec.label)
				if spec.labelMono {
					mono(l)
				}
				if spec.strike {
					l.Style(s.Strikethrough(true))
				}
				if spec.help != "" {
					helpIcon(spec.help)
				}
			})
			ui.Show(func() bool { return !editing() }, func() {
				if spec.editable {
					iconButton(iconOf("pencil"), locales.KveditEdit(spec.label)).OnClick(func() {
						e.start(spec.key, spec.draft)
					})
				}
				for _, act := range spec.actions {
					run := act.run
					iconButton(iconOf(act.icon), act.label).OnClick(func() {
						run()
					})
				}
			})
		})
		ui.Show(editing, func() {
			inlineInput(e, spec.label, spec.placeholder, inputOpts{mono: spec.mono, invalid: spec.err != ""}, func(draft string, keep bool) {
				e.stop()
				if keep && spec.onCommit != nil {
					spec.onCommit(draft)
				}
			})
		}, func() {
			text, subtle := spec.value, false
			if text == "" {
				text, subtle = spec.placeholder, true
			}
			if spec.changed {
				subtle = false
			}
			b := valueButton(spec.key+":v", text, subtle, spec.mono, spec.editable, locales.KveditEdit(spec.label))
			b.OnClick(func() {
				e.start(spec.key, spec.draft)
			})
		})
		if spec.err != "" {
			ui.Text(spec.err).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
		}
	})
}

// kvList draws the rows of items and the "Add" button, and applies edits
// reactively via callbacks.
func kvList(e *inlineEdit, items *[]kvItem, o kvOpts) {
	rev := ui.NewSignalFunc(uint64(0), nil)
	bump := func() {
		rev.Notify()
		if o.onChange != nil {
			o.onChange()
		}
	}
	ui.Column().Key(o.prefix + "list").Style(s.Gap(8)).Children(func() {
		ui.Dynamic(func() {
			_ = rev.Get()
			if o.rev != nil {
				_ = o.rev.Get()
			}
			list := *items
			if len(list) == 0 {
				mutedText(locales.CommonNone())
				return
			}
			for i := range list {
				idx := i
				it := list[idx]
				id := o.prefix + strconv.Itoa(idx)
				errText := ""
				if o.errAt != nil {
					errText = o.errAt(idx)
				}
				switch {
				case it.isNew && it.key == "" && o.editable:
					// A new pair: the key is typed first, then its value.
					ui.Column().Key(id).Style(s.Gap(1)).Children(func() {
						ui.Text(locales.KveditNew(o.keyHint)).Style(
							s.FontSize(sizeSecondary),
							fgTok(func(k tokens) s.Color { return k.TextSubtle }),
							s.Height(24),
						)
						inlineInput(e, o.keyHint, o.keyHint, inputOpts{mono: true}, func(draft string, keep bool) {
							e.stop()
							key := strings.TrimSpace(draft)
							if keep && key != "" && idx < len(*items) {
								(*items)[idx].key = key
								e.start(id, "")
							} else if idx < len(*items) {
								*items = slices.Delete(*items, idx, idx+1)
							}
							bump()
						})
					})
				case it.removed:
					editRow(e, editSpec{
						key:       id,
						label:     it.key,
						labelMono: true,
						strike:    true,
						value:     locales.KveditRemoved(),
						actions: []rowAction{{
							icon:  "undo-2",
							label: locales.KveditKeep(it.key),
							run: func() {
								if idx < len(*items) {
									(*items)[idx].removed = false
									bump()
								}
							},
						}},
					})
				default:
					placeholder := locales.KveditEmpty()
					val := it.val
					if it.mixed && !it.touched {
						placeholder, val = locales.KveditMixed(), ""
					}
					draft := it.val
					if it.mixed && !it.touched {
						draft = ""
					}
					var acts []rowAction
					if o.editable {
						acts = []rowAction{{
							icon:  "x",
							label: locales.KveditRemove(it.key),
							run: func() {
								if idx >= len(*items) {
									return
								}
								if (*items)[idx].isNew {
									*items = slices.Delete(*items, idx, idx+1)
								} else {
									(*items)[idx].removed = true
								}
								bump()
							},
						}}
					}
					editRow(e, editSpec{
						key:         id,
						label:       it.key,
						labelMono:   true,
						value:       val,
						placeholder: placeholder,
						changed:     it.touched || it.isNew,
						editable:    o.editable,
						mono:        false,
						draft:       draft,
						err:         errText,
						actions:     acts,
						onCommit: func(nv string) {
							if idx >= len(*items) {
								return
							}
							cur := &(*items)[idx]
							nv = strings.TrimSpace(nv)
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
							bump()
						},
					})
				}
			}
		})
		if o.editable {
			add := ghostButton(iconOf("plus"), o.addLabel, o.addLabel, false).
				Disabled(func() bool {
					_ = rev.Get()
					if o.rev != nil {
						_ = o.rev.Get()
					}
					return o.maxItems > 0 && len(*items) >= o.maxItems
				}).
				Style(s.AlignSelf(s.Start))
			add.OnClick(func() {
				idx := len(*items)
				*items = append(*items, kvItem{isNew: true})
				e.start(o.prefix+strconv.Itoa(idx)+"k", "")
				bump()
			})
		}
	})
}
