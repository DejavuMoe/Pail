package main

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// mgmt holds the state of the management features: property, tag and permission
// editing, versions, deleted items, the in-app clipboard, rename and the bucket
// dialogs. It is the single field the shared app struct carries for them.
type mgmt struct {
	follows []follow
	// ver is the cached versioning of the buckets (versioning below), read
	// through versioningOf; verSeq numbers the reads sent.
	ver    *ui.Signal[*verTable]
	verSeq uint64

	head  headState
	props propsForm
	// multi is the details read of the Headers tab of several objects, made
	// with the tab (mountMulti); multiLive says it is.
	multi     viewRead[multiAnswer]
	multiLive bool
	tags      tagsForm
	acl       aclForm
	vers      versionsForm
	del       deletedMode
	clip      clipData
	ren       renameState
	nb        newBucketForm
	db        deleteBucketForm
	eb        emptyBucketForm
	bs        bucketSettings

	// setw is the record of the settings saves (settings_view.go), made on first use.
	setw *settingsWriter

	dropKey string // the folder row rows are being dragged over
}

// dlgForm is what one of the object dialogs keeps: whether it is open (the
// signal ui.DialogBase closes on Escape and backdrop clicks) and its form,
// created on first use. formID numbers the openings: a completion that was
// asked by one opening is applied only to that one's form.
type dlgForm[F any] struct {
	open   *ui.Signal[bool]
	st     *ui.Store[F]
	formID uint64
	est    estCounter // the count of the objects in scope, for the dialogs that show one
}

// init makes the signal and the store the first time.
func (d *dlgForm[F]) init() {
	if d.st == nil {
		d.open = ui.NewSignal(false)
		var zero F
		d.st = ui.NewStore(zero)
	}
}

// formSel is a binding on one comparable part of a dialog's form.
func formSel[F any, R comparable](d *dlgForm[F], fn func(*F) R) func() R {
	d.init()
	return d.st.Select(fn).Get
}

// update edits the form.
func (d *dlgForm[F]) update(fn func(f *F)) {
	d.init()
	d.st.Update(fn)
}

// data is the form as it stands.
func (d *dlgForm[F]) data() F {
	d.init()
	return d.st.Peek()
}

// close closes the dialog and drops the count it has on its way.
func (d *dlgForm[F]) close() {
	d.est.stop()
	if d.open != nil {
		d.open.Set(false)
	}
}

// isOpen reports whether the dialog is open (untracked).
func (d *dlgForm[F]) isOpen() bool { return d.open != nil && d.open.Peek() }

// show opens the dialog on form, and returns the id of this opening.
func (d *dlgForm[F]) show(form F) uint64 {
	d.init()
	d.formID++
	d.st.Set(form)
	d.open.Set(true)
	return d.formID
}

// current reports whether id is the opening that is open now.
func (d *dlgForm[F]) current(id uint64) bool { return d.isOpen() && d.formID == id }

// follow calls fn once the queued task id has finished.
type follow struct {
	id   string
	seen bool
	fn   func(t Task)
}

// follow registers fn for task id. Events that arrived before the call are
// folded in first, so a very fast task is not missed.
func (a *app) follow(id string, fn func(Task)) {
	a.mg.follows = append(a.mg.follows, follow{id: id, fn: fn})
	a.applyInbox()
	a.pollFollows()
}

// pollFollows runs the callbacks of the followed tasks that have finished.
func (a *app) pollFollows() {
	if len(a.mg.follows) == 0 {
		return
	}
	keep := make([]follow, 0, len(a.mg.follows))
	var done []func()
	for _, f := range a.mg.follows {
		i, ok := a.taskIdx[f.id]
		switch {
		case ok && a.tasks[i].Status.Finished():
			t, fn := a.tasks[i], f.fn
			done = append(done, func() { fn(t) })
		case ok:
			f.seen = true
			keep = append(keep, f)
		case f.seen: // dropped from the list (Clear finished): nothing to report
		default:
			keep = append(keep, f)
		}
	}
	a.mg.follows = keep
	for _, d := range done {
		d()
	}
}

// bulkSummary counts the outcome of a finished bulk task.
type bulkSummary struct {
	ok, skipped, failed int
	firstErr            string
}

