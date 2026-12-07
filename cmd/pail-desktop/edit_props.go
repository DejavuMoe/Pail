package main

import (
	"context"
	"fmt"
	"hash/maphash"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The six standard headers the service lets users edit, in display order.
var stdHeaders = [6]string{"Content-Type", "Content-Encoding", "Content-Language", "Content-Disposition", "Cache-Control", "Expires"}

// hdrItem is one standard header of the form: what it was loaded with (base),
// and the value typed for it when set.
type hdrItem struct {
	base kvItem // mixed + baseVal
	val  string
	set  bool
}

// propsData is what the Headers tab holds of the selected object (or of the
// values the selected objects share), with the edits made to them. Save sends
// the difference as one PropertiesPatch.
type propsData struct {
	sig      string   // the selection the form was built for (selectionSig)
	loc      Scope    // where the objects are
	keys     []string // the objects the form was built for, which Save writes to
	ready    bool
	loading  bool
	multi    bool // several objects, or folders, are behind the form
	count    int
	readOnly string

	hdr    [6]hdrItem
	meta   []kvItem
	err    string
	saving bool
	saveID int // the save last sent from this form (app.propsSaves); 0 once rebuilt
}

// propsForm is the Headers tab: its data in a store the rows follow one by one,
// and its open text field.
type propsForm struct {
	st   *ui.Store[propsData]
	edit inlineEdit
	// ready mirrors the store's ready for tests that wait for the form (Wave 3
	// deletes it).
	ready bool
}

func (p *propsForm) s() *ui.Store[propsData] {
	if p.st == nil {
		p.st = ui.NewStore(propsData{})
	}
	return p.st
}

// update edits the data.
func (p *propsForm) update(fn func(d *propsData)) {
	p.s().Update(fn)
	p.ready = p.st.Peek().ready
}

// data is the data as it stands.
func (p *propsForm) data() propsData { return p.s().Peek() }

// reset starts the form over for the selection sig: nothing is loaded and no edit is made.
func (p *propsForm) reset(sig string) {
	p.edit.stop()
	p.update(func(d *propsData) { *d = propsData{sig: sig} })
}

// retarget starts the form over for the object now chosen, until its details
// land, unless it already is the form of that object.
func (p *propsForm) retarget(a *app, t headTarget) {
	if t.key == "" {
		return
	}
	if sig := a.selectionSig(); p.data().sig != sig {
		p.reset(sig)
		p.update(func(d *propsData) { d.loading, d.loc, d.keys = true, t.scope, []string{t.key} })
	}
}

// fromHead takes the details of the chosen object: the form is built from them,
// or, when it is that object's form already, moves onto them and keeps its edits.
func (p *propsForm) fromHead(a *app, d objDetails) {
	sig := a.selectionSig()
	var q propsData
	q.build([]core.ObjectInfo{d.info}, false, 0)
	if cur := p.data(); cur.sig == sig && cur.ready && !cur.multi {
		p.update(func(c *propsData) { c.rebase(&q) })
		return
	}
	p.reset(sig)
	p.update(func(c *propsData) {
		*c = q
		c.sig, c.loc, c.keys = sig, d.scope, []string{d.key}
	})
}

// selectionSig identifies the current selection for the forms.
func (a *app) selectionSig() string {
	selGen := a.selGen()
	c := &a.vc
	if c.sig != "" && c.sigSel == selGen && c.sigRows == a.rowsGen && c.sigScope == a.scopeSig.Peek() {
		return c.sig
	}
	head := a.scopeSig.Peek().AccountID + "|" + a.scopeSig.Peek().Bucket + "|" + a.scopeSig.Peek().Prefix + "|"
	var sig string
	if n := a.selectedCount(); n > sigExactMax {
		// A big selection is told apart by its size and an order-independent
		// 128-bit hash of its keys, instead of by all of them, sorted.
		var sum, mix uint64
		for _, k := range a.selSet.PeekKeys() {
			if _, ok := a.byKey[k]; ok {
				h := maphash.String(sigSeed, k)
				sum += h
				mix ^= bits.RotateLeft64(h*0x9e3779b97f4a7c15, int(h&63))
			}
		}
		sig = fmt.Sprintf("%s#%d:%016x%016x", head, n, sum, mix)
	} else {
		keys := slices.Clone(a.selectedKeys())
		slices.Sort(keys) // display order must not move a draft to a new selection
		sig = head + strings.Join(keys, "\x00")
	}
	c.sig, c.sigSel, c.sigRows, c.sigScope = sig, selGen, a.rowsGen, a.scopeSig.Peek()
	return sig
}

// sigExactMax is the size up to which a selection signature holds the keys.
const sigExactMax = 16

var sigSeed = maphash.MakeSeed()

// build fills the form from the objects' details. unknown marks values that
// could not be compared (folders, too many objects): every field then reads
// "Mixed".
func (p *propsData) build(infos []core.ObjectInfo, unknown bool, folders int) {
	p.ready, p.loading = true, false
	p.count = len(infos) + folders
	p.multi = p.count > 1 || unknown
	p.readOnly = ""
	for _, in := range infos {
		if p.readOnly == "" {
			p.readOnly = in.ReadOnlyReason
		}
	}
	for i, name := range stdHeaders {
		var vals []string
		for _, in := range infos {
			v := ""
			for _, h := range in.Headers {
				if h.Name == name {
					v = h.Value
				}
			}
			vals = append(vals, v)
		}
		it := kvItem{key: name}
		if len(vals) > 0 {
			it.baseVal = vals[0]
			for _, v := range vals[1:] {
				if v != vals[0] {
					it.mixed = true
				}
			}
		}
		if unknown {
			it.mixed = true
		}
		p.hdr[i] = hdrItem{base: it}
	}
	p.meta = nil
	if unknown {
		return
	}
	keys := map[string]int{}
	for _, in := range infos {
		for k := range in.Metadata {
			keys[k]++
		}
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		it := kvItem{id: newKVID(), key: k, baseVal: infos[0].Metadata[k], val: infos[0].Metadata[k]}
		if keys[k] != len(infos) {
			it.mixed = true
		}
		for _, in := range infos[1:] {
			if v, ok := in.Metadata[k]; ok && v != it.baseVal {
				it.mixed = true
			}
		}
		if it.mixed {
			it.val = ""
		}
		p.meta = append(p.meta, it)
	}
}

func (p *propsData) dirty() bool {
	for _, h := range p.hdr {
		if h.set {
			return true
		}
	}
	return anyChanged(p.meta)
}

// revert drops every edit.
func (p *propsData) revert() {
	for i := range p.hdr {
		p.hdr[i].set, p.hdr[i].val = false, ""
	}
	kept := make([]kvItem, 0, len(p.meta))
	for _, it := range p.meta {
		if it.isNew {
			continue
		}
		it.removed, it.touched = false, false
		if it.mixed {
			it.val = ""
		} else {
			it.val = it.baseVal
		}
		kept = append(kept, it)
	}
	p.meta = kept
	p.err = ""
}

// patch turns the edits into the change the service applies.
func (p *propsData) patch() (core.PropertiesPatch, string) {
	var out core.PropertiesPatch
	for i, h := range p.hdr {
		if !h.set {
			continue
		}
		if v := h.val; v == "" {
			out.DelHeaders = append(out.DelHeaders, stdHeaders[i])
		} else {
			if out.SetHeaders == nil {
				out.SetHeaders = map[string]string{}
			}
			out.SetHeaders[stdHeaders[i]] = v
		}
	}
	seen := map[string]bool{}
	for _, it := range p.meta {
		if !it.isNew {
			seen[it.key] = true
		}
	}
	for _, it := range p.meta {
		key := strings.ToLower(strings.TrimSpace(it.key))
		switch {
		case it.isNew:
			if key == "" {
				continue
			}
			if seen[key] {
				return out, locales.EditPropsDuplicate(key)
			}
			seen[key] = true
			if out.SetMetadata == nil {
				out.SetMetadata = map[string]string{}
			}
			out.SetMetadata[key] = it.val
		case it.removed:
			out.DelMetadata = append(out.DelMetadata, it.key)
		case it.touched:
			if out.SetMetadata == nil {
				out.SetMetadata = map[string]string{}
			}
			out.SetMetadata[it.key] = it.val
		}
	}
	return out, ""
}

// rebase moves the edits onto a new base q (a form built from fresher details,
// or from the values a save wrote). Fields nobody edited show the new values;
// edited ones keep what was typed, and stop counting as edits where the new
// base already holds it. A pair keeps its id, so its row, and an open text
// field on it, stay.
func (p *propsData) rebase(q *propsData) {
	for i := range stdHeaders {
		nb := q.hdr[i].base
		if h := &p.hdr[i]; h.set && !nb.mixed && h.val == nb.baseVal {
			h.set, h.val = false, ""
		}
		p.hdr[i].base = nb
	}
	p.meta = rebaseItems(p.meta, q.meta, metaKey)
	p.readOnly = q.readOnly
}

// savedBase is the base the form describes once pt, sent from it, has been
// applied: the headers and metadata it set or removed take their new values.
func (p *propsData) savedBase(pt core.PropertiesPatch) *propsData {
	q := &propsData{readOnly: p.readOnly}
	for i, h := range p.hdr {
		q.hdr[i] = hdrItem{base: h.base}
	}
	for i, name := range stdHeaders {
		if v, ok := pt.SetHeaders[name]; ok {
			q.hdr[i].base = kvItem{key: name, baseVal: v}
		}
		if slices.Contains(pt.DelHeaders, name) {
			q.hdr[i].base = kvItem{key: name}
		}
	}
	del := map[string]bool{}
	for _, k := range pt.DelMetadata {
		del[metaKey(k)] = true
	}
	set := map[string]string{}
	for k, v := range pt.SetMetadata {
		set[metaKey(k)] = v
	}
	for _, it := range p.meta {
		k := metaKey(it.key)
		if it.isNew || del[k] {
			continue
		}
		b := kvItem{id: newKVID(), key: it.key, baseVal: it.baseVal, mixed: it.mixed}
		if v, ok := set[k]; ok {
			b.baseVal, b.mixed = v, false
			delete(set, k)
		}
		if !b.mixed {
			b.val = b.baseVal
		}
		q.meta = append(q.meta, b)
	}
	for k, v := range set {
		q.meta = append(q.meta, kvItem{id: newKVID(), key: k, baseVal: v, val: v})
	}
	sort.SliceStable(q.meta, func(i, j int) bool { return q.meta[i].key < q.meta[j].key })
	return q
}

// metaKey is how a metadata name is compared: user metadata names are not
// case sensitive.
func metaKey(k string) string { return strings.ToLower(strings.TrimSpace(k)) }

// rebaseItems moves the edits of a key/value list onto base, the pairs loaded
// afresh (sorted, unedited). Pairs nobody edited follow base; a changed value,
// a removal or an added pair is kept, and an added pair or a changed value the
// base already holds stops being an edit. A pair of base that was there keeps
// the id it had.
func rebaseItems(items, base []kvItem, norm func(string) string) []kvItem {
	out := slices.Clone(base)
	at := map[string]int{}
	for j, b := range out {
		at[norm(b.key)] = j
	}
	claimed := make([]bool, len(out))
	for _, it := range items {
		j, ok := at[norm(it.key)]
		if ok && claimed[j] {
			ok = false // a second pair of the same name: keep it as it is
		}
		edited := it.isNew || it.touched || it.removed
		switch {
		case it.isNew && (!ok || strings.TrimSpace(it.key) == ""), !it.isNew && !ok && it.touched && !it.removed:
			// Added, or changed on a pair the base no longer has: an addition.
			add := it
			add.isNew, add.removed, add.baseVal, add.mixed = true, false, "", false
			out = append(out, add)
			continue
		case !ok:
			continue // unedited or removed, and gone from the base
		}
		if edited {
			claimed[j] = true
		}
		b := &out[j]
		b.id = it.id
		switch {
		case it.removed:
			b.removed = true
		case it.isNew || it.touched:
			if !b.mixed && it.val == b.baseVal {
				b.val, b.touched = b.baseVal, false
			} else {
				b.val, b.touched = it.val, true
			}
		}
	}
	return out
}

// ---- loading several objects ------------------------------------------------------------

// multiTarget is what the load of several objects asks: the selection (told
// apart by every key it holds, not by how many there are), and the files to
// read the details of, sorted, at most 100.
type multiTarget struct {
	scope   Scope
	sig     string
	files   string // keys joined by \x00
	total   int
	unknown bool // folders, or more than 100 objects: the values cannot be compared
}

// multiAnswer is what the load of several objects brings.
type multiAnswer struct {
	target multiTarget
	infos  []core.ObjectInfo
	ok     bool
}

// multiSource is the load's target, read tracked: none unless several are chosen.
func (a *app) multiSource() multiTarget {
	sc := a.scopeSig.Get()
	if a.deletedModeSig.Get() {
		return multiTarget{}
	}
	keys := a.selectedKeys()
	if len(keys) < 2 {
		return multiTarget{}
	}
	var files []string
	unknown := false
	for _, k := range keys {
		if strings.HasSuffix(k, "/") {
			unknown = true
		} else {
			files = append(files, k)
		}
	}
	files = slices.Clone(files)
	slices.Sort(files)
	if len(files) > 100 {
		files, unknown = files[:100], true
	}
	return multiTarget{scope: sc, sig: a.selectionSig(), files: strings.Join(files, "\x00"), total: len(keys), unknown: unknown}
}

// fetchMulti reads the details of the files of t with a few parallel requests.
func (a *app) fetchMulti(ctx context.Context, t multiTarget) (multiAnswer, error) {
	if t.total == 0 {
		return multiAnswer{target: t}, nil
	}
	var files []string
	if t.files != "" {
		files = strings.Split(t.files, "\x00")
	}
	infos, ok := a.headAll(ctx, t.scope, files)
	return multiAnswer{target: t, infos: infos, ok: ok}, nil
}

// mountMulti makes the load of several objects for the Headers tab being built,
// and has the form follow it: it starts over for each new selection, at once,
// and takes the details as they land. The load goes with the tab, and so does
// a request still waiting for a slot.
func (a *app) mountMulti() {
	p := &a.mg.props
	target := ui.NewMemo(a.multiSource)
	r := viewAsync(a, 60*time.Second, target.Get, a.fetchMulti)
	a.mg.multi = r
	a.mg.multiLive = true
	ui.OnCleanup(func() {
		a.mg.multiLive = false
		a.mg.multi = viewRead[multiAnswer]{}
	})
	ui.Watch(target.Get, func(t, _ multiTarget) {
		if t.total == 0 {
			return
		}
		if p.data().sig != t.sig {
			p.reset(t.sig)
			p.update(func(d *propsData) { d.loading, d.loc = true, t.scope })
		}
	})
	ui.WatchFunc(func() landed[multiAnswer] { return r.x.Get() }, func(l, _ landed[multiAnswer]) {
		cur := ui.Untrack(a.multiSource)
		ans := l.val
		if l.err != nil || ans.target.total == 0 || ans.target != cur {
			return // for a selection that is not the one chosen now
		}
		var q propsData
		q.build(ans.infos, ans.target.unknown || !ans.ok, 0)
		q.count, q.multi = ans.target.total, true
		if c := p.data(); c.sig == ans.target.sig && c.ready {
			p.update(func(c *propsData) { c.rebase(&q); c.count = q.count })
			return
		}
		p.update(func(d *propsData) {
			*d = q
			d.sig, d.loc = ans.target.sig, ans.target.scope
			d.keys = slices.Clone(a.selectedKeys())
		})
	}, func(x, y landed[multiAnswer]) bool { return x.n == y.n })
}

// refreshMulti reads the objects of the Headers tab again, keeping its edits.
func (a *app) refreshMulti() {
	if a.mg.multiLive && ui.Untrack(a.multiSource).total > 0 {
		a.mg.multi.refresh()
	}
}

// admit takes a slot of sem, or reports false when ctx ends first. A slot and a
// done context can both be ready and select may take the slot, so the context is
// looked at again once it is held: no request starts under an ended context.
func admit(ctx context.Context, sem chan struct{}) bool {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	if ctx.Err() != nil {
		<-sem
		return false
	}
	return true
}

// headAll reads the details of keys with a few parallel requests. ok is false
// when any of them failed, or the context ended: a request still waiting for
// one of the eight slots then starts none.
func (a *app) headAll(ctx context.Context, loc Scope, keys []string) ([]core.ObjectInfo, bool) {
	infos := make([]core.ObjectInfo, len(keys))
	okAll := true
	var mu sync.Mutex
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, k := range keys {
		if !admit(ctx, sem) {
			mu.Lock()
			okAll = false
			mu.Unlock()
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			in, err := a.svc.Head(ctx, loc, k, "")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				okAll = false
				return
			}
			infos[i] = in
		}()
	}
	wg.Wait()
	if !okAll {
		return nil, false
	}
	return infos, true
}

