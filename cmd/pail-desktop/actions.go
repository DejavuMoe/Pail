package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// bg runs work on a goroutine and applies the function it returns on the UI
// thread. It is how every one-shot Service call that can touch the network, the
// disk or the keyring is made; busyOps lets tests wait for the result.
//
// Work that is not one call and one answer counts busyOps itself or stays
// outside it: a folder listing posts a page at a time (loading says when it is
// done), CloudFront polls until the view closes, folder sizes and settings
// saves count themselves, and native pickers, notifications and the file
// manager are the system's, not the Service's.
func (a *app) bg(work func() func()) {
	a.busyOps.Add(1)
	go func() {
		apply := work()
		a.post(func() {
			// Retired once applied: work that apply starts is counted
			// before this ends, so the count never passes 0 between them.
			defer a.busyOps.Add(-1)
			if apply != nil {
				apply()
			}
		})
	}()
}

// timeout returns a context for one short request.
func (a *app) timeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(a.ctx, d)
}

// ---- watches: toasts and refreshes when a queued action finishes -----------------------

// watch follows one group or task until it has finished, then toasts the
// outcome and refreshes the listing when it changed the bucket.
type watch struct {
	loc  Scope
	kind string // "upload" | "download" | "delete" | "sync"
	dest string // download folder
	file string // the single downloaded file, when exactly one was asked for
	// remote is, for a sync, whether the run changes the bucket (an upload
	// sync); a download sync only writes local files.
	remote bool
}

// changesBucket reports whether what the watch follows changes the objects of
// its bucket: uploads, deletes and a sync that writes to it. A download changes
// nothing there, so the folder sizes computed and the listing on screen stay.
func (w *watch) changesBucket() bool {
	return w.kind == "upload" || w.kind == "delete" || w.kind == "sync" && w.remote
}

// addWatch starts following key (a group ID or task ID). Events that arrived
// before the watch existed are folded in first, so a very fast action is not
// missed.
func (a *app) addWatch(key string, w *watch) {
	a.watches[key] = w
	a.retryWatches[key] = w
	a.applyInbox()
	a.checkWatch(key)
}

// checkWatch finishes the watch of key once every task of it has finished. It
// judges by the outcomes delivered to the UI (a.tasks), not by the service's
// list: a Clear finished in the same batch as the finish has emptied that one
// already, while applyInbox settles the watches before it drops what was
// cleared.
func (a *app) checkWatch(key string) {
	w := a.watches[key]
	if w == nil {
		return
	}
	var group []Task
	result, grouped := a.svc.TaskGroup(key)
	if grouped && result.Pending > 0 {
		return
	}
	for _, t := range a.tasks {
		if t.GroupID == key || t.ID == key {
			group = append(group, t)
		}
	}
	if len(group) == 0 {
		return
	}
	for _, t := range group {
		if !t.Status.Finished() {
			return
		}
	}
	delete(a.watches, key)
	a.finishWatch(w, group, result, grouped)
}