func (a *app) bulkSummary(t Task) bulkSummary {
	var s bulkSummary
	for _, it := range a.svc.TaskItems(t.ID) {
		switch it.Status {
		case core.ItemSucceeded:
			s.ok++
		case core.ItemSkipped:
			s.skipped++
		default:
			s.failed++
			if s.firstErr == "" {
				s.firstErr = it.Err
			}
		}
	}
	if s.firstErr == "" {
		s.firstErr = t.Err
	}
	return s
}

// mgFrame installs reactive watchers for task follow-ups, cached bucket
// versioning, and the open flags of the dialogs of other tracks.
func (a *app) mgFrame() {
	ui.Watch(a.tasksRev.Get, func(_, _ uint64) {
		a.pollFollows()
	})
	type verTarget struct {
		acct, bucket, tool string
	}
	ui.Watch(func() verTarget {
		return verTarget{
			acct:   a.accountIDSig.Get(),
			bucket: a.scopeSig.Get().Bucket,
			tool:   a.toolSig.Get(),
		}
	}, func(t, _ verTarget) {
		if t.tool == "" && t.bucket != "" {
			a.ensureVersioning(t.acct, t.bucket)
		}
	})
	// The bucket, vault, link and tool dialogs still keep their open flag in a
	// plain field that dlgRev announces; this carries it to their signals until
	// they are converted (Wave 3 deletes it with dlgSyncOpen).
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		a.syncOwnedDialogs()
	})
}

func dlgIsOpen(open bool, sig *ui.Signal[bool]) bool {
	return open || (sig != nil && sig.Peek())
}

func dlgSyncOpen(open bool, sig **ui.Signal[bool]) {
	if *sig != nil {
		(*sig).Set(open)
	}
}

func (a *app) syncOwnedDialogs() {
	dlgSyncOpen(a.mg.nb.open, &a.mg.nb.openSig)
	dlgSyncOpen(a.mg.db.open, &a.mg.db.openSig)
	dlgSyncOpen(a.mg.eb.open, &a.mg.eb.openSig)
	dlgSyncOpen(a.mg.bs.open, &a.mg.bs.openSig)
	dlgSyncOpen(a.links.share.open, &a.links.share.openSig)
	dlgSyncOpen(a.links.paste.open, &a.links.paste.openSig)
	dlgSyncOpen(a.tl.secrets.open, &a.tl.secrets.openSig)
	dlgSyncOpen(a.vu.create.open, &a.vu.create.openSig)
	dlgSyncOpen(a.vu.unlock.open, &a.vu.unlock.openSig)
	dlgSyncOpen(a.vu.change.open, &a.vu.change.openSig)
	dlgSyncOpen(a.vu.toKeychain.open, &a.vu.toKeychain.openSig)
	dlgSyncOpen(a.vu.reset.open, &a.vu.reset.openSig)
}

// mgModalOpen reports whether one of the management dialogs holds the keyboard.
func (a *app) mgModalOpen() bool {
	m := &a.mg
	return dlgIsOpen(m.nb.open, m.nb.openSig) ||
		dlgIsOpen(m.db.open, m.db.openSig) ||
		dlgIsOpen(m.eb.open, m.eb.openSig) ||
		dlgIsOpen(m.bs.open, m.bs.openSig)
}

// mgTyping reports whether an inline text field of these features is editing,
// so that the window's shortcut keys leave the keyboard to it.
func (a *app) mgTyping() bool {
	m := &a.mg
	return m.props.edit.active() || m.tags.edit.active() || m.ren.key != ""
}

// ---- cached bucket versioning ----------------------------------------------------------

// verInfo is what the cache holds of one bucket: the state of its read and the
// answer. seq numbers the read that owns the entry: the answer of an older one
// (the entry was dropped, or read again, since) is not taken.
type verInfo struct {
	state  loadPhase // loadFailed: could not be read, so the status is unknown
	status string
	seq    uint64
}

// verTable is one snapshot of the cache, replaced whole on every change.
type verTable struct{ m map[string]verInfo }

func verKey(acct, bucket string) string { return acct + "|" + bucket }

// verSig is the signal of the cache; readers that ask versioningOf inside a
// binding follow it.
func (m *mgmt) verSig() *ui.Signal[*verTable] {
	if m.ver == nil {
		m.ver = ui.NewSignal(&verTable{})
	}
	return m.ver
}

// setVer replaces or (with drop) removes the entry of k.
func (m *mgmt) setVer(k string, v verInfo, drop bool) {
	sig := m.verSig()
	next := make(map[string]verInfo, len(sig.Peek().m)+1)
	maps.Copy(next, sig.Peek().m)
	if drop {
		delete(next, k)
	} else {
		next[k] = v
	}
	sig.Set(&verTable{m: next})
}

