package main

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// viewCache holds the counters of what the object browser and the sidebar
// derive and make (tests pin that unchanged turns build nothing), and what
// edit_props.go keeps of the selection's signature (selectionSig) until Wave 3
// moves it there.
type viewCache struct {
	builds struct{ keys, selSum, folderSum, shown, sorted, clip, folded, rowText, bucketRows int }
	// bucketRowsLive is how many rows of the sidebar's bucket list are made.
	bucketRowsLive int

	sig             string
	sigSel, sigRows uint64
	sigScope        Scope
}

// selMemos are the memos over the choice and the rows. They belong to the
// app, not to a view: the commands and the native menu ask them with no
// window, and no view going (the window hiding in the tray, a pane closing)
// takes them along. Only their readers belong to views.
type selMemos struct {
	keys   *ui.Memo[[]string]   // the listed rows chosen, in table order
	sum    *ui.Memo[selSummary] // what one pass over them counts
	folder *ui.Memo[folderSum]  // the totals of the whole listing
	shown  *ui.Memo[[]string]   // the folders among the rows shown
	passes uint64               // how often keys was made: selGen
}

// watchSelection makes the memos. newApp makes them before anything reads
// them; an app a test builds bare gets them on first use (sel).
func (a *app) watchSelection() {
	if a.rowsSig == nil {
		a.rowsSig = ui.NewSignalFunc(a.rows, sameEntries)
	}
	if a.rawSig == nil {
		a.rawSig = sigOf(rawShown{})
	}
	m := &a.sel
	m.keys = ui.NewMemoFunc(func() []string {
		a.selSet.Len()
		a.rowsSig.Get()
		m.passes++
		return a.buildSelectedKeys()
	}, slices.Equal)
	m.sum = ui.NewMemo(func() selSummary {
		a.selSet.Len()
		a.rowsSig.Get()
		return a.countSelection()
	})
	m.folder = ui.NewMemo(func() folderSum {
		a.rawSig.Get()
		return a.countListing()
	})
	m.shown = ui.NewMemoFunc(func() []string {
		return a.listFolders(a.rowsSig.Get())
	}, slices.Equal)
}

// selReady makes the memos of a bare app; false when there is no selection.
func (a *app) selReady() bool {
	if a.selSet == nil {
		return false
	}
	if a.sel.keys == nil {
		a.watchSelection()
	}
	return true
}

// selGen is a counter that moves whenever the choice or the rows changed; it
// follows both when asked in a reactive scope.
func (a *app) selGen() uint64 {
	if !a.selReady() {
		return 0
	}
	a.sel.keys.Get()
	return a.sel.passes
}

// selectedKeys returns the selected keys that are listed, in table order. The
// slice is shared until the choice or the rows change: read it, do not change
// it.
func (a *app) selectedKeys() []string {
	if !a.selReady() {
		return nil
	}
	return a.sel.keys.Get()
}

func (a *app) buildSelectedKeys() []string {
	a.vc.builds.keys++
	if a.selSet.PeekLen() == 0 {
		return nil
	}
	var out []string
	for _, k := range a.selSet.PeekKeys() {
		if _, ok := a.byKey[k]; ok {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(x, y string) int { return a.byKey[x] - a.byKey[y] })
	return out
}

// soleSelected is the key of the one listed row that is chosen; ok is false when
// none or several are.
func (a *app) soleSelected() (key string, ok bool) {
	s := a.selSummary()
	return s.sole, s.folders+s.files == 1
}

// selSummary is what one pass over the selection counts. Command predicates,
// the table, the inspector, the selection bar and the status bar share it
// until the selection or the rows change.
type selSummary struct {
	folders, files int
	bytes          int64
	sole           string
}

func (a *app) selSummary() selSummary {
	if !a.selReady() {
		return selSummary{}
	}
	return a.sel.sum.Get()
}

func (a *app) countSelection() selSummary {
	a.vc.builds.selSum++
	var s selSummary
	for _, k := range a.selSet.PeekKeys() {
		i, ok := a.byKey[k]
		if !ok {
			continue
		}
		if e := a.rows[i]; e.Folder {
			s.folders++
		} else {
			s.files++
			s.bytes += e.Size
		}
		if s.folders+s.files == 1 {
			s.sole = k
		} else {
			s.sole = ""
		}
	}
	return s
}

// selectedCount is how many listed rows are chosen: len(selectedKeys()),
// without sorting them.
func (a *app) selectedCount() int {
	s := a.selSummary()
	return s.folders + s.files
}

// selectedInfo summarises the selection: counts and total object bytes.
func (a *app) selectedInfo() (folders, files int, bytes int64) {
	s := a.selSummary()
	return s.folders, s.files, s.bytes
}

// setSingle selects exactly one key.
func (a *app) setSingle(key string) {
	if a.selSet != nil {
		a.selSet.Replace(key)
	}
	a.cursor = -1
	if i, ok := a.byKey[key]; ok {
		a.cursor = i
	}
}

// folderSum is the totals of the loaded listing.
type folderSum struct {
	folders, files int
	bytes          int64
}

// folderSummary totals the loaded listing; the inspector asks while nothing is
// chosen, so the totals are kept until the listing changes.
func (a *app) folderSummary() (folders, files int, bytes int64) {
	var s folderSum
	if a.selReady() {
		s = a.sel.folder.Get()
	} else {
		s = a.countListing()
	}
	return s.folders, s.files, s.bytes
}

func (a *app) countListing() (s folderSum) {
	a.vc.builds.folderSum++
	for _, e := range a.raw {
		if e.Folder {
			s.folders++
		} else {
			s.files++
			s.bytes += e.Size
		}
	}
	return s
}

// shownFolders are the folder keys of the rows shown, in table order. The
// slice is shared until the rows change: read it, do not change it.
func (a *app) shownFolders() []string {
	if !a.selReady() {
		return a.listFolders(a.rows)
	}
	return a.sel.shown.Get()
}

func (a *app) listFolders(rows []Entry) []string {
	a.vc.builds.shown++
	var out []string
	for _, e := range rows {
		if e.Folder {
			out = append(out, e.Key)
		}
	}
	return out
}
