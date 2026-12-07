package main

import (
	"context"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Folder sizes. S3 keeps none: a folder's size is the total of every object
// below its prefix, which only a listing of the whole prefix finds, a request
// per 1,000 objects. So the table does not size folders by itself (its Size
// cell shows a dash) and sizes one when asked: the "Calculate size" item of a
// folder's context menu, or "Calculate folder sizes" in the toolbar for every
// folder shown. The walks run off the UI thread, at most folderSizeWorkers at
// a time, and the cell shows the running total under a spinner until its walk
// ends. A folder that has a size can be asked for again: nothing tells when its
// content changes outside Pail, so the user decides when to measure it anew.
//
// A result stays while the user browses elsewhere in the bucket and is
// dropped when it can be out of date: a refresh of a folder (F5, or the reload
// after an upload, a delete, a copy...) drops the sizes of that folder, of
// the folders above it and of those below it.

// folderSizeWorkers is how many folders are walked at once.
const folderSizeWorkers = 3

const (
	sizeQueued = iota
	sizeRunning
	sizeReady
	sizeFailed
)

// folderSize is one folder's size: queued, being walked (est is the total so
// far), known, or failed (err). walk names the walk the entry waits for: an
// entry dropped or asked for again meanwhile has another, and the answer of
// the old walk changes nothing.
type folderSize struct {
	scope Scope // the folder itself: its Prefix is the folder key
	state int
	est   core.Estimate
	err   string
	walk  uint64
}

// folderSizes is every size asked for, by sizeKey: what the Size cells, the
// inspector, the sort and the size commands read (a.sizes). ver moves with
// every change, for the sorted copy of the listing, which keeps its order
// until a size it sorted by changes.
type folderSizes struct {
	by  map[string]folderSize
	ver uint64
}

// sizeWork is the walks' own bookkeeping, which no view shows: the order the
// queued folders wait in, how many walks run, how to stop each, and the
// number of the last walk asked for.
type sizeWork struct {
	queue   []string
	running int
	stop    map[string]context.CancelFunc
	walks   uint64
}

// sizeKey names a folder of an account's bucket.
func sizeKey(account, bucket, folder string) string {
	return account + "\x00" + bucket + "\x00" + folder
}

// sizeOf is the size entry of a folder row of the open folder in sizes.
func (a *app) sizeOf(sizes *folderSizes, folderKey string) (folderSize, bool) {
	fs, ok := sizes.by[sizeKey(a.scope.AccountID, a.scope.Bucket, folderKey)]
	return fs, ok
}

// folderSizeOf is the size entry of a folder row of the open folder, nil when
// it was never asked for. It reads the sizes tracked: a memo, a binding or a
// Dynamic that asks it follows the sizes (the inspector's size line does).
func (a *app) folderSizeOf(folderKey string) *folderSize {
	if a.sizes == nil {
		return nil
	}
	sizes := a.sizes.Get()
	if fs, ok := a.sizeOf(&sizes, folderKey); ok {
		return &fs
	}
	return nil
}

// knownFolderSize is a folder's size once its walk has ended. It subscribes
// nothing: the sort asks it, which runs in a handler or a watch.
func (a *app) knownFolderSize(folderKey string) (int64, bool) {
	if a.sizes == nil {
		return 0, false
	}
	sizes := a.sizes.Peek()
	if fs, ok := a.sizeOf(&sizes, folderKey); ok && fs.state == sizeReady {
		return fs.est.Bytes, true
	}
	return 0, false
}

// sizeInFlight reports whether a folder is queued or being walked: a new
// request for it would change nothing. A folder with a size, or a failed one,
// can be asked for again, since the folder may have changed since. Tracked, so
// that the size commands' state follows the walks.
func (a *app) sizeInFlight(folderKey string) bool {
	fs := a.folderSizeOf(folderKey)
	return fs != nil && (fs.state == sizeQueued || fs.state == sizeRunning)
}

// selectedFolders are the folder keys of the selection, in table order.
func (a *app) selectedFolders() []string {
	var out []string
	for _, k := range a.selectedKeys() {
		if isFolderKey(k) {
			out = append(out, k)
		}
	}
	return out
}

// shownFolders are the folder keys of the rows shown, in table order. The
// slice is shared until the rows change: read it, do not change it.
func (a *app) shownFolders() []string {
	if c := &a.vc; c.shownOK && c.shownRows == a.rowsGen && c.shownN == len(a.rows) {
		return c.shown
	}
	a.vc.builds.shown++
	var out []string
	for _, e := range a.rows {
		if e.Folder {
			out = append(out, e.Key)
		}
	}
	a.vc.shown, a.vc.shownRows, a.vc.shownN, a.vc.shownOK = out, a.rowsGen, len(a.rows), true
	return out
}

// anyIdle reports whether one of keys is not being sized.
func (a *app) anyIdle(keys []string) bool {
	for _, k := range keys {
		if !a.sizeInFlight(k) {
			return true
		}
	}
	return false
}

// canSizeSelection and canSizeShown enable the two commands: a folder that is
// not being sized, whether or not it has a size already.
func canSizeSelection(a *app) bool { return liveBrowsing(a) && a.anyIdle(a.selectedFolders()) }

// canSizeShown is asked by the toolbar and the menu: whether a folder shown is
// not being sized.
func canSizeShown(a *app) bool {
	return liveBrowsing(a) && a.anyIdle(a.shownFolders())
}

// sizeFolders queues the folders of the open folder that are not being sized,
// ones that have a size too (which is then measured again), and starts as many
// walks as there is room for.
func (a *app) sizeFolders(keys []string) {
	w := &a.sizeWork
	if !a.anyIdle(keys) {
		return
	}
	a.sizes.Update(func(sz *folderSizes) {
		for _, k := range keys {
			if fs, ok := a.sizeOf(sz, k); ok && (fs.state == sizeQueued || fs.state == sizeRunning) {
				continue
			}
			s := a.scope
			s.Prefix = k
			id := sizeKey(s.AccountID, s.Bucket, k)
			if sz.by == nil {
				sz.by = map[string]folderSize{}
			}
			w.walks++
			sz.by[id] = folderSize{scope: s, state: sizeQueued, walk: w.walks}
			sz.ver++
			w.queue = append(w.queue, id)
		}
	})
	a.pumpSizes()
}

// pumpSizes starts queued walks while fewer than folderSizeWorkers run.
func (a *app) pumpSizes() {
	w := &a.sizeWork
	for w.running < folderSizeWorkers && len(w.queue) > 0 {
		id := w.queue[0]
		// The slot is cleared as it is taken, and the empty queue lets go of
		// its array: a long queue drained keeps none of its keys.
		w.queue[0] = ""
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = nil
		}
		if fs, ok := a.sizes.Peek().by[id]; ok && fs.state == sizeQueued {
			a.walkFolder(id, fs)
		}
	}
}