// versioningOf returns the cached versioning status of a bucket ("Enabled",
// "Suspended" or "") and whether it is known.
func (a *app) versioningOf(acct, bucket string) (string, bool) {
	if v, ok := a.mg.verSig().Get().m[verKey(acct, bucket)]; ok && v.state == loadReady {
		return v.status, true
	}
	return "", false
}

// versioned is true once the bucket has had versioning enabled.
func (a *app) versioned(acct, bucket string) bool {
	st, _ := a.versioningOf(acct, bucket)
	return st == "Enabled" || st == "Suspended"
}

// ensureVersioning reads the versioning of a bucket unless it is known or being
// read. A read that failed is made again by the next call, so that a
// transient failure does not leave the status unknown for good.
func (a *app) ensureVersioning(acct, bucket string) {
	if acct == "" || bucket == "" {
		return
	}
	k := verKey(acct, bucket)
	if cur, ok := a.mg.verSig().Peek().m[k]; ok && cur.state != loadFailed {
		return
	}
	a.mg.verSeq++
	seq := a.mg.verSeq
	a.mg.setVer(k, verInfo{state: loadBusy, seq: seq}, false)
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		js, err := a.svc.GetBucketConfig(ctx, acct, bucket, core.ConfigVersioning)
		return func() {
			if cur, ok := a.mg.verSig().Peek().m[k]; !ok || cur.seq != seq {
				return // dropped (invalidateVersioning) or read again since
			}
			if err != nil {
				a.mg.setVer(k, verInfo{state: loadFailed, seq: seq}, false)
				return
			}
			a.mg.setVer(k, verInfo{state: loadReady, status: parseVersioning(js), seq: seq}, false)
		}
	})
}

// invalidateVersioning forgets the cached status of a bucket whose
// configuration changed; a read still on its way is not taken.
func (a *app) invalidateVersioning(acct, bucket string) {
	if _, ok := a.mg.verSig().Peek().m[verKey(acct, bucket)]; ok {
		a.mg.setVer(verKey(acct, bucket), verInfo{}, true)
	}
}

func parseVersioning(js string) string {
	var v struct{ Status string }
	_ = json.Unmarshal([]byte(js), &v)
	return v.Status
}

// ---- small shared widgets --------------------------------------------------------------

// inlineEdit is the one text field that is being edited in place in a view: the
// id of the field and the text typed in it. Both are signals, made on first use.
type inlineEdit struct {
	id, draft *ui.Signal[string]
}

func (e *inlineEdit) init() {
	if e.id == nil {
		e.id, e.draft = ui.NewSignal(""), ui.NewSignal("")
	}
}

// start opens field id on draft.
func (e *inlineEdit) start(id, draft string) {
	e.init()
	e.draft.Set(draft)
	e.id.Set(id)
}

// stop closes the field.
func (e *inlineEdit) stop() {
	if e.id != nil {
		e.id.Set("")
	}
}

// cur is the id of the open field, "" for none (untracked).
func (e *inlineEdit) cur() string {
	if e.id == nil {
		return ""
	}
	return e.id.Peek()
}

// active reports whether a field is open (untracked).
func (e *inlineEdit) active() bool { return e.cur() != "" }

// text is what is typed in the open field (untracked).
func (e *inlineEdit) text() string {
	if e.draft == nil {
		return ""
	}
	return e.draft.Peek()
}

// is reports, tracked, whether field id is the open one.
func (e *inlineEdit) is(id string) func() bool {
	e.init()
	return func() bool { return e.id.Get() == id }
}

// inlineInput draws the edit field and invokes onDone when the edit ends,
// reporting the typed draft and whether it is kept (Enter, focus moved away)
// or discarded (Escape).
func inlineInput(e *inlineEdit, label, placeholder string, o inputOpts, onDone func(draft string, keep bool)) {
	o.focus = true
	e.init()
	editID := e.id.Peek()
	done := false
	finish := func(keep bool) {
		if done {
			return
		}
		done = true
		if onDone != nil {
			onDone(e.draft.Peek(), keep)
		}
	}
	in := inputBox(e.draft, label, placeholder, o)
	in.OnSubmit(func() {
		finish(true)
	})
	in.OnShortcut(0, ui.KeyEscape, func() {
		finish(false)
	})
	hadFocus := false
	in.OnFocus(func(focused bool) {
		if focused {
			hadFocus = true
			return
		}
		if hadFocus && e.id.Peek() == editID {
			finish(true)
		}
	})
}

