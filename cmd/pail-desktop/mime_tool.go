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
// draft and saved as a whole.

type mimeRow struct{ ext, typ string }

type mimeEntry struct {
	id     int
	extSig *ui.Signal[string]
	typSig *ui.Signal[string]
}

type mimeState struct {
	gen      int
	saved    map[string]string
	rows     []mimeRow
	addExt   string
	addType  string
	addErr   string
	err      string
	saving   bool
	testName string

	// Reactive signals for MyGo 1.0 views.
	rev         *ui.Signal[uint64]
	nextID      int
	entries     []mimeEntry
	entriesSig  *ui.Signal[[]mimeEntry]
	addExtSig   *ui.Signal[string]
	addTypeSig  *ui.Signal[string]
	testNameSig *ui.Signal[string]
}

func (m *mimeState) initSigs() {
	if m.rev == nil {
		m.rev = revSig()
	}
	if len(m.entries) != len(m.rows) {
		m.rebuildEntries(false)
	}
	if m.entriesSig == nil {
		m.entriesSig = ui.NewSignalFunc(m.entries, nil)
	}
	ensureSig(&m.addExtSig, m.addExt)
	ensureSig(&m.addTypeSig, m.addType)
	ensureSig(&m.testNameSig, m.testName)
}

func (m *mimeState) rebuildEntries(notify bool) {
	m.entries = make([]mimeEntry, len(m.rows))
	for i, r := range m.rows {
		m.nextID++
		m.entries[i] = mimeEntry{
			id:     m.nextID,
			extSig: sigOf(r.ext),
			typSig: sigOf(r.typ),
		}
	}
	if notify && m.entriesSig != nil {
		m.entriesSig.Set(m.entries)
	}
}

func (m *mimeState) indexByID(id int) int {
	for i, e := range m.entries {
		if e.id == id {
			return i
		}
	}
	return -1
}

func (m *mimeState) track() {
	if m.rev != nil {
		m.rev.Get()
	}
}