// ---- view ------------------------------------------------------------------------------

// headersTab is the Headers tab of a single object.
func (a *app) headersTab() {
	a.propsBody()
}

// multiHeaders is the Headers tab of several selected items.
func (a *app) multiHeaders() {
	a.mountMulti()
	a.headerBound("layers", func() string {
		_, _, bytes := a.selectedInfo()
		return locales.CommonItems(a.selectedCount()) + " · " + humanBytes(bytes)
	}, locales.InspectorMultiple)
	a.propsBody()
}

// propsBody draws the headers and metadata sections. The rows are made once the
// form is ready, and each follows its own header: a row that is not the one
// that changed keeps its text field, caret and draft.
func (a *app) propsBody() {
	p := &a.mg.props
	st := p.s()
	p.edit.init()
	editable := st.Select(func(d *propsData) bool { return d.readOnly == "" })
	multi := st.Select(func(d *propsData) bool { return d.multi || d.count > 1 })
	ui.Show(st.Select(func(d *propsData) bool { return d.ready }), func() {
		ui.Column().Style(style.Gap(16)).Children(func() {
			ui.Column().Style(style.Gap(8)).Children(func() {
				ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					sectionTitle(locales.EditPropsHeaders).Style(style.FontSize(sizeBody))
					boundHelp(func() string {
						if multi.Get() {
							return locales.EditPropsHeadersMultiHelp()
						}
						return locales.EditPropsHeadersHelp()
					})
				})
				for i := range stdHeaders {
					a.headerRow(i, editable)
				}
			})
			ui.Column().Style(style.Gap(8)).Children(func() {
				ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					sectionTitle(locales.EditPropsMetadata).Style(style.FontSize(sizeBody))
					boundHelp(locales.EditPropsMetadataHelp)
				})
				kvList(&p.edit, st.Field(func(d *propsData) *[]kvItem { return &d.meta }), kvOpts{
					prefix:   "m",
					editable: editable.Get,
					keyHint:  locales.EditPropsKeyHint,
					addLabel: locales.EditPropsAdd,
				})
			})
			ui.Show(func() bool { return !editable.Get() }, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Start)).Children(func() {
					mutedText(func() string {
						return locales.EditPropsReadOnly(st.Select(func(d *propsData) string { return d.readOnly }).Get())
					}).Style(style.Grow(1), style.MinWidth(0))
				})
			})
		})
	}, func() {
		loadingLine(locales.EditPropsLoading)
	})
}