func (a *app) finishWatch(w *watch, ts []Task, result core.TaskGroupResult, grouped bool) {
	var done, failed, canceled, items, itemsFailed int
	firstErr := ""
	for _, t := range ts {
		switch t.Status {
		case core.StatusSucceeded:
			if t.Kind != core.KindOther {
				done += t.ItemsDone - t.ItemsFailed - t.ItemsSkipped
			}
			items += t.ItemsDone - t.ItemsFailed - t.ItemsSkipped
		case core.StatusCanceled:
			canceled++
		default:
			failed++
			itemsFailed += t.ItemsFailed
			if firstErr == "" {
				firstErr = t.Err
			}
			if t.Status == core.StatusPartiallyFailed {
				items += t.ItemsDone - t.ItemsFailed - t.ItemsSkipped
			}
		}
	}
	if grouped {
		done, failed, canceled = result.Succeeded, result.Failed, result.Canceled
	}
	changes := w.changesBucket()
	if changes {
		a.dropSizes(w.loc) // where it changed things, not only where the table is
	}
	d, ran := groupDuration(ts)
	what := w.kind
	if w.kind == "sync" { // the list of recent operations has no line of its own for it
		what = tookDownload
		if w.remote {
			what = tookUpload
		}
	}
	op := opEntry{what: what, ran: ran, d: d, account: w.loc.AccountID, accountName: a.accountNameOf(w.loc.AccountID),
		where: scopeText(w.loc), n: done, bad: failed, err: firstErr}
	if w.kind == tookDelete {
		op.n, op.bad = items, itemsFailed
	}
	switch {
	case failed > 0:
		op.state = opFailed
	case canceled > 0:
		op.state = opCanceled
	}
	a.noteOp(op)
	if changes && w.loc.AccountID == a.scopeSig.Peek().AccountID && w.loc.Bucket == a.scopeSig.Peek().Bucket && a.scopeSig.Peek().Bucket != "" {
		a.reloadQuietly()
	}
	switch w.kind {
	case "upload":
		switch {
		case failed > 0:
			a.toast(locales.ActionsUploadErrors(fmt.Sprint(done), fmt.Sprint(failed)))
		case done > 0:
			msg := locales.ActionsUploaded(locales.CommonFiles(done))
			if u := a.uploadedCDNLink(w.loc, ts); u != "" {
				a.toastAction(msg, locales.ActionsCopyCdnLink(), func() {
					a.post(func() { a.copyText(u); a.toast(locales.CdnUrlCopied()) })
				})
			} else {
				a.toast(msg)
			}
		case canceled > 0:
			a.toast(locales.ActionsUploadCanceled())
		default:
			a.toast(locales.ActionsNothingUploaded())
		}
	case "download":
		switch {
		case failed > 0:
			a.toast(locales.ActionsDownloadErrors(fmt.Sprint(done), fmt.Sprint(failed)))
		case done > 0:
			a.toastAction(locales.ActionsDownloaded(locales.CommonFiles(done)), locales.ActionsShowInFolder(), func() { a.revealPath(w) })
		case canceled > 0:
			a.toast(locales.ActionsDownloadCanceled())
		default:
			a.toast(locales.ActionsNothingDownloaded())
		}
	case "sync":
		switch {
		case failed > 0:
			a.toast(locales.SyncErrors(fmt.Sprint(done), fmt.Sprint(failed)))
		case canceled > 0:
			a.toast(locales.SyncCanceled())
		case done > 0:
			a.toast(locales.SyncDone(locales.CommonFiles(done)))
		default:
			a.toast(locales.SyncFinished())
		}
	case "delete":
		switch {
		case canceled > 0 && failed == 0 && items == 0:
			a.toast(locales.ActionsDeleteCanceled())
		case failed > 0 && items == 0 && itemsFailed == 0:
			a.toast(locales.ActionsDeleteFailed(firstErr))
		case failed > 0:
			a.toast(locales.ActionsDeletedSomeFailed(locales.CommonObjects(items), fmt.Sprint(itemsFailed)))
		default:
			a.toast(locales.ActionsDeleted(locales.CommonObjects(items)))
		}
	}
}

// revealPath shows the downloaded file (or the folder) in the file manager.
func (a *app) revealPath(w *watch) {
	go func() {
		p := w.dest
		if w.file != "" {
			if _, err := os.Stat(w.file); err == nil {
				p = w.file
			}
		}
		a.reveal(p)
	}()
}

// ---- upload and download --------------------------------------------------------------

// startUpload asks for files or a folder and uploads them to the folder that
// was open when the picker opened: the user may browse elsewhere while it is
// up, and the files still go where they were asked to go.
func (a *app) startUpload(dir bool) {
	if !a.browsing() {
		return
	}
	loc := a.scopeSig.Peek()
	go func() {
		paths := a.pick(dir)
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.uploadTo(loc, paths) })
	}()
}

// uploadPaths uploads local files and folders to the current folder; it is
// the target of a drag-and-drop.
func (a *app) uploadPaths(paths []string) {
	if !a.browsing() {
		return
	}
	a.uploadTo(a.scopeSig.Peek(), paths)
}

// uploadTo uploads local files and folders to loc, a target fixed when the
// user chose it.
func (a *app) uploadTo(loc Scope, paths []string) {
	if loc.Bucket == "" || len(paths) == 0 {
		return
	}
	a.bg(func() func() {
		gid, err := a.svc.Upload(core.UploadRequest{Dest: loc, Paths: paths, Conflict: a.svc.Settings().Conflict})
		return func() {
			if err != nil {
				a.toast(locales.ActionsUploadStartFailed(a.noteErr(err, "upload", func() {
					a.uploadTo(loc, paths)
				})))
				return
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.addWatch(gid, &watch{loc: loc, kind: "upload"})
		}
	})
}

// startDownload downloads the selection into the default download folder, or
// into a folder the user picks.
func (a *app) startDownload() {
	keys := a.selectedKeys()
	if !a.browsing() || len(keys) == 0 {
		return
	}
	loc := a.scopeSig.Peek()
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
		a.post(func() { a.downloadKeys(loc, keys, d) })
	}()
}

