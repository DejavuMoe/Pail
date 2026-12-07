package main

import (
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// clipData is the in-app clipboard: what was copied or cut, and where from.
type clipData struct {
	loc  Scope
	keys []string
	cut  bool
	gen  uint64 // which copy or cut this is: each one takes the next (clipSeq)
}

// clipSeq numbers the copies and cuts (UI thread only).
var clipSeq uint64

func (c clipData) has() bool { return len(c.keys) > 0 }

// sameClip is the equality of the clipboard's signal.
func sameClip(x, y clipData) bool {
	return x.gen == y.gen && x.cut == y.cut && x.loc == y.loc && slices.Equal(x.keys, y.keys)
}

// draggedRows is the in-app drag payload carried when dragging rows from the
// object table onto a folder row or breadcrumb segment.
type draggedRows struct {
	src  Scope
	keys []string
}

// liveSelection is a selection of listed objects (not the deleted view) that
// the table shows: chosen rows the folder filter hides do not count.
func liveSelection(a *app) bool {
	return a.browsing() && a.selectedCount() > 0 && !a.deletedModeSig.Peek()
}

func canPaste(a *app) bool {
	return a.browsing() && a.mg.clip.Peek().has() && !a.deletedModeSig.Peek()
}

// copySelection puts the selection on the in-app clipboard.
func (a *app) copySelection(cut bool) {
	keys := slices.Clone(a.selectedKeys()) // the clipboard outlives the shared slice
	if len(keys) == 0 {
		return
	}
	clipSeq++
	a.mg.clip.Set(clipData{loc: a.scopeSig.Peek(), keys: keys, cut: cut, gen: clipSeq})
}

// isCutRow reports whether key waits to be moved from the open folder.
func (a *app) isCutRow(key string) bool {
	c := a.mg.clip.Peek()
	return c.cut && c.loc == a.scopeSig.Peek() && a.keyInClip(key)
}

func (a *app) keyInClip(key string) bool { return a.inClip(key) }

// paste copies or moves the clipboard into the open folder, also from
// another account (the objects then stream through Pail).
func (a *app) paste() {
	cl := a.mg.clip.Peek()
	if !cl.has() || !a.browsing() {
		return
	}
	a.transferKeys(cl.loc, cl.keys, a.scopeSig.Peek(), cl.cut, cl.cut)
}

// transferKeys copies or moves keys of src into the folder dest. clearClip
// empties the clipboard it was started from once a move was queued.
func (a *app) transferKeys(src Scope, keys []string, dest Scope, move, clearClip bool) {
	opt := core.CopyOptions{Conflict: a.svc.Settings().Conflict, Move: move}
	gen := a.mg.clip.Peek().gen // the clipboard this transfer was started from
	a.bg(func() func() {
		id, err := a.svc.Copy(core.Selection{Location: src, Keys: keys}, dest, opt)
		return func() {
			if err != nil {
				a.toast(copyFailedText(move, humanError(err)))
				return
			}
			// Only the clipboard the move was started from is emptied: a copy or
			// cut made while it ran is the user's, and stays.
			if clearClip && a.mg.clip.Peek().gen == gen {
				a.mg.clip.Set(clipData{})
			}
			a.follow(id, a.copyDone(move, src, dest))
		}
	})
}

// copyDone reports the end of a copy or move task and refreshes the listing
// of both folders.
func (a *app) copyDone(move bool, src, dest Scope) func(Task) {
	return func(t Task) {
		sum := a.bulkSummary(t)
		ok := locales.CommonItems(sum.ok)
		switch {
		case t.Status == core.StatusFailed && sum.failed == 0 && sum.ok == 0:
			// The task failed before any object, e.g. an account that is gone.
			a.toast(copyFailedText(move, t.Err))
		case sum.failed > 0 && sum.ok == 0:
			a.toast(copyFailedText(move, sum.firstErr))
		case sum.failed > 0 && move:
			a.toast(locales.ClipboardMovedFailed(ok, sum.failed))
		case sum.failed > 0:
			a.toast(locales.ClipboardCopiedFailed(ok, sum.failed))
		case sum.skipped > 0 && sum.ok == 0:
			a.toast(locales.ClipboardSkippedExisting(locales.CommonItems(sum.skipped)))
		case sum.skipped > 0 && move:
			a.toast(locales.ClipboardMovedSkipped(ok, sum.skipped))
		case sum.skipped > 0:
			a.toast(locales.ClipboardCopiedSkipped(ok, sum.skipped))
		case move:
			a.toast(locales.ClipboardMoved(ok))
		default:
			a.toast(locales.ClipboardCopied(ok))
		}
		a.reloadSame(src)
		a.reloadSame(dest)
	}
}

// copyFailedText is the "failed" toast of a copy or a move.
func copyFailedText(move bool, detail string) string {
	if move {
		return locales.ClipboardMoveFailed(detail)
	}
	return locales.ClipboardCopyFailed(detail)
}

// dropMoveKeys moves srcKeys from src into dest, skipping dest itself.
func (a *app) dropMoveKeys(src Scope, srcKeys []string, dest Scope) {
	var keys []string
	for _, k := range srcKeys {
		if k != dest.Prefix {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 || dest == src {
		return
	}
	a.transferKeys(src, keys, dest, true, false)
}

// dropTarget makes e take rows dragged from the object table and updates over
// while eligible rows hover above it.
func (a *app) dropTarget(e ui.Element, destFn func() (Scope, bool), over *ui.Signal[bool]) {
	e.OnDragOver(func(_ draggedRows, in bool) {
		_, ok := destFn()
		over.Set(in && ok)
	})
	e.OnDrop(func(v draggedRows, _ ui.Point) {
		over.Set(false)
		if dest, ok := destFn(); ok {
			a.dropMoveKeys(v.src, v.keys, dest)
		}
	})
}

// folderScope is the scope of a folder key below the open folder.
func (a *app) folderScope(key string) Scope {
	s := a.scopeSig.Peek()
	s.Prefix = key
	return s
}

func isFolderKey(key string) bool { return strings.HasSuffix(key, "/") }