// headerRow is the row of the i-th standard header.
func (a *app) headerRow(i int, editable *ui.Memo[bool]) {
	p := &a.mg.props
	h := p.s().Field(func(d *propsData) *hdrItem { return &d.hdr[i] })
	id := "h" + strconv.Itoa(i)
	value := func(it hdrItem) string {
		switch {
		case it.set:
			return it.val
		case it.base.mixed:
			return ""
		}
		return it.base.baseVal
	}
	editRow(&p.edit, editSpec{
		key:   id,
		label: stdHeaders[i],
		help:  func() string { return headerHelp(i) },
		value: func() string { return value(h.Get()) },
		placeholder: func() string {
			if it := h.Get(); !it.set && it.base.mixed {
				return locales.EditPropsMixed()
			}
			return locales.EditPropsNotSet()
		},
		changed:  h.Select(func(it *hdrItem) bool { return it.set }).Get,
		editable: editable.Get,
		draft:    func() string { return value(h.Peek()) },
		actions: []rowAction{
			{"x", func() string { return locales.EditPropsClear(stdHeaders[i]) }, func() bool {
				it := h.Get()
				return editable.Get() && it.base.mixed && !it.set
			}, func() {
				h.Update(func(it *hdrItem) { it.set, it.val = true, "" })
			}},
			{"undo-2", func() string { return locales.EditPropsUndo(stdHeaders[i]) }, func() bool {
				return editable.Get() && h.Get().set
			}, func() {
				h.Update(func(it *hdrItem) { it.set, it.val = false, "" })
			}},
		},
		onCommit: func(nv string) { h.Update(func(it *hdrItem) { it.commit(strings.TrimSpace(nv)) }) },
	})
}

