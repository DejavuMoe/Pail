package main

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// versionsForm is the Versions tab of a single object.
type versionsForm struct {
	key   string
	gen   int
	state loadPhase
	rows  []core.Version
	err   string
	sel   map[string]bool // version IDs chosen for a group action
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

// listKeyVersions pages through ListVersions for one key. The service lists a
// folder, so the key's folder is listed from just before the key and the paging
// stops at the first key past it.
func (a *app) listKeyVersions(ctx context.Context, loc Scope, key string) ([]core.Version, error) {
	dir := ""
	if i := strings.LastIndexByte(key, '/'); i >= 0 {
		dir = key[:i+1]
	}
	l := Scope{AccountID: loc.AccountID, Bucket: loc.Bucket, Prefix: dir}
	km, vm := keyMarkerBefore(key), ""
	var out []core.Version
	for pages := 0; pages < 200; pages++ {
		pg, err := a.svc.ListVersions(ctx, l, km, vm)
		if err != nil {
			return nil, err
		}
		beyond := false
		for _, v := range pg.Versions {
			switch {
			case v.Key == key:
				out = append(out, v)
			case v.Key > key:
				beyond = true
			}
		}
		if beyond || (pg.NextKeyMarker == "" && pg.NextVersionMarker == "") {
			break
		}
		km, vm = pg.NextKeyMarker, pg.NextVersionMarker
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

// ensureVersions loads the versions of the selected object when the tab opens.
func (a *app) ensureVersions() {
	f := &a.mg.vers
	keys := a.selectedKeys()
	if a.inspTab != 4 || len(keys) != 1 || strings.HasSuffix(keys[0], "/") || a.mg.del.on {
		return
	}
	key := keys[0]
	if f.key == key && f.state != loadNone {
		return
	}
	*f = versionsForm{key: key, state: loadBusy, gen: f.gen + 1}
	a.notifyHead()
	gen, loc := f.gen, a.scope
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		rows, err := a.listKeyVersions(ctx, loc, key)
		return func() {
			f := &a.mg.vers
			if f.gen != gen {
				return
			}
			if err != nil {
				f.state, f.err = loadFailed, plainError(err, locales.VersionsListWhat())
				a.notifyHead()
				return
			}
			f.state, f.rows = loadReady, rows
			a.notifyHead()
		}
	})
}

func (a *app) refreshVersions() {
	a.mg.vers.state = loadNone
	a.notifyHead()
	a.ensureVersions()
}

// versionsShow reports whether the Versions tab lists the versions of key in
// loc: an action on the versions of one object refreshes only its own list.
func (a *app) versionsShow(loc Scope, key string) bool {
	return loc.AccountID == a.scope.AccountID && loc.Bucket == a.scope.Bucket && a.mg.vers.key == key
}

// versionsTab lists every version of the selected object.
func (a *app) versionsTab() {
	type verKey struct {
		tab   int
		key   string
		state loadPhase
		del   bool
	}
	ui.Watch(func() verKey {
		a.headRev.Get()
		a.listingRev.Get()
		a.selSet.Len()
		key, ok := a.soleSelected()
		if !ok {
			key = ""
		}
		return verKey{
			tab:   a.inspTabSig.Get(),
			key:   key,
			state: a.mg.vers.state,
			del:   a.deletedModeSig.Get(),
		}
	}, func(_, _ verKey) {
		a.ensureVersions()
	})

	ui.Dynamic(func() {
		a.headRev.Get()
		a.langRev.Get()
		f := &a.mg.vers
		switch f.state {
		case loadNone, loadBusy:
			loadingLine(locales.VersionsLoading())
			return
		case loadFailed:
			errorLine(f.err)
			ghostButton(iconOf("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false).Style(s.AlignSelf(s.Start)).OnClick(a.refreshVersions)
			return
		}
		if len(f.rows) == 0 {
			emptyBlock("history", locales.VersionsNone(), "", 200)
			return
		}
		loc := a.scope
		ui.Column().Style(s.Gap(8)).Children(func() {
			if n := len(f.sel); n > 0 {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Text(locales.VersionsSelected(n)).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text), s.Grow(1))
					refs := a.selectedVersionRefs()
					real := 0
					for _, r := range f.rows {
						if f.sel[r.VersionID] && !r.DeleteMarker {
							real++
						}
					}
					if real > 0 {
						iconButton(iconOf("download"), locales.VersionsDownloadChosen()).OnClick(func() {
							a.downloadVersions(loc, a.downloadableRefs())
						})
					}
					iconButton(iconOf("trash-2"), locales.VersionsDeleteChosen()).OnClick(func() {
						a.askDeleteVersions(loc, refs)
					})
				})
			}
			for _, v := range f.rows {
				a.versionRow(loc, v)
			}
		})
	})
}

