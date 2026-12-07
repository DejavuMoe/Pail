package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxObjectTags = 10

// tagsForm is the Tags tab of a single object.
type tagsForm struct {
	key    string
	gen    int
	ready  bool
	items  []kvItem
	base   map[string]string
	edit   inlineEdit
	err    string
	fix    bool // the tags have mistakes: the footer says so (in the language of the moment)
	saving bool
}

func (t *tagsForm) load(key string, gen int, tags map[string]string) {
	edit := t.edit.reset()
	*t = tagsForm{key: key, gen: gen, ready: true, base: maps.Clone(tags), items: tagItems(tags), edit: edit}
}

// tagItems is tags as unedited rows, sorted by key.
func tagItems(tags map[string]string) []kvItem {
	items := make([]kvItem, 0, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		items = append(items, kvItem{key: k, val: tags[k], baseVal: tags[k]})
	}
	return items
}

func (t *tagsForm) dirty() bool {
	return !maps.Equal(t.result(), t.base) || anyChanged(t.items) && !t.valid()
}

func (t *tagsForm) revert() {
	t.load(t.key, t.gen, t.base)
}

// result is the tag set the form describes.
func (t *tagsForm) result() map[string]string {
	out := map[string]string{}
	for _, it := range t.items {
		if it.removed || strings.TrimSpace(it.key) == "" {
			continue
		}
		out[strings.TrimSpace(it.key)] = it.val
	}
	return out
}

// errAt validates tag i: keys are not empty or repeated.
func (t *tagsForm) errAt(i int) string {
	it := t.items[i]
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
	for j, o := range t.items {
		if j != i && !o.removed && strings.TrimSpace(o.key) == key {
			return locales.EditTagsTwice()
		}
	}
	return ""
}

func (t *tagsForm) valid() bool {
	for i := range t.items {
		if t.errAt(i) != "" {
			return false
		}
	}
	return true
}

// ensureTags loads the form when the details of the selected object are in.
func (a *app) ensureTags() {
	t := &a.mg.tags
	keys := a.selectedKeys()
	if len(keys) != 1 || strings.HasSuffix(keys[0], "/") || a.headState != loadReady || a.headKey != keys[0] {
		return
	}
	if t.ready && t.key == keys[0] && t.gen == a.headGen {
		return
	}
	t.load(keys[0], a.headGen, a.head.Tags)
	a.notifyHead()
}

// tagsTab is the Tags tab: key/value rows with add and remove.
func (a *app) tagsTab() {
	type tagsReq struct {
		scope   Scope
		selLen  int
		headRev uint64
		listRev uint64
		delOn   bool
	}
	ui.Watch(func() tagsReq {
		return tagsReq{
			scope:   a.scopeSig.Get(),
			selLen:  a.selSet.Len(),
			headRev: a.headRev.Get(),
			listRev: a.listingRev.Get(),
			delOn:   a.deletedModeSig.Get(),
		}
	}, func(_, _ tagsReq) {
		a.ensureTags()
	})
	t := &a.mg.tags
	type tagsMode struct {
		state int // 0 not ready, 1 err, 2 ready
		lang  string
	}
	ui.DynamicOn(func() tagsMode {
		a.headRev.Get()
		st := 0
		if a.head.TagsErr != nil {
			st = 1
		} else if t.ready {
			st = 2
		}
		return tagsMode{state: st, lang: i18n.Locale()}
	}, func(m tagsMode) {
		switch m.state {
		case 1:
			mutedText(func() string {
				a.headRev.Get()
				if a.head.TagsErr == nil {
					return ""
				}
				return locales.EditTagsUnavailable(humanError(a.head.TagsErr))
			})
		case 2:
			ui.Column().Style(s.Gap(8)).Children(func() {
				labelHelp(locales.EditTagsHelp(), func() ui.Element { return sectionTitle(locales.EditTagsTitle()).Style(s.FontSize(sizeBody)) })
				kvList(&t.edit, &t.items, kvOpts{
					prefix:   "t",
					editable: true,
					maxItems: maxObjectTags,
					keyHint:  locales.EditTagsKeyHint(),
					addLabel: locales.EditTagsAdd(),
					errAt:    t.errAt,
					rev:      a.headRev,
					onChange: func() {
						t.fix = false
						a.notifyHead()
					},
				})
			})
		}
	})
}

func (a *app) saveTags() {
	t := &a.mg.tags
	if t.saving || !t.ready {
		return
	}
	// An open text field counts as typed.
	if t.edit.id != "" {
		t.edit.stop()
	}
	if !t.valid() {
		t.fix = true
		a.notifyHead()
		return
	}
	tags := t.result()
	loc, key := a.scope, t.key
	gen := t.gen
	t.saving, t.err, t.fix = true, "", false
	a.notifyHead()
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		err := a.svc.SetTags(ctx, loc, core.ObjectRef{Key: key}, tags)
		return func() {
			if loc != a.scope || t.key != key || t.gen != gen || !t.ready {
				if err != nil {
					a.toast(humanError(err))
				} else {
					a.toast(locales.CommonSaved())
				}
				return
			}
			t.saving = false
			if err != nil {
				t.err = humanError(err)
				a.notifyHead()
				return
			}
			t.base = maps.Clone(tags)
			if a.headKey == key && a.headGen == gen {
				a.head.Tags = maps.Clone(tags)
			}
			if !t.dirty() && t.edit.id == "" {
				t.load(key, gen, tags)
			} else {
				for i := range t.items {
					it := &t.items[i]
					base, saved := tags[strings.TrimSpace(it.key)]
					it.baseVal, it.isNew, it.touched = base, !saved, saved && it.val != base
				}
			}
			a.notifyHead()
			a.toast(locales.CommonSaved())
		}
	})
}

// rebaseTags takes tags, read afresh, as the base of the Tags form and keeps
// its edits on top (propsForm.rebase).
func rebaseTags(t *tagsForm, tags map[string]string) {
	var moved []int
	t.items, moved = rebaseItems(t.items, tagItems(tags), strings.TrimSpace)
	remapEdit(&t.edit, "t", moved)
	t.base = maps.Clone(tags)
}