// commit takes the text typed for a header: an empty answer for a value the
// objects disagree on keeps it, the base value is no edit.
func (it *hdrItem) commit(nv string) {
	switch {
	case it.base.mixed && !it.set && nv == "":
	case !it.base.mixed && nv == it.base.baseVal:
		it.set, it.val = false, ""
	default:
		it.set, it.val = true, nv
	}
}

// headerHelp is the "?" text of the i-th standard header.
func headerHelp(i int) string {
	switch stdHeaders[i] {
	case "Content-Type":
		return locales.EditPropsHelpContentType()
	case "Content-Encoding":
		return locales.EditPropsHelpContentEncoding()
	case "Content-Language":
		return locales.EditPropsHelpContentLanguage()
	case "Content-Disposition":
		return locales.EditPropsHelpContentDisposition()
	case "Cache-Control":
		return locales.EditPropsHelpCacheControl()
	case "Expires":
		return locales.EditPropsHelpExpires()
	}
	return ""
}

// ---- saving ----------------------------------------------------------------------------

// saveProps applies the edits to the objects the form was built for (not to
// whatever is chosen now: a form for other objects has been started over by
// then, and cannot be saved). Several objects are rewritten, so that goes
// through the standard confirmation first.
func (a *app) saveProps() {
	p := &a.mg.props
	d := p.data()
	if d.saving || !d.ready || d.sig != a.selectionSig() {
		return
	}
	// An edit still open counts as made.
	a.commitInlineEdit()
	d = p.data()
	pt, msg := d.patch()
	if msg != "" {
		p.update(func(d *propsData) { d.err = msg })
		return
	}
	if !d.dirty() {
		return
	}
	// Saving several objects is decided where it is pressed: the button says
	// how many it rewrites (propsSaveLabel), so no second question follows.
	a.submitProps(d.loc, slices.Clone(d.keys), pt)
}

