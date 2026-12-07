package main

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The version lists are paged by the service, and a service that never ends a
// listing (a cursor that comes back, or one that goes on and on) must not keep
// a request for ever: a listing stops at these many pages, and says so.
const (
	versionPageCap = 200  // pages of one object's versions
	deletedPageCap = 1000 // pages of a folder's versions, to find what was deleted
)

var (
	errVersionsLoop = versionsErr{loop: true} // the service repeated a page position
	errVersionsCap  = versionsErr{}           // the list was stopped at its cap, after any number of pages
	errListingLoop  = errors.New("the service repeated a continuation token of the listing, so the listing was stopped")
)

// versionsErr is why a version list was stopped, said in the language the app
// shows when it is told.
type versionsErr struct {
	loop  bool // the service repeated a page position
	pages int  // otherwise: the list was stopped after this many pages
}

func (e versionsErr) Error() string {
	if e.loop {
		return locales.VersionsErrLoop()
	}
	return locales.VersionsErrCap(e.pages)
}

// Is matches the kind of stop: errVersionsCap is any list stopped at its cap.
func (e versionsErr) Is(target error) bool {
	t, ok := target.(versionsErr)
	return ok && t.loop == e.loop
}

// versionsTarget is what the versions read asks: the one object that is chosen,
// in the folder the table shows. The zero target (nothing chosen, several, a
// folder, deleted items listed) reads nothing.
type versionsTarget struct {
	scope Scope
	key   string
}

// versionsAnswer is what the read brings: the versions of target.
type versionsAnswer struct {
	target versionsTarget
	rows   []core.Version
}

// versionsData is what the Versions tab shows: the versions once ready, or why
// they could not be listed (failed); until either they are on their way.
type versionsData struct {
	ready  bool
	failed bool
	rows   []core.Version
	err    string
	sel    map[string]bool // version IDs chosen for a group action; replaced, never edited
}

// versionsSource is the target of the versions read, read tracked.
func (a *app) versionsSource() versionsTarget {
	sc := a.scopeSig.Get()
	if a.deletedModeSig.Get() || len(a.selectedKeys()) != 1 {
		return versionsTarget{}
	}
	ks := a.selectedKeys()
	if len(ks) != 1 || strings.HasSuffix(ks[0], "/") {
		return versionsTarget{}
	}
	return versionsTarget{scope: sc, key: ks[0]}
}

// versionsForm is the Versions tab of a single object. The read goes with the
// tab: it is made when the tab is built and ends, with any request on its way,
// when the tab goes.
type versionsForm struct {
	st   *ui.Store[versionsData]
	read viewRead[versionsAnswer]
	live bool
	key  string // the object the tab lists, "" while no single object is chosen
}

func (f *versionsForm) s() *ui.Store[versionsData] {
	if f.st == nil {
		f.st = ui.NewStore(versionsData{})
	}
	return f.st
}

func (f *versionsForm) update(fn func(d *versionsData)) {
	f.s().Update(fn)
}

func (f *versionsForm) data() versionsData { return f.s().Peek() }

// reset empties the tab, as when the folder is left.
func (f *versionsForm) reset() {
	f.key = ""
	f.update(func(d *versionsData) { *d = versionsData{} })
}

// again reads the versions anew, keeping what is on show until they land.
func (f *versionsForm) again() {
	if !f.live || f.key == "" {
		return
	}
	f.read.refresh()
}

// setSel chooses exactly the versions ids (none: nil).
func (f *versionsForm) setSel(ids map[string]bool) {
	f.update(func(d *versionsData) { d.sel = ids })
}

// toggle chooses a version that is not, and drops one that is.
func (f *versionsForm) toggle(id string) {
	f.update(func(d *versionsData) {
		n := make(map[string]bool, len(d.sel)+1)
		for k := range d.sel {
			n[k] = true
		}
		if n[id] {
			delete(n, id)
		} else {
			n[id] = true
		}
		if len(n) == 0 {
			n = nil
		}
		d.sel = n
	})
}