// downloadKeys downloads keys (folders end in "/") of loc into dest.
func (a *app) downloadKeys(loc Scope, keys []string, dest string) {
	file := ""
	if len(keys) == 1 && !strings.HasSuffix(keys[0], "/") {
		file = filepath.Join(dest, filepath.FromSlash(strings.TrimPrefix(keys[0], loc.Prefix)))
	}
	a.bg(func() func() {
		gid, err := a.svc.Download(core.DownloadRequest{Source: loc, Keys: keys, DestDir: dest, Conflict: a.svc.Settings().Conflict})
		return func() {
			if err != nil {
				a.toast(locales.ActionsDownloadStartFailed(a.noteErr(err, "download", func() {
					a.downloadKeys(loc, keys, dest)
				})))
				return
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.addWatch(gid, &watch{loc: loc, kind: "download", dest: dest, file: file})
		}
	})
}

// ---- delete -------------------------------------------------------------------------------

// delDialog is the confirmation dialog of a delete: what it shows is in st,
// and gen numbers its openings so that an answer for an earlier one is dropped.
type delDialog struct {
	st  *ui.Store[deleteState]
	gen int
	// cancel stops a running Estimate when the dialog closes.
	cancel context.CancelFunc
}

// deleteState is what the delete dialog shows.
type deleteState struct {
	acct  string // the name of the account the dialog opened on
	loc   Scope
	keys  []string
	est   core.Estimate
	state int // delCounting, delReady, delFailed
	err   string
}

const (
	delCounting = iota
	delReady
	delFailed
)

// askDelete opens the confirmation for the selection. When it holds folders,
// the objects below them are counted in the background; the dialog says
// "Counting…" until then.
func (a *app) askDelete() {
	keys := a.selectedKeys()
	if len(keys) == 0 {
		return
	}
	a.closeDelete()
	d := deleteState{acct: a.account().Name, loc: a.scopeSig.Peek(), keys: keys, state: delReady}
	folders := false
	for _, k := range keys {
		folders = folders || strings.HasSuffix(k, "/")
	}
	if !folders {
		rows := a.rowsSig.Peek()
		for _, k := range keys {
			d.est.Objects++
			d.est.Bytes += rows[a.byKey[k]].Size
		}
		a.del.st.Set(d)
		a.setDelOpen(true)
		return
	}
	d.state = delCounting
	ctx, cancel := a.timeout(2 * time.Minute)
	a.del.cancel = cancel
	gen := a.del.gen
	sel := core.Selection{Location: d.loc, Keys: keys}
	a.del.st.Set(d)
	a.setDelOpen(true)
	a.bg(func() func() {
		defer cancel()
		est, err := a.svc.Estimate(ctx, sel)
		return func() {
			if gen != a.del.gen || !a.delOpenSig.Peek() {
				return
			}
			a.del.st.Update(func(d *deleteState) {
				if err != nil {
					d.state, d.err = delFailed, humanError(err)
					return
				}
				d.est, d.state = est, delReady
			})
		}
	})
}

// closeDelete closes the dialog and drops any answer still on its way.
func (a *app) closeDelete() {
	a.del.gen++
	if a.del.cancel != nil {
		a.del.cancel()
		a.del.cancel = nil
	}
	a.setDelOpen(false)
}

// summary is the dialog's one-line count.
func (d *deleteState) summary() string {
	switch d.state {
	case delCounting:
		return locales.ActionsCounting()
	case delFailed:
		return locales.ActionsCountUnavailable()
	}
	n, size := locales.CommonObjects(d.est.Objects), humanBytes(d.est.Bytes)
	if d.est.Truncated {
		return locales.ActionsDeleteSummaryAtLeast(n, size)
	}
	return locales.ActionsDeleteSummary(n, size)
}

func (a *app) confirmDelete() {
	d := a.del.st.Peek()
	a.closeDelete()
	sel := core.Selection{Location: d.loc, Keys: d.keys}
	// What is chosen, and where, as the delete is confirmed: its acceptance
	// clears that choice, and leaves alone one the user made meanwhile.
	chosen := a.choice()
	a.bg(func() func() {
		id, err := a.svc.Delete(sel)
		return func() {
			if err != nil {
				a.toast(locales.ActionsDeleteFailed(a.noteErr(err, "delete", nil)))
				return
			}
			if chosen.held(a) {
				a.selSet.Clear()
				a.cursor = -1
			}
			a.addWatch(id, &watch{loc: d.loc, kind: "delete"})
		}
	})
}

// ---- new folder ------------------------------------------------------------------------------

// newFolderDialog is the new folder dialog: what it shows is in st, and gen
// numbers its openings so that an answer for an earlier one leaves it alone.
type newFolderDialog struct {
	st  *ui.Store[folderState]
	gen int
}

// folderState is what the new folder dialog shows.
type folderState struct {
	name string
	err  string // from the service
	busy bool
}

func (a *app) openNewFolder() {
	a.folderDlg.gen++
	a.folderDlg.st.Set(folderState{})
	a.setNewFolderOpen(true)
}

// closeNewFolder closes the dialog and drops any answer still on its way.
func (a *app) closeNewFolder() {
	a.folderDlg.gen++
	a.setNewFolderOpen(false)
}

func (a *app) confirmNewFolder() {
	f := a.folderDlg.st.Peek()
	name := strings.TrimSpace(f.name)
	if a.folderError(name) != "" || f.busy {
		return
	}
	loc := a.scopeSig.Peek()
	gen := a.folderDlg.gen
	a.folderDlg.st.Update(func(f *folderState) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		err := a.svc.CreateFolder(ctx, loc, name)
		return func() { a.folderCreated(gen, loc, name, err) }
	})
}