func (a *app) selectedVersionRefs() []core.ObjectRef {
	f := &a.mg.vers
	var out []core.ObjectRef
	for _, v := range f.rows {
		if f.sel[v.VersionID] {
			out = append(out, core.ObjectRef{Key: v.Key, VersionID: v.VersionID})
		}
	}
	return out
}

func (a *app) downloadableRefs() []core.ObjectRef {
	f := &a.mg.vers
	var out []core.ObjectRef
	for _, v := range f.rows {
		if f.sel[v.VersionID] && !v.DeleteMarker {
			out = append(out, core.ObjectRef{Key: v.Key, VersionID: v.VersionID})
		}
	}
	return out
}

func (a *app) versionRow(loc Scope, v core.Version) {
	f := &a.mg.vers
	on := f.sel[v.VersionID]
	ref := core.ObjectRef{Key: v.Key, VersionID: v.VersionID}
	row := ui.ButtonBase().Key("ver:"+v.VersionID).
		Label(locales.VersionsVersionLabel(shortVersion(v.VersionID))).
		Checked(on).
		Style(
			s.Padding(4, 8), s.Radius(RadiusControl), s.Gap(6), s.Align(s.Center), s.NoShrink(true),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Checked(s.Background(s.Palette.Selection)),
		)
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				col := s.Palette.Text
				if v.DeleteMarker {
					col = s.Palette.TextMuted
					ui.Icon(iconOf("trash-x")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				}
				text := humanBytes(v.Size)
				if v.DeleteMarker {
					text = locales.VersionsDeleteMarker()
				}
				ui.Text(text).Style(s.FontSize(sizeBody), s.TextColor(col), s.SingleLine(true))
				if v.Latest {
					badge(locales.VersionsLatest())
				}
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(formatTime(v.Modified)).Style(s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true))
				mono(ui.Text(shortVersion(v.VersionID)).Style(s.FontSize(sizeLabel), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true)))
			})
		})
		if !v.DeleteMarker {
			iconButton(iconOf("download"), locales.VersionsDownloadThis()).OnClick(func() {
				a.downloadVersions(loc, []core.ObjectRef{ref})
			})
			iconButton(iconOf("link"), locales.VersionsSignedFor()).OnClick(func() {
				a.openSigned([]string{v.Key}, v.VersionID)
			})
			if !v.Latest {
				iconButton(iconOf("undo-2"), locales.VersionsRestoreThis()).OnClick(func() {
					a.restoreVersion(loc, ref)
				})
			}
		}
		iconButton(iconOf("trash-2"), locales.VersionsDeleteThis()).OnClick(func() {
			a.askDeleteVersions(loc, []core.ObjectRef{ref})
		})
	})
	vid := v.VersionID
	row.OnClick(func() {
		if f.sel == nil {
			f.sel = map[string]bool{}
		}
		if f.sel[vid] {
			delete(f.sel, vid)
		} else {
			f.sel[vid] = true
		}
		a.notifyHead()
	})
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
	a.confirm = confirmState{
		open: true, title: title, rows: rows, danger: true,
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
							a.mg.vers.sel = nil
							a.refreshVersions()
						}
						a.headTouched(loc, false, keys...)
						a.reloadSame(loc)
					})
				}
			})
		},
	}
	a.notifyDlg()
}