func (m *mimeState) bump() {
	bumpRev(m.rev)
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
func (m *mimeState) table() (map[string]string, string) {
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

func (m *mimeState) dirty() bool {
	t, dup := m.table()
	return dup != "" || !maps.Equal(t, m.saved)
}

// draftType is the Content-Type of name under the draft: the custom table,
// then the platform's table, then application/octet-stream.
func (m *mimeState) draftType(name string) string {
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

func (a *app) mimeEnter() {
	m := &a.tl.mime
	*m = mimeState{gen: m.gen + 1}
	a.mimeLoadSaved(false)
	// Create fresh signals on enter (zero OwnedWrites if called during toolView mount).
	m.initSigs()
}

func (a *app) mimeReload() {
	a.mimeLoadSaved(true)
}

func (a *app) mimeLoadSaved(notify bool) {
	m := &a.tl.mime
	m.saved = a.svc.MIMETypes()
	m.rows = m.rows[:0]
	for _, e := range slices.Sorted(maps.Keys(m.saved)) {
		m.rows = append(m.rows, mimeRow{e, m.saved[e]})
	}
	m.err = ""
	m.rebuildEntries(notify)
	if notify {
		m.bump()
	}
}

func (a *app) mimeAdd() {
	m := &a.tl.mime
	ext, typ := normExt(m.addExt), strings.TrimSpace(m.addType)
	switch {
	case ext == "":
		m.addErr = locales.MimeEnterExt()
		m.bump()
		return
	case typ == "" || !strings.Contains(typ, "/"):
		m.addErr = locales.MimeEnterType()
		m.bump()
		return
	}
	for _, r := range m.rows {
		if normExt(r.ext) == ext {
			m.addErr = locales.MimeAlreadyListed(ext)
			m.bump()
			return
		}
	}
	m.rows = append([]mimeRow{{ext, typ}}, m.rows...)
	m.nextID++
	entry := mimeEntry{id: m.nextID, extSig: sigOf(ext), typSig: sigOf(typ)}
	m.entries = append([]mimeEntry{entry}, m.entries...)
	if m.entriesSig != nil {
		m.entriesSig.Set(m.entries)
	}
	m.addExt, m.addType, m.addErr = "", "", ""
	if m.addExtSig != nil {
		m.addExtSig.Set("")
	}
	if m.addTypeSig != nil {
		m.addTypeSig.Set("")
	}
	m.bump()
}

func (a *app) mimeSave() {
	m := &a.tl.mime
	if m.saving {
		return
	}
	t, dup := m.table()
	if dup != "" {
		m.err = locales.MimeDuplicate(dup)
		m.bump()
		return
	}
	m.saving, m.err = true, ""
	m.bump()
	gen := m.gen
	a.bg(func() func() {
		err := a.svc.SaveMIMETypes(t)
		return func() {
			if gen != m.gen {
				if err != nil {
					a.toast(humanError(err))
				} else {
					a.toast(locales.MimeSaved())
				}
				return
			}
			m.saving = false
			if err != nil {
				m.err = humanError(err)
				m.bump()
				return
			}
			m.saved = t
			if !m.dirty() {
				a.mimeReload()
			} else {
				m.bump()
			}
			a.toast(locales.MimeSaved())
		}
	})
}

func (a *app) mimeView() {
	m := &a.tl.mime
	m.initSigs()
	addErrFn := func() string {
		m.track()
		return m.addErr
	}
	addInvalid := func() bool { return addErrFn() != "" }

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Padding(12, 16, 8, 16), style.Gap(8), style.Align(style.Start), style.NoShrink(true)).Children(func() {
			ui.Box().Style(style.Width(160), style.NoShrink(true)).Children(func() {
				formFieldHelp(locales.MimeExtension(), locales.MimeExtensionHelp(), "", func() {
					in := inputBox(m.addExtSig, locales.MimeNewExt(), ".ext", inputOpts{mono: true, invalidFn: addInvalid})
					in.OnSubmit(func() {
						m.addExt = m.addExtSig.Peek()
						a.mimeAdd()
					})
					in.OnChange(func() {
						m.addExt = m.addExtSig.Peek()
						if m.addErr != "" {
							m.addErr = ""
							m.bump()
						}
					})
				})
			})
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				formFieldHelp(locales.MimeContentType(), locales.MimeContentTypeHelp(), addErrFn, func() {
					in := inputBox(m.addTypeSig, locales.MimeNewType(), "type/subtype", inputOpts{mono: true, invalidFn: addInvalid})
					in.OnSubmit(func() {
						m.addType = m.addTypeSig.Peek()
						a.mimeAdd()
					})
					in.OnChange(func() {
						m.addType = m.addTypeSig.Peek()
						if m.addErr != "" {
							m.addErr = ""
							m.bump()
						}
					})
				})
			})
			ui.Box().Style(style.Margin(18, 0, 0, 0)).Children(func() {
				secondaryButton(locales.CommonAdd(), false).OnClick(func() {
					a.mimeAdd()
				})
			})
		})
		emptyMemo := ui.NewMemo(func() bool {
			return len(m.entriesSig.Get()) == 0
		})
		ui.Show(emptyMemo, func() {
			emptyBlock("file-type", locales.MimeEmpty(), "", 0)
		}, func() {
			toolTable(m.entriesSig, func(e mimeEntry) int { return e.id }, mimeColumns(), func(e mimeEntry, col int) {
				rowNum := func() string {
					if idx := m.indexByID(e.id); idx >= 0 {
						return strconv.Itoa(idx + 1)
					}
					return "1"
				}
				switch col {
				case 0:
					ui.Box().Key("ext").Style(style.Height(24)).Children(func() {
						in := ui.TextInputBase(e.extSig)
						mono(in.Key("mx").Label(func() string {
							m.track()
							return locales.MimeExtensionN(rowNum())
						}).Style(style.FontSize(sizeSecondary), style.Grow(1), style.MinWidth(0))).OnChange(func() {
							if idx := m.indexByID(e.id); idx >= 0 && idx < len(m.rows) {
								m.rows[idx].ext = e.extSig.Peek()
								m.bump()
							}
						})
					})
				case 1:
					ui.Box().Key("typ").Style(style.Height(24)).Children(func() {
						in := ui.TextInputBase(e.typSig)
						mono(in.Key("mt").Label(func() string {
							m.track()
							return locales.MimeContentTypeN(rowNum())
						}).Style(style.FontSize(sizeSecondary), style.Grow(1), style.MinWidth(0))).OnChange(func() {
							if idx := m.indexByID(e.id); idx >= 0 && idx < len(m.rows) {
								m.rows[idx].typ = e.typSig.Peek()
								m.bump()
							}
						})
					})
				case 2:
					iconButton(icons.Get("trash-2"), locales.MimeDeleteExt(e.extSig.Peek())).
						Label(func() string { return locales.MimeDeleteExt(e.extSig.Get()) }).
						Style(style.Width(22), style.Height(22)).
						OnClick(func() {
							if idx := m.indexByID(e.id); idx >= 0 {
								m.rows = slices.Delete(slices.Clone(m.rows), idx, idx+1)
								m.entries = slices.Delete(slices.Clone(m.entries), idx, idx+1)
								m.entriesSig.Set(m.entries)
								m.bump()
							}
						})
				}
			}).Label(locales.MimeTableLabel())
		})
		testStrip(locales.MimeTest(), locales.MimeTestHelp(), func() {
			inputBox(m.testNameSig, locales.MimeFileName(), locales.MimeFileName(), inputOpts{width: 260, mono: true}).OnChange(func() {
				m.testName = m.testNameSig.Peek()
				m.bump()
			})
			ui.Show(func() bool {
				m.track()
				return strings.TrimSpace(m.testNameSig.Get()) != "" || strings.TrimSpace(m.testName) != ""
			}, func() {
				ui.Text(locales.MimeDraftResult()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				mono(ui.Text(func() string {
					m.track()
					name := m.testNameSig.Get()
					if name == "" {
						name = m.testName
					}
					return m.draftType(strings.TrimSpace(name))
				}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true)))
			})
			ui.Spacer()
			ui.Show(func() bool { m.track(); return m.err != "" }, func() {
				ui.Text(func() string { m.track(); return m.err }).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.MinWidth(0))
			})
			ui.Show(func() bool { m.track(); return m.dirty() }, func() {
				ghostButton(nil, locales.CommonRevert(), locales.MimeDiscardTip(), false).
					Disabled(func() bool { m.track(); return m.saving }).
					OnClick(func() { a.mimeReload() })
			})
			primaryButton(locales.CommonSave(), false).
				Disabled(func() bool { m.track(); return !m.dirty() || m.saving }).
				OnClick(func() { a.mimeSave() })
		})
	})
}
