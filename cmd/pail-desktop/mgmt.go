package main

import (
	"context"
	"encoding/json"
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
	ver     map[string]*verInfo

	props propsForm
	tags  tagsForm
	acl   aclForm
	vers  versionsForm
	del   deletedMode
	clip  clipData
	ren   renameState
	nb    newBucketForm
	db    deleteBucketForm
	eb    emptyBucketForm
	bs    bucketSettings

	dropKey string // the folder row rows are being dragged over
}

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
// versioning, and dialog open signal synchronization.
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
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		a.syncOwnedDialogs()
	})
}

func dlgOpenSig(open bool, sig **ui.Signal[bool]) *ui.Signal[bool] {
	return ensureSig(sig, open)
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
	dlgSyncOpen(a.objOps.rw.open, &a.objOps.rw.openSig)
	dlgSyncOpen(a.objOps.bc.open, &a.objOps.bc.openSig)
	dlgSyncOpen(a.objOps.sg.open, &a.objOps.sg.openSig)
	dlgSyncOpen(a.objOps.ar.open, &a.objOps.ar.openSig)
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
	return m.props.edit.id != "" || m.tags.edit.id != "" || m.ren.key != ""
}

// ---- cached bucket versioning ----------------------------------------------------------

type verInfo struct {
	state  loadPhase // loadFailed: could not be read, so the status is unknown
	status string
}

func verKey(acct, bucket string) string { return acct + "|" + bucket }

// versioningOf returns the cached versioning status of a bucket ("Enabled",
// "Suspended" or "") and whether it is known.
func (a *app) versioningOf(acct, bucket string) (string, bool) {
	if v := a.mg.ver[verKey(acct, bucket)]; v != nil && v.state == loadReady {
		return v.status, true
	}
	return "", false
}

// versioned is true once the bucket has had versioning enabled.
func (a *app) versioned(acct, bucket string) bool {
	st, _ := a.versioningOf(acct, bucket)
	return st == "Enabled" || st == "Suspended"
}

func (a *app) ensureVersioning(acct, bucket string) {
	if acct == "" || bucket == "" {
		return
	}
	if a.mg.ver == nil {
		a.mg.ver = map[string]*verInfo{}
	}
	k := verKey(acct, bucket)
	if a.mg.ver[k] != nil {
		return
	}
	a.mg.ver[k] = &verInfo{state: loadBusy}
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		js, err := a.svc.GetBucketConfig(ctx, acct, bucket, core.ConfigVersioning)
		return func() {
			if err != nil {
				a.mg.ver[k] = &verInfo{state: loadFailed}
				return
			}
			a.mg.ver[k] = &verInfo{state: loadReady, status: parseVersioning(js)}
			a.notifyHead()
			a.notifyDlg()
		}
	})
}

func (a *app) invalidateVersioning(acct, bucket string) {
	delete(a.mg.ver, verKey(acct, bucket))
	a.notifyHead()
}

func parseVersioning(js string) string {
	var v struct{ Status string }
	_ = json.Unmarshal([]byte(js), &v)
	return v.Status
}

// ---- small shared widgets --------------------------------------------------------------

// inlineEdit is the one text field that is being edited in place in a view.
type inlineEdit struct {
	id       string
	draft    string
	idSig    *ui.Signal[string]
	draftSig *ui.Signal[string]
}

func (e *inlineEdit) start(id, draft string) {
	e.id, e.draft = id, draft
	setSig(&e.idSig, id)
	setSig(&e.draftSig, draft)
}

func (e *inlineEdit) stop() {
	e.id = ""
	setSig(&e.idSig, "")
}

func (e *inlineEdit) reset() inlineEdit {
	idSig := setSig(&e.idSig, "")
	draftSig := setSig(&e.draftSig, "")
	return inlineEdit{idSig: idSig, draftSig: draftSig}
}

func (e *inlineEdit) on(id string) bool {
	return ensureSig(&e.idSig, e.id).Get() == id
}

// inlineInput draws the edit field and invokes onDone when the edit ends,
// reporting the typed draft and whether it is kept (Enter, focus moved away)
// or discarded (Escape).
func inlineInput(e *inlineEdit, label, placeholder string, o inputOpts, onDone func(draft string, keep bool)) {
	o.focus = true
	draftSig := ensureSig(&e.draftSig, e.draft)
	editID := e.id
	done := false
	finish := func(keep bool) {
		if done {
			return
		}
		done = true
		if onDone != nil {
			onDone(draftSig.Peek(), keep)
		}
	}
	in := inputBox(draftSig, label, placeholder, o)
	in.OnChange(func() {
		e.draft = draftSig.Peek()
	})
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
		if hadFocus && e.id == editID {
			finish(true)
		}
	})
}

// valueButton is a click-to-edit value: plain text that gains a hover fill when
// it can be edited.
func valueButton(key, text string, subtle, monospace, editable bool, tip string) ui.Element {
	label := tip
	if !editable {
		label = text
	}
	attrs := []style.Attr{
		style.Height(24), style.Padding(0, 6), style.Margin(0, 0, 0, -6),
		style.Radius(RadiusControl), style.Align(style.Center), style.Justify(style.Start),
		style.MinWidth(0),
	}
	if editable {
		attrs = append(attrs, style.Hover(style.Background(style.Palette.SurfaceHover)))
	}
	b := ui.ButtonBase().Key(key).Label(label).Style(attrs...).Disabled(!editable)
	if tip != "" && editable {
		b.Tooltip(tip)
	} else if !editable {
		tipIfCut(b, text)
	}
	return b.Children(func() {
		sz := sizeBody
		if monospace {
			sz = sizeSecondary
		}
		colAttr := style.TextColor(style.Palette.Text)
		if subtle {
			colAttr = fgTok(func(k tokens) style.Color { return k.TextSubtle })
		}
		t := ui.Text(text).Style(style.FontSize(sz), colAttr, style.SingleLine(true), style.MinWidth(0))
		if monospace {
			mono(t)
		}
	})
}

// badge is a small neutral pill ("Latest", "Deleted").
func badge(label string) ui.Element {
	return ui.Box().Key("badge:"+label).Style(
		style.Padding(1, 6), style.Radius(RadiusSmall),
		bgTok(func(k tokens) style.Color { return k.ActiveFill }),
		style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
	).Children(func() {
		ui.Text(label).Style(style.FontSize(sizeSecondary), style.FontWeight(500), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
	})
}

// noteLine is a muted one-line note with an optional leading icon.
func noteLine(s string) {
	mutedText(s).Style(style.SingleLine(true))
}

// errorLine is a danger icon with a wrapping message.
func errorLine(msg string) {
	resultLine("circle-alert", style.Palette.Danger, msg)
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