// onlyChosen is the version chosen for key when exactly one is.
func (f *versionsForm) onlyChosen(key string) (string, bool) {
	d := f.data()
	if f.key != key || len(d.sel) != 1 {
		return "", false
	}
	for id := range d.sel {
		return id, true
	}
	return "", false
}

// keyMarkerBefore returns a key marker that sorts just below key, so listing
// versions from it starts at key instead of at the beginning of its folder.
func keyMarkerBefore(key string) string {
	if key == "" {
		return ""
	}
	last := key[len(key)-1]
	if last <= 0x21 || last >= 0x7f {
		return ""
	}
	return key[:len(key)-1] + string(rune(last-1))
}

// versionCursor is the position a page of versions starts at.
type versionCursor struct{ key, version string }

// walkVersions pages through a version list from (km, vm), handing each page to
// visit, which returns true when it has seen enough. A position asked for twice
// means the service does not move on (errVersionsLoop); a list still going after
// limit pages is stopped (errVersionsCap): neither is passed off as the whole
// list.
func walkVersions(page func(km, vm string) (core.VersionPage, error), km, vm string, limit int, visit func(core.VersionPage) bool) error {
	seen := map[versionCursor]bool{}
	for pages := 0; pages < limit; pages++ {
		seen[versionCursor{km, vm}] = true
		pg, err := page(km, vm)
		if err != nil {
			return err
		}
		if visit(pg) || (pg.NextKeyMarker == "" && pg.NextVersionMarker == "") {
			return nil
		}
		next := versionCursor{pg.NextKeyMarker, pg.NextVersionMarker}
		if seen[next] {
			return errVersionsLoop
		}
		km, vm = next.key, next.version
	}
	return versionsErr{pages: limit}
}