// ---- deleted items ------------------------------------------------------------------------

// deletedMode lists the keys of the open folder whose latest version is a
// delete marker, so they can be restored.
type deletedMode struct {
	on     bool
	bucket string
	keys   map[string]bool
}

func (a *app) isDeletedRow(key string) bool { return a.mg.del.on && a.mg.del.keys[key] }

// toggleDeleted switches between the live listing and the deleted items.
func (a *app) toggleDeleted() {
	d := &a.mg.del
	if !a.browsing() {
		return
	}
	d.on = !d.on
	if d.on {
		a.objOps.flat = false // the deleted listing is a folder view
	}
	d.bucket = a.scope.Bucket
	if !d.on {
		d.keys = nil
	}
	a.selSet.Clear()
	a.cursor = -1
	a.resetHead()
	a.notifyListing()
	a.reload()
}

// reloadHook sends reload to the deleted listing while that mode is on; it
// reports whether it took the reload.
func (a *app) reloadHook() bool {
	d := &a.mg.del
	if !d.on {
		return false
	}
	if d.bucket != a.scope.Bucket {
		d.on, d.keys = false, nil
		a.notifyListing()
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
	gen, scope := a.listGen, a.scope
	a.loading, a.listErr = true, ""
	a.notifyListing()
	go func() {
		entries, err := a.collectDeleted(ctx, scope)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if gen != a.listGen {
				return
			}
			a.loading = false
			if err != nil {
				a.listErr = plainError(err, locales.VersionsListDeletedWhat())
				a.notifyListing()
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
			a.notifyListing()
		})
	}()
}

// collectDeleted returns the sub-folders of scope and its deleted keys.
func (a *app) collectDeleted(ctx context.Context, scope Scope) ([]core.Entry, error) {
	var out []core.Entry
	token := ""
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
	km, vm := "", ""
	for pages := 0; pages < 1000; pages++ {
		pg, err := a.svc.ListVersions(ctx, scope, km, vm)
		if err != nil {
			return nil, err
		}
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
		if pg.NextKeyMarker == "" && pg.NextVersionMarker == "" {
			break
		}
		km, vm = pg.NextKeyMarker, pg.NextVersionMarker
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
	a.submitRestore(core.Selection{Location: a.scope, Keys: keys}, a.scope)
}

// restoreAll restores every deleted item below the open folder. Restoring
// deletes nothing (each item gets its latest version back, which deleting it
// again undoes), so the command itself is the decision.
func (a *app) restoreAll() {
	loc := a.scope
	a.submitRestore(core.Selection{Location: loc, All: true}, loc)
}

func (a *app) submitRestore(sel core.Selection, loc Scope) {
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
				a.selSet.Clear()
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

// deletedInspector is the detail panel while deleted items are listed.
func (a *app) deletedInspector() {
	keys := a.selectedKeys()
	if len(keys) == 1 && !strings.HasSuffix(keys[0], "/") {
		idx, ok := a.byKey[keys[0]]
		if ok && idx >= 0 && idx < len(a.rows) {
			e := a.rows[idx]
			a.header("trash-2", e.Name, locales.VersionsDeletedLabel())
			kvTable([]KV{{locales.VersionsDeletedLabel(), formatTime(e.Modified)}, {locales.CommonSize(), humanBytes(e.Size)}, {locales.CommonKey(), e.Key}}, false,
				kvCopy{}, kvCopy{}, kvCopy{locales.InspectorCopyKey(), locales.InspectorCopiedKey()})
		}
	} else {
		a.header("trash-2", locales.CommonItems(len(keys)), locales.VersionsDeletedItems())
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		secondaryButton(locales.CommonRestore(), false).OnClick(func() {
			a.restoreSelected()
		})
	})
}
