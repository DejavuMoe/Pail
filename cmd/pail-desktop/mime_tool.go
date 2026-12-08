package main

import (
	"maps"
	"mime"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MIME types tool: the user's extension -> Content-Type table, edited as a
// draft and saved as a whole. The draft's rows are in one store; each row's
// text boxes keep their text in signals of their own and write it back to the
// row as it is typed, so that a row keeps its focus however the rest changes.

// mimeRow is a row of the draft; id is its identity (it is kept as the rows
// around it come and go).
type mimeRow struct {
	id       int
	ext, typ string
}

type mimeTool struct {
	saved  map[string]string
	rows   []mimeRow
	nextID int
	addErr string
	err    string
	saving bool
}

// mimeState is the tool's store and the boxes that are not rows: the new
// entry and the file name to try.
type mimeState struct {
	st       *formStore[mimeTool]
	addExt   *ui.Signal[string]
	addType  *ui.Signal[string]
	testName *ui.Signal[string]
	// saveGen numbers the save on its way (nextFormID): its answer is taken
	// only while it is the tool's newest, in the tool it was made in; a tool
	// entered again starts at 0, so an answer for the last one only toasts.
	saveGen int
}

func mimeColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: locales.MimeExtension(), ID: "ext", Width: 160, MinWidth: 100},
		{Title: locales.MimeContentType(), ID: "type", MinWidth: 200},
		{Title: "", ID: "del", Width: 44, Fixed: true},
	}
}

// normExt lower-cases an extension and adds the leading dot; "" stays "".
func normExt(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "." {
		return ""
	}
	if !strings.HasPrefix(s, ".") {
		s = "." + s
	}
	return s
}

// table is the draft as a map plus the first duplicated extension.
func (m mimeTool) table() (map[string]string, string) {
	out := map[string]string{}
	dup := ""
	for _, r := range m.rows {
		e := normExt(r.ext)
		if e == "" {
			continue
		}
		if _, ok := out[e]; ok && dup == "" {
			dup = e
		}
		out[e] = strings.TrimSpace(r.typ)
	}
	return out, dup
}

func (m mimeTool) dirty() bool {
	t, dup := m.table()
	return dup != "" || !maps.Equal(t, m.saved)
}

// index is where row id is, -1 once it is gone.
func (m mimeTool) index(id int) int {
	return slices.IndexFunc(m.rows, func(r mimeRow) bool { return r.id == id })
}