// propsSaveLabel is the Save button of the Headers tab: "Save" for one object,
// "Update N items" when the save rewrites several.
func (a *app) propsSaveLabel() string {
	d := a.mg.props.data()
	if n := len(d.keys); d.multi || d.count > 1 || n > 1 {
		return locales.EditPropsUpdateAction(max(n, d.count))
	}
	return locales.CommonSave()
}

// commitInlineEdit applies a text field that is still open to its form.
func (a *app) commitInlineEdit() {
	p := &a.mg.props
	id := p.edit.cur()
	if id == "" {
		return
	}
	draft := strings.TrimSpace(p.edit.text())
	p.edit.stop()
	p.update(func(d *propsData) {
		switch {
		case strings.HasPrefix(id, "h"):
			i, err := strconv.Atoi(id[1:])
			if err != nil || i < 0 || i >= len(stdHeaders) {
				return
			}
			d.hdr[i].commit(draft)
		case strings.HasPrefix(id, "m"):
			s := strings.TrimSuffix(strings.TrimPrefix(id, "m"), "k")
			n, err := strconv.Atoi(s)
			if err != nil {
				return
			}
			i := slices.IndexFunc(d.meta, func(it kvItem) bool { return it.id == n })
			if i < 0 {
				return
			}
			it := &d.meta[i]
			if strings.HasSuffix(id, "k") {
				if draft == "" {
					d.meta = removeKV(d.meta, n)
				} else {
					it.key = draft
				}
				return
			}
			switch {
			case it.isNew:
				it.val, it.touched = draft, true
			case it.mixed && !it.touched && draft == "":
			case !it.mixed && draft == it.baseVal:
				it.val, it.touched = it.baseVal, false
			default:
				it.val, it.touched = draft, true
			}
		}
	})
}