// updateSize changes the entry id with fn if it still waits for walk; it
// reports whether it did.
func (a *app) updateSize(id string, walk uint64, fn func(fs *folderSize)) bool {
	done := false
	a.sizes.Update(func(sz *folderSizes) {
		fs, ok := sz.by[id]
		if !ok || fs.walk != walk {
			return
		}
		fn(&fs)
		sz.by[id] = fs
		sz.ver++
		done = true
	})
	return done
}

// walkFolder lists fs's folder on a goroutine. The running total reaches the
// table at most every 100ms; a walk whose entry was dropped (or asked for
// again) meanwhile changes nothing.
func (a *app) walkFolder(id string, fs folderSize) {
	w := &a.sizeWork
	ctx, cancel := context.WithCancel(a.ctx)
	if w.stop == nil {
		w.stop = map[string]context.CancelFunc{}
	}
	w.stop[id] = cancel
	w.running++
	a.busyOps.Add(1)
	walk, scope := fs.walk, fs.scope
	a.updateSize(id, walk, func(fs *folderSize) { fs.state = sizeRunning })
	go func() {
		defer cancel()
		var last time.Time
		est, err := a.svc.FolderSize(ctx, scope, func(p core.Estimate) {
			if now := time.Now(); now.Sub(last) >= 100*time.Millisecond {
				last = now
				a.post(func() {
					a.updateSize(id, walk, func(fs *folderSize) {
						if fs.state == sizeRunning {
							fs.est = p
						}
					})
				})
			}
		})
		a.post(func() {
			defer a.busyOps.Add(-1)
			w.running--
			defer a.pumpSizes()
			ended := a.updateSize(id, walk, func(fs *folderSize) {
				switch {
				case err != nil:
					fs.state, fs.err = sizeFailed, humanError(err)
				default:
					fs.state, fs.est = sizeReady, est
				}
			})
			if !ended {
				return
			}
			delete(w.stop, id)
			if a.sortedBySize() {
				a.sizeDirty = true // the folder moves to its place among the folders
			}
		})
	}()
}