// listKeyVersions pages through ListVersions for one key. The service lists a
// folder, so the key's folder is listed from just before the key and the paging
// stops at the first key past it. A position asked for twice means the service
// does not move on (errVersionsLoop); a list that is still going after
// versionPageCap pages is stopped (errVersionsCap): neither is passed off as the
// whole list.
func (a *app) listKeyVersions(ctx context.Context, loc Scope, key string) ([]core.Version, error) {
	dir := ""
	if i := strings.LastIndexByte(key, '/'); i >= 0 {
		dir = key[:i+1]
	}
	l := Scope{AccountID: loc.AccountID, Bucket: loc.Bucket, Prefix: dir}
	var out []core.Version
	err := walkVersions(func(km, vm string) (core.VersionPage, error) {
		return a.svc.ListVersions(ctx, l, km, vm)
	}, keyMarkerBefore(key), "", versionPageCap, func(pg core.VersionPage) bool {
		beyond := false
		for _, v := range pg.Versions {
			switch {
			case v.Key == key:
				out = append(out, v)
			case v.Key > key:
				beyond = true
			}
		}
		return beyond
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(x, y core.Version) int {
		if x.Latest != y.Latest {
			if x.Latest {
				return -1
			}
			return 1
		}
		return y.Modified.Compare(x.Modified)
	})
	return out, nil
}

// mount makes the versions read for the tab being built, and has the tab
// follow it: it starts over for each object chosen, at once, and takes the
// answer as it lands.
func (f *versionsForm) mount(a *app) {
	r := viewAsync(a, 60*time.Second, a.versionsSource, func(ctx context.Context, t versionsTarget) (versionsAnswer, error) {
		if t.key == "" {
			return versionsAnswer{}, nil
		}
		rows, err := a.listKeyVersions(ctx, t.scope, t.key)
		return versionsAnswer{target: t, rows: rows}, err
	})
	f.read, f.live = r, true
	ui.OnCleanup(func() {
		f.live = false
		f.read = viewRead[versionsAnswer]{}
	})
	ui.Watch(a.versionsSource, func(t, _ versionsTarget) {
		same := t.key != "" && f.key == t.key && f.data().rows != nil
		f.key = t.key
		f.update(func(d *versionsData) {
			if same {
				// The tab was made again for the object it showed (the body is
				// rebuilt when the listing reloads): what was chosen stays.
				d.ready, d.failed = false, false
				return
			}
			*d = versionsData{}
		})
	})
	ui.WatchFunc(func() landed[versionsAnswer] { return r.x.Get() }, func(l, _ landed[versionsAnswer]) {
		cur := ui.Untrack(a.versionsSource)
		if cur.key == "" || (l.err == nil && l.val.target != cur) {
			return // an answer for an object that is not the one chosen now
		}
		if l.err != nil {
			f.update(func(d *versionsData) {
				d.ready, d.failed, d.err = false, true, plainError(l.err, locales.VersionsListWhat())
			})
			return
		}
		f.update(func(d *versionsData) {
			d.ready, d.failed, d.rows, d.err = true, false, l.val.rows, ""
			// A version that is gone is no longer chosen.
			if len(d.sel) > 0 {
				keep := map[string]bool{}
				for _, v := range d.rows {
					if d.sel[v.VersionID] {
						keep[v.VersionID] = true
					}
				}
				if len(keep) == 0 {
					keep = nil
				}
				d.sel = keep
			}
		})
	}, func(x, y landed[versionsAnswer]) bool { return x.n == y.n })
}

// refreshVersions reads the versions of the tab again.
func (a *app) refreshVersions() {
	f := &a.mg.vers
	if !f.live {
		return
	}
	f.update(func(d *versionsData) { d.ready, d.failed = false, false })
	f.read.refresh()
}

// versionsShow reports whether the Versions tab lists the versions of key in
// loc: an action on the versions of one object refreshes only its own list.
func (a *app) versionsShow(loc Scope, key string) bool {
	t := ui.Untrack(a.versionsSource)
	return a.mg.vers.live && t.key == key && loc.AccountID == t.scope.AccountID && loc.Bucket == t.scope.Bucket
}

// versionsKind is the shape of the Versions tab.
type versionsKind uint8

const (
	versionsLoading versionsKind = iota
	versionsFailed
	versionsEmpty
	versionsList
)

// versionsTab lists every version of the selected object.
func (a *app) versionsTab() {
	f := &a.mg.vers
	f.mount(a)
	st := f.s()
	kind := st.Select(func(d *versionsData) versionsKind {
		switch {
		case d.failed:
			return versionsFailed
		case !d.ready:
			return versionsLoading
		case len(d.rows) == 0:
			return versionsEmpty
		}
		return versionsList
	})
	ui.DynamicOn(kind.Get, func(k versionsKind) {
		switch k {
		case versionsLoading:
			loadingLine(locales.VersionsLoading)
		case versionsFailed:
			errorLine(st.Select(func(d *versionsData) string { return d.err }).Get)
			retry := ghostButton(iconOf("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false).Style(s.AlignSelf(s.Start))
			retry.Label(locales.CommonRetry)
			retry.Tooltip(locales.CommonRetry)
			retry.OnClick(a.refreshVersions)
		case versionsEmpty:
			emptyBound("history", locales.VersionsNone, 200)
		default:
			a.versionsBody(f)
		}
	})
}

// versionsBody is the list of versions with its group actions.
func (a *app) versionsBody(f *versionsForm) {
	st := f.s()
	chosen := st.Select(func(d *versionsData) int { return len(d.sel) })
	real := st.Select(func(d *versionsData) int {
		n := 0
		for _, r := range d.rows {
			if d.sel[r.VersionID] && !r.DeleteMarker {
				n++
			}
		}
		return n
	})
	loc := func() Scope { return ui.Untrack(a.versionsSource).scope }
	ui.Column().Style(s.Gap(8)).Children(func() {
		ui.Show(func() bool { return chosen.Get() > 0 }, func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return locales.VersionsSelected(chosen.Get()) }).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text), s.Grow(1))
				ui.Show(func() bool { return real.Get() > 0 }, func() {
					boundIconButton("download", locales.VersionsDownloadChosen).OnClick(func() {
						a.downloadVersions(loc(), a.downloadableRefs())
					})
				})
				boundIconButton("trash-2", locales.VersionsDeleteChosen).OnClick(func() {
					a.askDeleteVersions(loc(), a.selectedVersionRefs())
				})
			})
		})
		ui.ForStore(st.Field(func(d *versionsData) *[]core.Version { return &d.rows }), func(v core.Version) string { return v.VersionID }, func(row *ui.Store[core.Version]) {
			a.versionRow(f, row)
		})
	})
}