// submitProps sends pt for keys. The form may be rebuilt for another
// selection while the save runs: its end then only touches the form it was
// sent from (saveID), and only the details of the objects it changed.
func (a *app) submitProps(loc Scope, keys []string, pt core.PropertiesPatch) {
	p := &a.mg.props
	a.propsSaves++
	save := a.propsSaves
	p.update(func(d *propsData) { d.saveID, d.saving, d.err = save, true, "" })
	own := func() bool { return p.data().saveID == save }
	a.bg(func() func() {
		id, err := a.svc.SetProperties(core.Selection{Location: loc, Keys: keys}, pt)
		return func() {
			if err != nil {
				if own() {
					p.update(func(d *propsData) { d.saving, d.err = false, humanError(err) })
				} else {
					a.toast(locales.EditPropsSaveFailed(humanError(err)))
				}
				return
			}
			a.follow(id, func(t Task) {
				mine := own()
				if mine {
					p.update(func(d *propsData) { d.saving = false })
				}
				sum := a.bulkSummary(t)
				if t.Status != core.StatusSucceeded || sum.failed > 0 {
					msg := sum.firstErr
					if msg == "" {
						msg = locales.EditPropsNotApplied()
					}
					if mine {
						p.update(func(d *propsData) { d.err = msg })
					}
					a.toast(locales.EditPropsSaveFailed(msg))
					a.reloadSame(loc)
					return
				}
				if mine {
					a.propsSaved(pt)
				}
				a.headTouched(loc, false, keys...) // read the new values
				a.reloadSame(loc)
				a.toast(locales.CommonSaved())
			})
		}
	})
}