// valueButton is a click-to-edit value: plain text that gains a hover fill when
// it can be edited. Its text, look and tip are read as they change, so the
// button is made once however its row's value moves.
func valueButton(key string, text func() string, subtle func() bool, monospace bool, editable func() bool, tip func() string) ui.Element {
	label := func() string {
		if editable() {
			return tip()
		}
		return text()
	}
	readTok := tokensReader()
	b := ui.ButtonBase().Key(key).Label(label).Style(
		style.Height(24), style.Padding(0, 6), style.Margin(0, 0, 0, -6),
		style.Radius(RadiusControl), style.Align(style.Center), style.Justify(style.Start),
		style.MinWidth(0),
		style.When(editable, style.Hover(style.Background(style.Palette.SurfaceHover))),
	).Disabled(func() bool { return !editable() })
	b.Tooltip(func() string {
		if editable() {
			return tip()
		}
		return ""
	})
	return b.Children(func() {
		sz := sizeBody
		if monospace {
			sz = sizeSecondary
		}
		t := ui.Text(text).Style(
			style.FontSize(sz), style.SingleLine(true), style.MinWidth(0),
			style.TextColor(func() style.Color {
				if subtle() {
					return readTok().TextSubtle
				}
				return readTok().Text
			}),
		)
		if monospace {
			mono(t)
		}
	})
}

// badge is a small neutral pill ("Latest", "Deleted").
func badge[V ui.StringValue](label V) ui.Element {
	key := "badge"
	if str, ok := any(label).(string); ok {
		key += ":" + str
	}
	return ui.Box().Key(key).Style(
		style.Padding(1, 6), style.Radius(RadiusSmall),
		bgTok(func(k tokens) style.Color { return k.ActiveFill }),
		style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
	).Children(func() {
		ui.Text(label).Style(style.FontSize(sizeSecondary), style.FontWeight(500), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
	})
}

// errorLine is a danger icon with a wrapping message.
func errorLine[V ui.StringValue](msg V) {
	ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
		ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.NoShrink(true), style.Margin(1, 0, 1, 0))
		ui.Text(msg).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
	})
}

// plainError words a service error for a dialog: the three kinds the design
// names get fixed sentences, the rest keep the service's message.
func plainError(err error, what string) string {
	switch core.KindOf(err) {
	case core.ErrAccessDenied:
		return locales.MgmtNoPermission(what)
	case core.ErrUnsupported:
		return locales.MgmtNotSupported()
	}
	return humanError(err)
}

// timeoutCtx is a short request context for the bucket settings.
func (a *app) shortCtx() (context.Context, context.CancelFunc) { return a.timeout(30 * time.Second) }

// scopeRows are the account and bucket rows every confirmation starts with.
func (a *app) scopeRows(loc Scope) []KV {
	return []KV{{locales.CommonAccount(), a.account().Name}, {locales.CommonBucket(), loc.Bucket}}
}

// keyBlock returns a one-line description of keys for a confirmation: the
// first key, or "N items".
func describeKeys(keys []string) string {
	if len(keys) == 1 {
		return keys[0]
	}
	return locales.CommonItems(len(keys))
}

func baseName(key string) string {
	k := strings.TrimSuffix(key, "/")
	if i := strings.LastIndexByte(k, '/'); i >= 0 {
		k = k[i+1:]
	}
	return k
}

// shortVersion shortens a version ID for display.
func shortVersion(id string) string {
	if id == "" || id == "null" {
		return "null"
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func iconOf(name string) *ui.SVG { return icons.Get(name) }

// uiTurn is what Window.Update runs on the UI thread: the drain of the queued
// work. The follow-ups of finished tasks are not left to the next frame: a
// window hidden in the tray draws none (mygo draws only the first frame of a
// hidden window), yet the notifications and list refreshes they carry have to
// happen then.
func (a *app) uiTurn() {
	a.drain()
	a.pollFollows()
}

// emptyBound is emptyBlock whose title follows the language.
func emptyBound(icon string, title func() string, height float32) {
	ui.Column().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(4), style.Height(height)).Children(func() {
		ui.Icon(iconOf(icon)).Style(style.FontSize(32), fgTok(func(k tokens) style.Color { return k.TextSubtle }), style.Margin(4, 0, 4, 0))
		ui.Text(title).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text))
	})
}