func (a *app) selectedVersionRefs() []core.ObjectRef {
	d := a.mg.vers.data()
	var out []core.ObjectRef
	for _, v := range d.rows {
		if d.sel[v.VersionID] {
			out = append(out, core.ObjectRef{Key: v.Key, VersionID: v.VersionID})
		}
	}
	return out
}

func (a *app) downloadableRefs() []core.ObjectRef {
	d := a.mg.vers.data()
	var out []core.ObjectRef
	for _, v := range d.rows {
		if d.sel[v.VersionID] && !v.DeleteMarker {
			out = append(out, core.ObjectRef{Key: v.Key, VersionID: v.VersionID})
		}
	}
	return out
}

// versionRow is the row of one version. A version's size, time and marker do
// not change; only whether it is the latest, and whether it is chosen, do.
func (a *app) versionRow(f *versionsForm, row *ui.Store[core.Version]) {
	v := row.Peek()
	vid := v.VersionID
	loc := func() Scope { return ui.Untrack(a.versionsSource).scope }
	ref := core.ObjectRef{Key: v.Key, VersionID: vid}
	latest := row.Select(func(x *core.Version) bool { return x.Latest })
	on := f.s().Select(func(d *versionsData) bool { return d.sel[vid] })
	btn := ui.ButtonBase().Key("ver:"+vid).
		Label(func() string { return locales.VersionsVersionLabel(shortVersion(vid)) }).
		Checked(on).
		Style(
			s.Padding(4, 8), s.Radius(RadiusControl), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Checked(s.Background(s.Palette.Selection)),
		)
	btn.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				col := s.Palette.Text
				if v.DeleteMarker {
					col = s.Palette.TextMuted
					ui.Icon(iconOf("trash-x")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
					ui.Text(locales.VersionsDeleteMarker).Style(s.FontSize(sizeBody), s.TextColor(col), s.SingleLine(true))
				} else {
					ui.Text(func() string { return humanBytes(v.Size) }).Style(s.FontSize(sizeBody), s.TextColor(col), s.SingleLine(true))
				}
				ui.Show(latest, func() { badge(locales.VersionsLatest) })
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return formatTime(v.Modified) }).Style(s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true))
				mono(ui.Text(shortVersion(vid)).Style(s.FontSize(sizeLabel), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true)))
			})
		})
		if !v.DeleteMarker {
			boundIconButton("download", locales.VersionsDownloadThis).OnClick(func() {
				a.downloadVersions(loc(), []core.ObjectRef{ref})
			})
			boundIconButton("link", locales.VersionsSignedFor).OnClick(func() {
				a.openSigned([]string{v.Key}, vid)
			})
			ui.Show(func() bool { return !latest.Get() }, func() {
				boundIconButton("undo-2", locales.VersionsRestoreThis).OnClick(func() {
					a.restoreVersion(loc(), ref)
				})
			})
		}
		boundIconButton("trash-2", locales.VersionsDeleteThis).OnClick(func() {
			a.askDeleteVersions(loc(), []core.ObjectRef{ref})
		})
	})
	btn.OnClick(func() { f.toggle(vid) })
}

// downloadVersions saves specific versions into the download folder.
func (a *app) downloadVersions(loc Scope, refs []core.ObjectRef) {
	if len(refs) == 0 {
		return
	}
	dir := a.svc.Settings().DefaultDownloadDir
	go func() {
		d := dir
		if d == "" {
			ds := a.pick(true)
			if len(ds) == 0 {
				return
			}
			d = ds[0]
		}
		a.post(func() {
			a.bg(func() func() {
				gid, err := a.svc.Download(core.DownloadRequest{Source: loc, Versions: refs, DestDir: d, Conflict: a.svc.Settings().Conflict})
				return func() {
					if err != nil {
						a.toast(locales.VersionsDownloadFailed(humanError(err)))
						return
					}
					a.setTransfersOpen(true)
					a.setTransTab(0)
					a.addWatch(gid, &watch{loc: loc, kind: "download", dest: d})
				}
			})
		})
	}()
}