// folderCreated applies the answer of CreateFolder to the dialog that asked
// for it, gen. An answer for a dialog that has since closed or reopened leaves
// that dialog alone and only reports what is true on the server.
func (a *app) folderCreated(gen int, loc Scope, name string, err error) {
	if gen != a.folderDlg.gen {
		if err != nil {
			// Nothing was created; the toast is the only place left to say so.
			a.toast(locales.ActionsCreateFolderFailed(name, a.noteErr(err, "newfolder", nil)))
			return
		}
		if loc == a.scopeSig.Peek() {
			// The folder exists, so the listing must show it; the reopened
			// dialog keeps its own text and selection.
			a.reload()
		}
		a.toast(locales.ActionsCreatedFolder(name))
		return
	}
	if err != nil {
		a.folderDlg.st.Update(func(f *folderState) { f.busy, f.err = false, humanError(err) })
		return
	}
	a.folderDlg.st.Update(func(f *folderState) { f.busy = false })
	a.setNewFolderOpen(false)
	if loc == a.scopeSig.Peek() {
		a.selectAfter = loc.Prefix + name + "/"
		a.reload()
	}
	a.toast(locales.ActionsCreatedFolder(name))
}

// folderError validates a new folder name; "" means valid.
func (a *app) folderError(name string) string {
	switch {
	case name == "":
		return locales.ActionsEnterName()
	case strings.Contains(name, "/"):
		return locales.ActionsNameNoSlash()
	case name == "." || name == "..":
		return locales.ActionsNameNotAllowed()
	case len(name) > 255:
		return locales.ActionsNameTooLong()
	}
	for _, e := range a.raw {
		if e.Folder && e.Name == name {
			return locales.ActionsFolderExists()
		}
	}
	return ""
}

// ---- copying addresses --------------------------------------------------------------------------

func (a *app) objectURI(key string) string { return "s3://" + a.scopeSig.Peek().Bucket + "/" + key }

// objectURL is the address the object has when it is public.
func (a *app) objectURL(key string) string { return a.svc.PublicURL(a.scopeSig.Peek(), key) }

// objectCDN is the CDN link of an object of the open bucket, "" without a CDN.
func (a *app) objectCDN(key string) string { return a.svc.CDNURL(a.scopeSig.Peek(), key) }

// ---- confirm dialog (generic) ---------------------------------------------------------------------

// confirmState is what the confirmation dialog asks; a.confirm holds it and
// confirmOpenSig says whether it shows.
type confirmState struct {
	title   string
	rows    []KV
	message string
	action  string
	danger  bool
	run     func()
	// dangerRows are the keys of rows shown in the Danger color.
	dangerRows []string
}

// askConfirm asks c in the confirmation dialog.
func (a *app) askConfirm(c confirmState) {
	a.confirm.Set(c)
	a.setConfirmOpen(true)
}
