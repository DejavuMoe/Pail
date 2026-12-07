package main

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// ensureSelVer creates the unowned reactive change detector for a.selSet.
// It must only run outside any reactive owner (a UI Post turn or tests without
// a mounted UI context) so disposing a child Show/Dynamic/Memo never tears it
// down and churns selection caches.
func (a *app) ensureSelVer() {
	if a.selSet == nil {
		return
	}
	c := &a.vc
	c.selVerQueued = false
	if c.selVer != nil && c.selVerSet == a.selSet {
		return
	}
	set := a.selSet
	m := ui.NewMemo(func() uint64 {
		set.Len()
		c.selSeq++
		return c.selSeq
	})
	c.selVer, c.selVerSet = m, set
	m.Peek()
}

// selGen returns a monotonically increasing counter that advances whenever
// a.selSet changes. When called inside a reactive scope (memo, effect,
// binding, Show, Dynamic), it also subscribes the caller directly to a.selSet
// and a.listingRev.
func (a *app) selGen() uint64 {
	if a.selSet == nil {
		return 0
	}
	a.selSet.Len()
	if a.listingRev != nil {
		a.listingRev.Get()
	}
	c := &a.vc
	if c.selVer != nil && c.selVerSet == a.selSet {
		return c.selVer.Peek()
	}
	// When a UI window is mounted, avoid binding selVer to whatever transient
	// memo, effect, Show, or DynamicOn owner happens to call selGen first.
	// Defer its creation to an unowned UI turn on uiCtx.
	if a.uiCtx != nil {
		if !c.selVerQueued {
			c.selVerQueued = true
			a.uiCtx.Post(a.ensureSelVer)
		}
		c.selSeq++
		return c.selSeq
	}
	a.ensureSelVer()
	return c.selVer.Peek()
}

// selectedKeys returns the selected keys that are listed, in table order. The
// slice is shared until the choice or the rows change: read it, do not change
// it.
func (a *app) selectedKeys() []string {
	gen := a.selGen()
	if c := &a.vc; c.keysOK && c.keysSel == gen && c.keysRows == a.rowsGen && c.keysN == len(a.rows) {
		return c.keys
	}
	out := a.buildSelectedKeys()
	a.vc.keys, a.vc.keysSel, a.vc.keysRows, a.vc.keysN, a.vc.keysOK = out, gen, a.rowsGen, len(a.rows), true
	return out
}

func (a *app) buildSelectedKeys() []string {
	a.vc.builds.keys++
	if a.selSet == nil || a.selSet.PeekLen() == 0 {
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
// the table, the inspector, the selection bar and the status bar share one
// cached pass until the selection or rows change.
type selSummary struct {
	gen, rows      uint64
	ok             bool
	folders, files int
	bytes          int64
	sole           string
}

func (a *app) selSummary() selSummary {
	gen := a.selGen()
	if s := a.selSum; s.ok && s.gen == gen && s.rows == a.rowsGen {
		return s
	}
	a.vc.builds.selSum++
	s := selSummary{gen: gen, rows: a.rowsGen, ok: true}
	if a.selSet != nil && a.selSet.PeekLen() > 0 {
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
	}
	a.selSum = s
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

// folderSummary totals the loaded listing; the inspector asks while nothing is
// chosen, so the totals are kept until the listing changes.
func (a *app) folderSummary() (folders, files int, bytes int64) {
	if a.listingRev != nil {
		a.listingRev.Get()
	}
	if c := &a.vc; c.sumOK && c.sumRaw == a.rawGen && c.sumN == len(a.raw) {
		return c.sumFolders, c.sumFiles, c.sumBytes
	}
	a.vc.builds.folderSum++
	defer func() {
		a.vc.sumFolders, a.vc.sumFiles, a.vc.sumBytes = folders, files, bytes
		a.vc.sumRaw, a.vc.sumN, a.vc.sumOK = a.rawGen, len(a.raw), true
	}()
	for _, e := range a.raw {
		if e.Folder {
			folders++
		} else {
			files++
			bytes += e.Size
		}
	}
	return
}