// draftType is the Content-Type of name under the draft: the custom table,
// then the platform's table, then application/octet-stream.
func (m mimeTool) draftType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return "application/octet-stream"
	}
	t, _ := m.table()
	if ct := t[ext]; ct != "" {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// loadSaved makes the draft the saved table.
func (m *mimeTool) loadSaved(saved map[string]string) {
	m.saved = saved
	m.rows = m.rows[:0:0]
	for _, e := range slices.Sorted(maps.Keys(saved)) {
		m.nextID++
		m.rows = append(m.rows, mimeRow{m.nextID, e, saved[e]})
	}
	m.err = ""
}

func (a *app) mimeEnter() {
	t := mimeTool{}
	t.loadSaved(a.svc.MIMETypes())
	a.tl.mime = mimeState{st: newForm(t), addExt: sigOf(""), addType: sigOf(""), testName: sigOf("")}
}

// mimeReload throws the draft away for the saved table.
func (a *app) mimeReload() {
	a.tl.mime.st.Update(func(t *mimeTool) { t.loadSaved(a.svc.MIMETypes()) })
}

func (a *app) mimeAdd() {
	m := &a.tl.mime
	ext, typ := normExt(m.addExt.Peek()), strings.TrimSpace(m.addType.Peek())
	var problem string
	switch {
	case ext == "":
		problem = locales.MimeEnterExt()
	case typ == "" || !strings.Contains(typ, "/"):
		problem = locales.MimeEnterType()
	case slices.ContainsFunc(m.st.Peek().rows, func(r mimeRow) bool { return normExt(r.ext) == ext }):
		problem = locales.MimeAlreadyListed(ext)
	}
	if problem != "" {
		m.st.Update(func(t *mimeTool) { t.addErr = problem })
		return
	}
	m.st.Update(func(t *mimeTool) {
		t.nextID++
		t.rows = slices.Insert(slices.Clone(t.rows), 0, mimeRow{t.nextID, ext, typ})
		t.addErr = ""
	})
	m.addExt.Set("")
	m.addType.Set("")
}

func (a *app) mimeSave() {
	m := &a.tl.mime
	st := m.st
	cur := st.Peek()
	if cur.saving {
		return
	}
	table, dup := cur.table()
	if dup != "" {
		st.Update(func(t *mimeTool) { t.err = locales.MimeDuplicate(dup) })
		return
	}
	st.Update(func(t *mimeTool) { t.saving, t.err = true, "" })
	gen := nextFormID()
	m.saveGen = gen
	a.bg(func() func() {
		err := a.svc.SaveMIMETypes(table)
		return func() {
			if a.tl.mime.saveGen != gen {
				// The tool was left and entered again: its draft is not this one.
				if err != nil {
					a.toast(humanError(err))
				} else {
					a.toast(locales.MimeSaved())
				}
				return
			}
			if err != nil {
				st.Update(func(t *mimeTool) { t.saving, t.err = false, humanError(err) })
				return
			}
			var dirty bool
			st.Update(func(t *mimeTool) {
				t.saving, t.saved = false, table
				dirty = t.dirty()
			})
			if !dirty {
				a.mimeReload()
			}
			a.toast(locales.MimeSaved())
		}
	})
}

func (a *app) mimeView() {
	m := &a.tl.mime
	st := m.st
	addErr := st.Select(func(t *mimeTool) string { return t.addErr })
	addInvalid := func() bool { return addErr.Get() != "" }
	dirty := st.Select(func(t *mimeTool) bool { return t.dirty() })
	saving := st.Select(func(t *mimeTool) bool { return t.saving })
	errText := st.Select(func(t *mimeTool) string { return t.err })
	ids := st.SelectFunc(func(t *mimeTool) []int {
		out := make([]int, len(t.rows))
		for i, r := range t.rows {
			out[i] = r.id
		}
		return out
	}, slices.Equal[[]int])
	empty := ui.NewMemo(func() bool { return len(ids.Get()) == 0 })
	// A cleared error as the user types again.
	clearErr := func() {
		if st.Peek().addErr != "" {
			st.Update(func(t *mimeTool) { t.addErr = "" })
		}
	}

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Padding(12, 16, 8, 16), style.Gap(8), style.Align(style.Start), style.NoShrink(true)).Children(func() {
			ui.Box().Style(style.Width(160), style.NoShrink(true)).Children(func() {
				formFieldHelp(locales.MimeExtension(), locales.MimeExtensionHelp(), "", func() {
					in := inputBox(m.addExt, locales.MimeNewExt(), ".ext", inputOpts{mono: true, invalidFn: addInvalid})
					in.OnSubmit(a.mimeAdd)
					in.OnChange(clearErr)
				})
			})
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				formFieldHelp(locales.MimeContentType(), locales.MimeContentTypeHelp(), addErr.Get, func() {
					in := inputBox(m.addType, locales.MimeNewType(), "type/subtype", inputOpts{mono: true, invalidFn: addInvalid})
					in.OnSubmit(a.mimeAdd)
					in.OnChange(clearErr)
				})
			})
			ui.Box().Style(style.Margin(18, 0, 0, 0)).Children(func() {
				secondaryButton(locales.CommonAdd(), false).OnClick(a.mimeAdd)
			})
		})
		ui.Show(empty, func() {
			emptyBlock("file-type", locales.MimeEmpty(), "", 0)
		}, func() {
			toolTable(ids.Get, strconv.Itoa, mimeColumns(), func(id, col int) {
				row, at := st.Peek().rows, st.Peek().index(id)
				if at < 0 {
					return
				}
				pos := st.Select(func(t *mimeTool) string { return strconv.Itoa(max(t.index(id), 0) + 1) })
				// Each box keeps its text in a signal and tells the row as it changes.
				edit := func(set func(*mimeRow, string)) func(*ui.Signal[string]) {
					return func(sig *ui.Signal[string]) {
						st.Update(func(t *mimeTool) {
							if i := t.index(id); i >= 0 {
								set(&t.rows[i], sig.Peek())
							}
						})
					}
				}
				switch col {
				case 0:
					sig := ui.NewSignal(row[at].ext)
					ui.Box().Key("ext").Style(style.Height(24)).Children(func() {
						in := ui.TextInputBase(sig)
						mono(in.Key("mx").Label(func() string {
							return locales.MimeExtensionN(pos.Get())
						}).Style(style.FontSize(sizeSecondary), style.Grow(1), style.MinWidth(0))).OnChange(func() {
							edit(func(r *mimeRow, v string) { r.ext = v })(sig)
						})
					})
				case 1:
					sig := ui.NewSignal(row[at].typ)
					ui.Box().Key("typ").Style(style.Height(24)).Children(func() {
						in := ui.TextInputBase(sig)
						mono(in.Key("mt").Label(func() string {
							return locales.MimeContentTypeN(pos.Get())
						}).Style(style.FontSize(sizeSecondary), style.Grow(1), style.MinWidth(0))).OnChange(func() {
							edit(func(r *mimeRow, v string) { r.typ = v })(sig)
						})
					})
				case 2:
					ext := st.Select(func(t *mimeTool) string {
						if i := t.index(id); i >= 0 {
							return t.rows[i].ext
						}
						return ""
					})
					iconButton(icons.Get("trash-2"), locales.MimeDeleteExt(row[at].ext)).
						Label(func() string { return locales.MimeDeleteExt(ext.Get()) }).
						Style(style.Width(22), style.Height(22)).
						OnClick(func() {
							st.Update(func(t *mimeTool) {
								if i := t.index(id); i >= 0 {
									t.rows = slices.Delete(slices.Clone(t.rows), i, i+1)
								}
							})
						})
				}
			}, nil).Label(locales.MimeTableLabel())
		})
		testStrip(locales.MimeTest(), locales.MimeTestHelp(), func() {
			label := locales.MimeFileName() // said once, shown twice: both follow the language
			inputBox(m.testName, label, label, inputOpts{width: 260, mono: true})
			ui.Show(func() bool { return strings.TrimSpace(m.testName.Get()) != "" }, func() {
				ui.Text(locales.MimeDraftResult()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				mono(ui.Text(func() string {
					t := st.Get()
					return t.draftType(strings.TrimSpace(m.testName.Get()))
				}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true)))
			})
			ui.Spacer()
			ui.Show(func() bool { return errText.Get() != "" }, func() {
				ui.Text(errText.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.MinWidth(0))
			})
			ui.Show(dirty, func() {
				ghostButton(nil, locales.CommonRevert(), locales.MimeDiscardTip(), false).
					Disabled(saving).
					OnClick(a.mimeReload)
			})
			primaryButton(locales.CommonSave(), false).
				Disabled(func() bool { return !dirty.Get() || saving.Get() }).
				OnClick(a.mimeSave)
		})
	})
}