// propsSaved takes the values pt wrote as the base of the form it was sent
// from. Edits made while the save ran stay; the objects are read afresh.
func (a *app) propsSaved(pt core.PropertiesPatch) {
	p := &a.mg.props
	p.update(func(d *propsData) {
		d.err = ""
		d.rebase(d.savedBase(pt))
	})
	a.refreshMulti()
}

// reloadSame refreshes the listing when it still shows loc's bucket.
func (a *app) reloadSame(loc Scope) {
	if loc.AccountID == a.scopeSig.Peek().AccountID && loc.Bucket == a.scopeSig.Peek().Bucket && a.scopeSig.Peek().Bucket != "" {
		a.reload()
	}
}

// inspectorFooter is the slim bar with Revert and Save that appears while the
// open tab has unsaved edits.
func (a *app) inspectorFooter() {
	// What the footer of each tab shows is read from that tab's form; the bar
	// is made once, and the tab chooses whose.
	p, t := &a.mg.props, &a.mg.tags
	ps, ts := p.s(), t.s()
	type footer struct {
		dirty, saving bool
		err           string
		versionNote   bool
	}
	cur := ui.NewMemo(func() footer {
		switch a.inspTabSig.Get() {
		case 1:
			// The form speaks for the selection it was built for, and for no other.
			d, ht, mt := ps.Get(), a.headSource(), a.multiSource()
			mine := ht.key != "" && len(d.keys) == 1 && d.keys[0] == ht.key || mt.total > 1 && d.sig == mt.sig
			if !mine {
				return footer{}
			}
			return footer{dirty: d.ready && d.dirty(), saving: d.saving, err: d.err, versionNote: a.versioningOn()}
		case 2:
			d, ht := ts.Get(), a.headSource()
			if ht.key == "" || d.key != ht.key {
				return footer{}
			}
			errText := d.err
			if d.fix {
				errText = locales.EditTagsFix()
			}
			return footer{dirty: d.ready && d.dirty(), saving: d.saving, err: errText}
		}
		return footer{}
	})
	visible := ui.NewMemo(func() bool {
		f := cur.Get()
		return f.dirty || f.saving || f.err != ""
	})
	saving := func() bool { return cur.Get().saving }
	ui.Show(visible, func() {
		ui.Column().Key("insp-footer").Style(
			style.Padding(8, 16, 8, 16), style.Gap(6),
			style.Background(style.Palette.Background),
			style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
		).Children(func() {
			ui.Show(func() bool { return cur.Get().err != "" }, func() {
				errorLine(func() string { return cur.Get().err })
			})
			ui.Row().Style(style.Gap(8), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				ui.Show(saving, func() {
					ui.Spinner().Style(style.Width(14), style.Height(14))
				})
				ghostButton(nil, locales.CommonRevert(), locales.EditPropsRevertTip(), false).Disabled(saving).OnClick(func() {
					switch a.inspTabSig.Peek() {
					case 1:
						p.edit.stop()
						p.update(func(d *propsData) { d.revert() })
					case 2:
						t.revert()
					}
				})
				save := footerSave(func() string {
					if a.inspTabSig.Get() == 1 {
						ps.Get()
						return a.propsSaveLabel()
					}
					return locales.CommonSave()
				}, func() bool { f := cur.Get(); return f.saving || !f.dirty })
				save.OnClick(func() {
					switch a.inspTabSig.Peek() {
					case 1:
						a.saveProps()
					case 2:
						a.saveTags()
					}
				})
			})
			ui.Show(func() bool { return a.inspTabSig.Get() == 1 && cur.Get().versionNote }, func() {
				mutedText(locales.EditPropsNewVersion).Style(style.SingleLine(true))
			})
		})
	})
}

// versioningOn is true when the open bucket keeps versions of what it saves.
func (a *app) versioningOn() bool {
	st, _ := a.versioningOf(a.accountIDSig.Get(), a.scopeSig.Get().Bucket)
	return st == "Enabled"
}

// footerSave is the solid Save button of the footer, whose text follows the form:
// "Save", or "Update 3 items" when several objects are written.
func footerSave(label func() string, disabled func() bool) ui.Element {
	return ui.ButtonBase().Label(label).Disabled(disabled).Style(
		style.Height(controlH), style.Padding(0, 12), style.Radius(RadiusControl),
		style.Align(style.Center), style.Justify(style.Center),
		style.Background(style.Palette.Accent),
		style.Hover(style.Background(style.Palette.AccentHover)),
		style.Pressed(style.Background(style.Palette.AccentPressed)),
		style.Disabled(style.Opacity(0.4), style.Background(style.Palette.Accent)),
	).Children(func() {
		ui.Text(label).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.AccentText), style.SingleLine(true))
	})
}
