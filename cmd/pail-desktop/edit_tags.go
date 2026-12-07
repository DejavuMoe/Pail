package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxObjectTags = 10

// tagsData is what the Tags tab holds of the selected object, with the edits
// made to it.
type tagsData struct {
	key     string // the object the form is for, which Save writes to
	loc     Scope
	ready   bool
	unavail string // why the object's tags could not be read ("" when they could)
	items   []kvItem
	base    map[string]string
	err     string
	fix     bool // the tags have mistakes: the footer says so (in the language of the moment)
	saving  bool
	saveID  int // the save last sent from this form; 0 once rebuilt
}

// tagsForm is the Tags tab of a single object: its data in a store the rows
// follow one by one, and its open text field.
type tagsForm struct {
	st   *ui.Store[tagsData]
	edit inlineEdit
	// ready mirrors the store's ready for tests that wait for the form (Wave 3
	// deletes it).
	ready bool
	saves int
}

func (t *tagsForm) s() *ui.Store[tagsData] {
	if t.st == nil {
		t.st = ui.NewStore(tagsData{})
	}
	return t.st
}

func (t *tagsForm) update(fn func(d *tagsData)) {
	t.s().Update(fn)
	t.ready = t.st.Peek().ready
}

func (t *tagsForm) data() tagsData { return t.s().Peek() }

// tagItems is tags as unedited rows, sorted by key.
func tagItems(tags map[string]string) []kvItem {
	items := make([]kvItem, 0, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		items = append(items, kvItem{id: newKVID(), key: k, val: tags[k], baseVal: tags[k]})
	}
	return items
}

// reset empties the form: nothing is loaded and no edit is made.
func (t *tagsForm) reset() {
	t.edit.stop()
	t.update(func(d *tagsData) { *d = tagsData{} })
}

// retarget starts the form over for the object now chosen, until its details
// land, unless it already is the form of that object.
func (t *tagsForm) retarget(h headTarget) {
	if h.key == "" {
		return
	}
	if d := t.data(); d.key != h.key || d.loc != h.scope {
		t.reset()
		t.update(func(d *tagsData) { d.key, d.loc = h.key, h.scope })
	}
}

// fromHead takes the details of the chosen object: the form is built from its
// tags, or, when it is that object's form already, moves onto them and keeps
// its edits.
func (t *tagsForm) fromHead(d objDetails) {
	if d.info.TagsErr != nil {
		t.edit.stop()
		t.update(func(c *tagsData) {
			*c = tagsData{key: d.key, loc: d.scope, unavail: locales.EditTagsUnavailable(humanError(d.info.TagsErr))}
		})
		return
	}
	cur := t.data()
	if cur.key == d.key && cur.loc == d.scope && cur.ready {
		t.update(func(c *tagsData) { c.rebase(d.info.Tags) })
		return
	}
	t.edit.stop()
	t.update(func(c *tagsData) {
		*c = tagsData{key: d.key, loc: d.scope, ready: true, base: maps.Clone(d.info.Tags), items: tagItems(d.info.Tags)}
	})
}

// rebase takes tags, read afresh, as the base of the form and keeps its edits
// on top (propsData.rebase).
func (t *tagsData) rebase(tags map[string]string) {
	t.unavail = ""
	t.items = rebaseItems(t.items, tagItems(tags), strings.TrimSpace)
	t.base = maps.Clone(tags)
}

func (t *tagsData) dirty() bool {
	return !maps.Equal(t.result(), t.base) || anyChanged(t.items) && !t.valid()
}

// revert drops every edit.
func (t *tagsForm) revert() {
	t.edit.stop()
	t.update(func(d *tagsData) {
		d.items, d.err, d.fix = tagItems(d.base), "", false
	})
}

// result is the tag set the form describes.
func (t *tagsData) result() map[string]string {
	out := map[string]string{}
	for _, it := range t.items {
		if it.removed || strings.TrimSpace(it.key) == "" {
			continue
		}
		out[strings.TrimSpace(it.key)] = it.val
	}
	return out
}

// errOf validates tag it among items: keys are not empty or repeated.
func tagErr(items []kvItem, it kvItem) string {
	if it.removed {
		return ""
	}
	key := strings.TrimSpace(it.key)
	if key == "" {
		return locales.EditTagsEnterKey()
	}
	if strings.HasPrefix(strings.ToLower(key), "aws:") {
		return locales.EditTagsReserved()
	}
	for _, o := range items {
		if o.id != it.id && !o.removed && strings.TrimSpace(o.key) == key {
			return locales.EditTagsTwice()
		}
	}
	return ""
}

func (t *tagsData) valid() bool {
	for _, it := range t.items {
		if tagErr(t.items, it) != "" {
			return false
		}
	}
	return true
}

// tagsTab is the Tags tab: key/value rows with add and remove.
func (a *app) tagsTab() {
	t := &a.mg.tags
	st := t.s()
	t.edit.init()
	unavail := st.Select(func(d *tagsData) string { return d.unavail })
	ui.Show(func() bool { return unavail.Get() != "" }, func() {
		mutedText(unavail.Get)
	}, func() {
		ui.Show(st.Select(func(d *tagsData) bool { return d.ready }), func() {
			ui.Column().Style(s.Gap(8)).Children(func() {
				boundLabelHelp(locales.EditTagsHelp, func() ui.Element { return sectionTitle(locales.EditTagsTitle).Style(s.FontSize(sizeBody)) })
				kvList(&t.edit, st.Field(func(d *tagsData) *[]kvItem { return &d.items }), kvOpts{
					prefix:   "t",
					editable: always,
					maxItems: maxObjectTags,
					keyHint:  locales.EditTagsKeyHint,
					addLabel: locales.EditTagsAdd,
					errOf:    tagErr,
					onChange: func() { t.update(func(d *tagsData) { d.fix = false }) },
				})
			})
		})
	})
}

// saveTags writes the tags of the form to the object it was built for.
func (a *app) saveTags() {
	t := &a.mg.tags
	d := t.data()
	if d.saving || !d.ready {
		return
	}
	if ht := a.headNow(); ht.key != d.key || ht.scope != d.loc {
		return // the form is not the chosen object's: it saves for no other
	}
	// An open text field counts as typed.
	t.edit.stop()
	d = t.data()
	if !d.valid() {
		t.update(func(d *tagsData) { d.fix = true })
		return
	}
	tags := d.result()
	loc, key := d.loc, d.key
	t.saves++
	save := t.saves
	t.update(func(d *tagsData) { d.saving, d.err, d.fix, d.saveID = true, "", false, save })
	own := func() bool { return t.data().saveID == save }
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		err := a.svc.SetTags(ctx, loc, core.ObjectRef{Key: key}, tags)
		return func() {
			if !own() {
				// The form was rebuilt for another object while the save ran.
				if err != nil {
					a.toast(humanError(err))
				} else {
					a.toast(locales.CommonSaved())
				}
				return
			}
			if err != nil {
				t.update(func(d *tagsData) { d.saving, d.err = false, humanError(err) })
				return
			}
			t.update(func(d *tagsData) {
				d.saving = false
				d.base = maps.Clone(tags)
				if !d.dirty() && t.edit.cur() == "" {
					d.items = tagItems(tags)
					return
				}
				for i := range d.items {
					it := &d.items[i]
					base, saved := tags[strings.TrimSpace(it.key)]
					it.baseVal, it.isNew, it.touched = base, !saved, saved && it.val != base
				}
			})
			a.toast(locales.CommonSaved())
		}
	})
}