func (a *app) restoreVersion(loc Scope, ref core.ObjectRef) {
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		err := a.svc.RestoreVersion(ctx, loc, ref)
		return func() {
			if err != nil {
				a.toast(locales.VersionsRestoreFailed(humanError(err)))
				return
			}
			a.toast(locales.VersionsRestored(shortVersion(ref.VersionID)))
			if a.versionsShow(loc, ref.Key) {
				a.refreshVersions()
			}
			a.headTouched(loc, false, ref.Key)
			a.reloadSame(loc)
		}
	})
}

// askDeleteVersions confirms the permanent removal of versions.
func (a *app) askDeleteVersions(loc Scope, refs []core.ObjectRef) {
	if len(refs) == 0 {
		return
	}
	rows := append(a.scopeRows(loc), KV{locales.VersionsObject(), refs[0].Key})
	title, message, action := locales.VersionsDeleteOneTitle(), locales.VersionsDeleteOneMsg(), locales.VersionsDeleteOneAction()
	if len(refs) == 1 {
		rows = append(rows, KV{locales.VersionsVersion(), shortVersion(refs[0].VersionID)})
	} else {
		title, message, action = locales.VersionsDeleteManyTitle(), locales.VersionsDeleteManyMsg(), locales.VersionsDeleteManyAction()
		rows = append(rows, KV{locales.VersionsVersions(), locales.CommonVersions(len(refs))})
	}
	a.askConfirm(confirmState{
		title: title, rows: rows, danger: true,
		message: message, action: action,
		run: func() {
			a.bg(func() func() {
				id, err := a.svc.DeleteVersions(loc, refs)
				return func() {
					if err != nil {
						a.toast(locales.VersionsDeleteFailed(humanError(err)))
						return
					}
					a.follow(id, func(t Task) {
						sum := a.bulkSummary(t)
						switch {
						case sum.failed > 0 && sum.ok == 0:
							a.toast(locales.VersionsDeleteFailed(sum.firstErr))
						case sum.failed > 0:
							a.toast(locales.VersionsDeletedPartial(sum.ok, sum.failed))
						default:
							a.toast(locales.VersionsDeletedCount(sum.ok))
						}
						keys := make([]string, 0, len(refs))
						for _, r := range refs {
							keys = append(keys, r.Key)
						}
						if slices.ContainsFunc(keys, func(k string) bool { return a.versionsShow(loc, k) }) {
							a.mg.vers.setSel(nil)
							a.refreshVersions()
						}
						a.headTouched(loc, false, keys...)
						a.reloadSame(loc)
					})
				}
			})
		},
	})
}

// ---- deleted items ------------------------------------------------------------------------

// deletedMode lists the keys of the open folder whose latest version is a
// delete marker, so they can be restored. deletedModeSig says whether the
// table shows them.
type deletedMode struct {
	bucket string
	keys   map[string]bool
}

func (a *app) isDeletedRow(key string) bool {
	return a.deletedModeSig.Peek() && a.mg.del.keys[key]
}

// toggleDeleted switches between the live listing and the deleted items.
func (a *app) toggleDeleted() {
	d := &a.mg.del
	if !a.browsing() {
		return
	}
	on := !a.deletedModeSig.Peek()
	if on {
		a.flatSig.Set(false) // the deleted listing is a folder view
	}
	d.bucket = a.scopeSig.Peek().Bucket
	if !on {
		d.keys = nil
	}
	a.deletedModeSig.Set(on)
	a.selSet.Clear()
	a.cursor = -1
	a.resetHead()
	a.reload()
}