// dropSizes forgets the sizes that a change at s can have made wrong: those of
// the folder s, of the folders above it and of those below it, in its bucket.
// Their walks stop.
func (a *app) dropSizes(s Scope) {
	if a.sizes == nil {
		return
	}
	hit := func(f Scope) bool {
		return f.AccountID == s.AccountID && f.Bucket == s.Bucket &&
			(strings.HasPrefix(f.Prefix, s.Prefix) || strings.HasPrefix(s.Prefix, f.Prefix))
	}
	found := false
	for _, fs := range a.sizes.Peek().by {
		found = found || hit(fs.scope)
	}
	if !found {
		return // a refresh where nothing was sized wakes nothing
	}
	a.sizes.Update(func(sz *folderSizes) {
		for id, fs := range sz.by {
			if !hit(fs.scope) {
				continue
			}
			if stop := a.sizeWork.stop[id]; stop != nil {
				stop()
				delete(a.sizeWork.stop, id)
			}
			delete(sz.by, id)
			sz.ver++
		}
	})
}

type sizeCellKind uint8

const (
	sizeKindNone sizeCellKind = iota
	sizeKindBusy
	sizeKindFailed
	sizeKindReady
)

// sizeCell is what a Size cell shows of its folder: its entry, if it has one.
type sizeCell struct {
	fs folderSize
	ok bool
}

func (c sizeCell) kind() sizeCellKind {
	switch {
	case !c.ok:
		return sizeKindNone
	case c.fs.state == sizeQueued || c.fs.state == sizeRunning:
		return sizeKindBusy
	case c.fs.state == sizeFailed:
		return sizeKindFailed
	}
	return sizeKindReady
}

// folderSizeCell is the Size cell of a folder row: a dash until it is asked
// for, then a spinner with the running total, then the size (its object
// count in the tooltip), or "Failed" with the reason. It reads its own
// folder's entry (a Select, cut off by value): the walk of another folder
// wakes nothing here.
func (a *app) folderSizeCell(e Entry, dropKeySig *ui.Signal[string], realTheme *ui.Memo[*ui.Theme]) {
	cell := a.sizes.Select(func(sz *folderSizes) sizeCell {
		s := a.scopeSig.Get()
		fs, ok := sz.by[sizeKey(s.AccountID, s.Bucket, e.Key)]
		return sizeCell{fs, ok}
	})
	box := ui.Row().Key("size").Style(
		style.Width(style.Fill), style.Height(18), style.Gap(6),
		style.Align(style.Center), style.Justify(style.End),
	)
	a.dropRow(box, e, dropKeySig)
	box.Tooltip(func() string {
		c := cell.Get()
		switch c.kind() {
		case sizeKindNone:
			return locales.ObjectsSizeNotCalculated()
		case sizeKindBusy:
			return locales.ObjectsSizeCalculating()
		case sizeKindFailed:
			return locales.ObjectsSizeFailedTip(c.fs.err)
		}
		return locales.ScopeCountSummary(locales.CommonObjects(c.fs.est.Objects), humanBytes(c.fs.est.Bytes))
	})
	kindMemo := ui.NewMemo(func() sizeCellKind { return cell.Get().kind() })
	bytes := func() string { return humanBytes(cell.Get().fs.est.Bytes) }
	box.Children(func() {
		ui.DynamicOn(kindMemo.Get, func(kind sizeCellKind) {
			switch kind {
			case sizeKindNone:
				ui.Text(func() string {
					return locales.ObjectsSizeUnknown()
				}).Style(
					style.FontSize(sizeSecondary),
					fgTok(func(k tokens) style.Color { return k.TextSubtle }),
					style.SingleLine(true), style.TextAlign(style.End),
				)
			case sizeKindBusy:
				ui.Themed(realTheme).Style(style.Background(style.Transparent)).Children(func() {
					ui.Spinner().Style(style.Width(12), style.Height(12))
				})
				ui.Show(func() bool { return cell.Get().fs.est.Objects > 0 }, func() {
					ui.Text(bytes).Style(
						style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted),
						style.SingleLine(true), style.TextAlign(style.End),
					)
				})
			case sizeKindFailed:
				ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
				ui.Text(func() string {
					return locales.ObjectsSizeFailed()
				}).Style(
					style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger),
					style.SingleLine(true), style.TextAlign(style.End),
				)
			case sizeKindReady:
				ui.Text(bytes).Style(
					style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted),
					style.SingleLine(true), style.TextAlign(style.End),
				)
			}
		})
	})
}