// reloadHook sends reload to the deleted listing while that mode is on; it
// reports whether it took the reload.
func (a *app) reloadHook() bool {
	d := &a.mg.del
	if !a.deletedModeSig.Peek() {
		return false
	}
	if d.bucket != a.scopeSig.Peek().Bucket {
		d.keys = nil
		a.deletedModeSig.Set(false)
		return false
	}
	a.reloadDeleted()
	return true
}

func (a *app) reloadDeleted() {
	if a.cancelList != nil {
		a.cancelList()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancelList = cancel
	a.listGen++
	gen, scope := a.listGen, a.scopeSig.Peek()
	a.setListState(true, "")
	go func() {
		defer cancel()
		entries, err := a.collectDeleted(ctx, scope)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if gen != a.listGen {
				return
			}
			if err != nil {
				a.setListState(false, plainError(err, locales.VersionsListDeletedWhat()))
				return
			}
			keys := map[string]bool{}
			for _, e := range entries {
				if !e.Folder {
					keys[e.Key] = true
				}
			}
			a.mg.del.keys = keys
			a.setRaw(entries, nil, true)
			a.rawGen++
			a.rowsDirty = true
			a.pruneSelection()
			a.applySelectAfter()
			a.setLoading(false)
		})
	}()
}

// collectDeleted returns the sub-folders of scope and its deleted keys.
func (a *app) collectDeleted(ctx context.Context, scope Scope) ([]core.Entry, error) {
	var out []core.Entry
	token := ""
	seenTokens := map[string]bool{}
	for {
		pg, err := a.svc.List(ctx, scope, core.ListOptions{Token: token})
		if err != nil {
			return nil, err
		}
		for _, e := range pg.Entries {
			if e.Folder {
				out = append(out, e)
			}
		}
		if pg.NextToken == "" {
			break
		}
		// A token asked for before (or the one just used) means the service
		// does not move on: stop before sending that request again.
		seenTokens[token] = true
		if seenTokens[pg.NextToken] {
			return nil, errListingLoop
		}
		token = pg.NextToken
	}
	type info struct {
		size     int64
		class    string
		hasSize  bool
		modified time.Time
		deleted  bool
	}
	keys := map[string]*info{}
	var order []string
	err := walkVersions(func(km, vm string) (core.VersionPage, error) {
		return a.svc.ListVersions(ctx, scope, km, vm)
	}, "", "", deletedPageCap, func(pg core.VersionPage) bool {
		for _, v := range pg.Versions {
			if strings.HasSuffix(v.Key, "/") {
				continue
			}
			in := keys[v.Key]
			if in == nil {
				in = &info{}
				keys[v.Key] = in
				order = append(order, v.Key)
			}
			if v.DeleteMarker {
				if v.Latest {
					in.deleted, in.modified = true, v.Modified
				}
				continue
			}
			if !in.hasSize {
				in.size, in.class, in.hasSize = v.Size, v.StorageClass, true
			}
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	for _, k := range order {
		in := keys[k]
		if !in.deleted {
			continue
		}
		out = append(out, core.Entry{Key: k, Name: path.Base(k), Size: in.size, Modified: in.modified, StorageClass: in.class})
	}
	return out, nil
}

// restoreSelected undeletes the chosen rows.
func (a *app) restoreSelected() {
	var keys []string
	for _, k := range a.selectedKeys() {
		if a.isDeletedRow(k) || strings.HasSuffix(k, "/") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	a.submitRestore(core.Selection{Location: a.scopeSig.Peek(), Keys: keys}, a.scopeSig.Peek())
}

// restoreAll restores every deleted item below the open folder. Restoring
// deletes nothing (each item gets its latest version back, which deleting it
// again undoes), so the command itself is the decision.
func (a *app) restoreAll() {
	loc := a.scopeSig.Peek()
	a.submitRestore(core.Selection{Location: loc, All: true}, loc)
}

// restoreChoice is the folder and the rows chosen when an action started. The
// generation counts every change of the choice, so one made again (X, Y, X) is
// told from the one the action started with, which the rows alone cannot.
type restoreChoice struct {
	scope Scope
	gen   uint64
	sig   string
}

func (a *app) choice() restoreChoice {
	return restoreChoice{scope: a.scopeSig.Peek(), gen: a.selGen(), sig: a.selectionSig()}
}

// held reports whether the choice is still the one c was taken from.
func (c restoreChoice) held(a *app) bool {
	return a.scopeSig.Peek() == c.scope && a.selGen() == c.gen && a.selectionSig() == c.sig
}

func (a *app) submitRestore(sel core.Selection, loc Scope) {
	// What is chosen, and where, when the restore starts: its end clears that
	// choice, and leaves alone any other the user made, or any other folder
	// they went to, while it ran.
	chosen := a.choice()
	a.bg(func() func() {
		id, err := a.svc.RestoreDeleted(sel)
		return func() {
			if err != nil {
				a.toast(locales.VersionsRestoreFailed(humanError(err)))
				return
			}
			a.follow(id, func(t Task) {
				sum := a.bulkSummary(t)
				switch {
				case sum.failed > 0 && sum.ok == 0:
					a.toast(locales.VersionsRestoreItemsFailed(sum.firstErr))
				case sum.failed > 0:
					a.toast(locales.VersionsRestoredPartial(sum.ok, sum.failed))
				case sum.ok == 0:
					a.toast(locales.VersionsNothingToRestore())
				default:
					a.toast(locales.VersionsRestoredItems(sum.ok))
				}
				if chosen.held(a) {
					a.selSet.Clear()
				}
				a.reloadSame(loc)
			})
		}
	})
}

// ghostToggle is a ghost button with a label that rests on ActiveFill while on.
// A disabled toggle's tip says why it is off: mygo shows the tip of a disabled
// element.
func ghostToggle(icon *ui.SVG, label, tip string, on, disabled, iconOnly bool) ui.Element {
	attrs := []s.Attr{
		s.Radius(RadiusControl), s.Height(28), s.Gap(6),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Checked(s.Background(ldActiveFill), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent), s.BorderWidth(0)),
	}
	if iconOnly {
		attrs = append(attrs, s.Width(28), s.Padding(0))
	} else {
		attrs = append(attrs, s.Padding(0, 8))
	}
	b := ui.ButtonBase().Key("toggle:" + label).Label(label).Tooltip(tip).Checked(on).Disabled(disabled).Style(attrs...)
	return b.Children(func() {
		col, w := s.Palette.TextMuted, s.Weight(400)
		if on {
			col, w = s.Palette.Text, s.Weight(500)
		}
		ui.Icon(icon).Style(s.FontSize(14), s.TextColor(col))
		if !iconOnly {
			ui.Text(label).Style(s.FontSize(sizeBody), s.FontWeight(w), s.TextColor(s.Palette.Text), s.SingleLine(true))
		}
	})
}

// deletedInspector is the detail panel while deleted items are listed: key is
// the one object chosen, "" for a folder or several.
func (a *app) deletedInspector(key string) {
	if key != "" && !strings.HasSuffix(key, "/") {
		ent := a.entryMemo(key)
		headerLine("trash-2", func() string { return ent.Get().Name }, locales.VersionsDeletedLabel)
		kvTable(
			kvEntry{label: locales.VersionsDeletedLabel, value: func() string { return formatTime(ent.Get().Modified) }},
			kvEntry{label: locales.CommonSize, value: func() string { return humanBytes(ent.Get().Size) }},
			kvEntry{label: locales.CommonKey, value: func() string { return ent.Get().Key }, cp: kvCopy{locales.InspectorCopyKey, locales.InspectorCopiedKey}},
		)
	} else {
		headerLine("trash-2", func() string { return locales.CommonItems(a.selectedCount()) }, locales.VersionsDeletedItems)
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		restore := secondaryButton(locales.CommonRestore(), false)
		restore.Label(locales.CommonRestore)
		restore.OnClick(func() {
			a.restoreSelected()
		})
	})
}
