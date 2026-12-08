package main

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// reload lists the current scope again: what it shows may have changed, so the
// folder sizes it could have made wrong go (dropSizes).
func (a *app) reload() {
	if a.scopeSig.Peek().Bucket != "" {
		a.dropSizes(a.scopeSig.Peek())
	}
	a.listScope()
}

// listScope lists the current scope page by page. The old rows stay on screen
// until the first page arrives, and the table fills as pages come in; every
// further page is requested right away until the listing ends.
func (a *app) listScope() {
	if a.scopeSig.Peek().Bucket == "" || a.reloadHook() {
		return
	}
	if a.cancelList != nil {
		a.cancelList()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancelList = cancel
	a.listGen++
	gen, scope, flat := a.listGen, a.scopeSig.Peek(), a.flatSig.Peek()
	quiet, began, acct := a.listQuiet, time.Now(), a.account()
	// What the list of recent operations says of this listing, however it ends;
	// each ending takes its own copy.
	base := opEntry{what: tookList, ran: true, account: scope.AccountID, accountName: acct.Name, where: scopeText(scope)}
	a.setListState(true, "")
	go func() {
		defer cancel() // the listing ended, failed or was left: its context goes
		token := ""
		seen := map[string]bool{} // the page tokens asked with
		for first := true; ; first = false {
			if token != "" {
				seen[token] = true
			}
			page, err := a.svc.List(ctx, scope, core.ListOptions{Token: token, Flat: flat})
			if ctx.Err() != nil {
				// Left before it ended: another folder was opened, or the account changed.
				if !quiet {
					left := base
					left.state, left.d = opCanceled, time.Since(began)
					a.post(func() { a.noteOp(left) })
				}
				return
			}
			if flat && err == nil {
				page.Entries = flatEntries(page.Entries, scope.Prefix)
			}
			// The names are folded here, off the UI thread, once: every sort
			// and filter of the listing reads them (rawIndex).
			var lower []string
			if err == nil {
				lower = foldNames(page.Entries)
			}
			// A server that hands back a page token it gave before would have
			// the listing go round forever, showing the same pages again: the
			// page is kept and the listing stops there, saying so.
			stalled := err == nil && page.NextToken != "" && seen[page.NextToken]
			isFirst, took := first, time.Since(began)
			a.post(func() {
				if gen != a.listGen {
					return
				}
				if err != nil {
					a.setListErr(a.noteErr(err, "list", func() {
						if gen == a.listGen {
							a.reload()
						}
					}))
					a.setLoading(false)
					if !quiet {
						failed := base
						failed.state, failed.d, failed.err = opFailed, took, a.listErrSig.Peek()
						a.noteOp(failed)
					}
					return
				}
				if isFirst {
					a.setRaw(page.Entries, lower, false)
				} else {
					a.appendRaw(page.Entries, lower)
				}
				a.rawGen++
				a.rowsDirty = true
				if stalled {
					a.setListErr(locales.ObjectsListStalled())
					a.setLoading(false)
					if !quiet {
						failed := base
						failed.state, failed.d, failed.n, failed.err = opFailed, took, len(a.raw), a.listErrSig.Peek()
						a.noteOp(failed)
					}
					return
				}
				if page.NextToken == "" {
					a.rawSettled = true // the rows rebuilt next take raw over (shareRaw)
					if !quiet {
						done := base
						done.d, done.n = took, len(a.raw)
						a.noteOp(done)
					}
					a.pruneSelection()
					a.applySelectAfter()
					// After the rows: the table goes from the old rows to the new
					// ones, never through an empty, loaded folder.
					a.setLoading(false)
				}
			})
			if err != nil || stalled || page.NextToken == "" {
				return
			}
			token = page.NextToken
		}
	}()
}

// applySelectAfter selects the key a finished action asked for (a new folder).
func (a *app) applySelectAfter() {
	if a.selectAfter == "" {
		return
	}
	if _, ok := a.byKey[a.selectAfter]; ok {
		a.setSingle(a.selectAfter)
	}
	a.selectAfter = ""
}

// pruneSelection drops selected keys that are no longer listed.
func (a *app) pruneSelection() {
	a.rebuildRows()
	if a.selSet == nil || a.selSet.PeekLen() == 0 {
		return
	}
	for _, k := range a.selSet.PeekKeys() {
		if _, ok := a.byKey[k]; !ok {
			a.selSet.Delete(k)
		}
	}
}

// activeSort is the order of the rows, column by column: what the table's
// headers chose (sortBySig), by name until they chose.
func (a *app) activeSort() []ui.SortOrder {
	if by := a.sortBySig.Peek(); len(by) > 0 {
		return by
	}
	return []ui.SortOrder{{Column: "name"}}
}

// sortedBySize reports whether any active sort column is "size".
func (a *app) sortedBySize() bool {
	for _, o := range a.activeSort() {
		if o.Column == "size" {
			return true
		}
	}
	return false
}

// rebuildEvery is how often the rows are rebuilt while a listing is still
// arriving. Each rebuild sorts everything loaded so far, so doing it for every
// page of a huge folder would cost more than loading it.
const rebuildEvery = 250 * time.Millisecond

// rowsDue reports whether this turn should rebuild the rows. A changed sort,
// search or a finished listing rebuilds at once; pages that arrive during a
// listing wait for the next rebuildEvery, and a timer brings that turn about
// when no other event does.
func (a *app) rowsDue() bool {
	sortChanged := !slices.Equal(a.activeSort(), a.sortBySeen)
	if !a.rowsDirty && !a.sizeDirty && !sortChanged {
		return false
	}
	// Folder sizes that arrive while the rows are sorted by size are batched
	// like the pages of a listing: each one moves a folder, but a sort per
	// size would cost more than the moves are worth.
	waits := a.loadingSig.Peek() || a.sizeDirty && !a.rowsDirty
	if !waits || sortChanged || a.rebuiltAt.IsZero() {
		return true
	}
	wait := rebuildEvery - time.Since(a.rebuiltAt)
	if wait <= 0 {
		return true
	}
	if !a.rebuildWake {
		a.rebuildWake = true
		ctx := a.ctx
		a.rebuildTimer = time.AfterFunc(wait, func() {
			if ctx != nil && ctx.Err() != nil {
				return // the app stopped as the timer fired
			}
			a.post(func() { a.rebuildWake, a.rebuildTimer = false, nil })
		})
	}
	return false
}

// rawShown is which listing the rows were last rebuilt from: its generation
// (rawGen) and how many entries it holds.
type rawShown struct {
	gen uint64
	n   int
}

// sortedCache is the whole listing in sort order with its names in lower case:
// a filter keystroke only picks from it, and a sort, a listing or a folder
// size that arrives is what makes it again.
type sortedCache struct {
	ok     bool
	rawGen uint64
	rawN   int
	sortBy []ui.SortOrder
	sizes  uint64 // the folder sizes' version it sorted by (folderSizes.ver), while sorted by size
	all    []Entry
	lower  []string
	pos    []int32        // the listing's order of all, made when raw is to share it (shareRaw)
	byKey  map[string]int // built when the unfiltered listing is first shown
}

// rebuildRows filters and sorts raw into rows: folders always first.
func (a *app) rebuildRows() {
	order := a.activeSort()
	sc := &a.srt
	var sizes uint64
	if a.sizes != nil && a.sortedBySize() {
		sizes = a.sizes.Peek().ver
	}
	if !(sc.ok && sc.rawGen == a.rawGen && sc.rawN == len(a.raw) && slices.Equal(sc.sortBy, order) && sc.sizes == sizes) {
		a.vc.builds.sorted++
		all, lower, pos := a.sortEntries(order)
		var byKey map[string]int
		// A listing that came back as it was keeps the entries shown, and raw
		// takes them over (shareRaw) rather than a second array of the same.
		if a.byKey != nil && sameEntries(all, a.rowsSig.Peek()) {
			all, byKey = a.rowsSig.Peek(), a.byKey
		}
		*sc = sortedCache{ok: true, rawGen: a.rawGen, rawN: len(a.raw), sortBy: slices.Clone(order), sizes: sizes, all: all, lower: lower, pos: pos, byKey: byKey}
	}
	a.shareRaw()
	q := strings.ToLower(strings.TrimSpace(a.searchSig.Peek()))
	rows, byKey := sc.all, sc.byKey
	if q == "" {
		if byKey == nil {
			byKey = indexRows(rows, a.spareIndex(sc))
			sc.byKey = byKey
		}
	} else {
		rows = make([]Entry, 0, len(sc.all))
		for i, e := range sc.all {
			if strings.Contains(sc.lower[i], q) {
				rows = append(rows, e)
			}
		}
		byKey = indexRows(rows, a.spareIndex(sc))
	}
	a.rowsDirty, a.sizeDirty = false, false
	a.sortBySeen = slices.Clone(order)
	a.rebuiltAt = time.Now()
	a.rawSig.Set(rawShown{gen: a.rawGen, n: len(a.raw)})
	// The cached entries and index are read-only once installed.
	a.setRows(rows, byKey)
}

// sortEntries orders indices according to sortBy priority so entries move once.
// The names were folded as the listing arrived (rawIndex); pos is made when
// raw is to share the result.
func (a *app) sortEntries(sortBy []ui.SortOrder) ([]Entry, []string, []int32) {
	if a.raw == nil {
		return nil, nil, nil
	}
	names, place := a.rawIndex()
	order := make([]int, len(a.raw))
	for i := range order {
		order[i] = i
	}
	// at is where entry i came in the listing: ties keep that order.
	at := func(i int) int {
		if place != nil {
			return int(place[i])
		}
		return i
	}
	var sizes folderSizes // the folder sizes and scope, read once rather than per comparison
	var scope Scope
	if a.sizes != nil && slices.ContainsFunc(sortBy, func(s ui.SortOrder) bool { return s.Column == "size" }) {
		sizes, scope = a.sizes.Peek(), a.scopeSig.Peek()
	}
	var exts []string // the Type column's keys, made once rather than per comparison
	for _, s := range sortBy {
		if s.Column == "type" {
			exts = make([]string, len(a.raw))
			for i := range a.raw {
				exts[i] = extOf(a.raw[i])
			}
			break
		}
	}
	slices.SortFunc(order, func(i, j int) int {
		x, y := &a.raw[i], &a.raw[j]
		if x.Folder != y.Folder {
			if x.Folder {
				return -1
			}
			return 1
		}
		for _, s := range sortBy {
			d := 0
			switch s.Column {
			case "name", "":
				d = strings.Compare(names[i], names[j])
			case "size":
				if x.Folder {
					// Folders whose size is known sort by it; the others, as if empty.
					xs, _ := a.knownSizeIn(&sizes, scope, x.Key)
					ys, _ := a.knownSizeIn(&sizes, scope, y.Key)
					d = cmp.Compare(xs, ys)
				} else {
					d = cmp.Compare(x.Size, y.Size)
				}
			case "type":
				if !x.Folder {
					d = strings.Compare(exts[i], exts[j])
				}
			case "modified":
				if !x.Folder {
					d = x.Modified.Compare(y.Modified)
				}
			case "class":
				if !x.Folder {
					d = strings.Compare(x.StorageClass, y.StorageClass)
				}
			}
			if d != 0 {
				if s.Descending {
					d = -d
				}
				return d
			}
		}
		// Ties (and folders without a size/name sort) fall back to ascending name.
		if d := strings.Compare(names[i], names[j]); d != 0 {
			return d
		}
		return cmp.Compare(at(i), at(j)) // keep listing order for equal rows
	})
	rows, lower := make([]Entry, len(order)), make([]string, len(order))
	var pos []int32
	if a.rawSettled {
		pos = make([]int32, len(order))
	}
	for i, j := range order {
		rows[i], lower[i] = a.raw[j], names[j]
		if pos != nil {
			pos[i] = int32(at(j))
		}
	}
	return rows, lower, pos
}

// ---- the listing's own index ---------------------------------------------------------------
//
// raw is the listing as it arrived. Beside it, by raw index, rawLower holds
// each name in lower case, folded once as its page came (foldNames), and
// rawPos the place it came in, once raw no longer is in that order. While a
// listing arrives, raw is in listing order and the sorted copy
// (sortedCache.all, which rows is, unfiltered) is a second array of every
// entry. Once it is complete, raw takes that sorted array as its own
// (shareRaw): one array of entries serves both, rawPos keeping the order of
// the listing that ties in a sort fall back to.

// foldNames is the names of es in lower case, as the filter and the sort
// compare them.
func foldNames(es []Entry) []string {
	out := make([]string, len(es))
	for i := range es {
		out[i] = strings.ToLower(es[i].Name)
	}
	return out
}

// setRaw makes es the listing, lower its folded names (nil: folded when
// first needed). complete says no page will follow.
func (a *app) setRaw(es []Entry, lower []string, complete bool) {
	if n := len(a.raw); n > 0 && (len(es) == 0 || &es[0] != &a.raw[0]) {
		a.mem.dropped(listingBytes(n))
	}
	a.raw, a.rawPos, a.rawSettled = es, nil, complete
	a.rawLower, a.rawBase = nil, nil
	if len(es) > 0 && len(lower) == len(es) {
		a.rawLower, a.rawBase = lower, &es[0]
	}
}

// appendRaw adds a page to the listing, lower its folded names.
func (a *app) appendRaw(es []Entry, lower []string) {
	known := len(a.raw) > 0 && a.rawBase == &a.raw[0] && len(a.rawLower) == len(a.raw) && (a.rawPos == nil || len(a.rawPos) == len(a.raw))
	a.raw = append(a.raw, es...)
	switch {
	case len(a.raw) == 0:
	case known && len(lower) == len(es):
		// The entries before the page did not change in the move: their
		// folded names and places hold.
		a.rawLower = append(a.rawLower, lower...)
		for i := len(a.rawPos); a.rawPos != nil && i < len(a.raw); i++ {
			a.rawPos = append(a.rawPos, int32(i))
		}
		a.rawBase = &a.raw[0]
	default:
		a.rawBase = nil // rawIndex folds them all again
	}
}

// rawIndex returns rawLower and rawPos made to match raw. Entries appended to
// raw without appendRaw (tests) are folded now; a raw replaced without
// setRaw has them all made again, in its own order.
func (a *app) rawIndex() (lower []string, pos []int32) {
	raw := a.raw
	if len(raw) == 0 {
		a.rawLower, a.rawPos, a.rawBase = nil, nil, nil
		return nil, nil
	}
	if a.rawBase != &raw[0] || a.rawPos != nil && len(a.rawPos) != len(a.rawLower) {
		a.rawLower, a.rawPos = nil, nil
	}
	if n := len(raw); len(a.rawLower) > n {
		// raw was cut short where it stands: what is left holds. The capacity
		// goes too, so that what is appended next does not write into an
		// array the sorted cache may share.
		a.rawLower = a.rawLower[:n:n]
		if a.rawPos != nil {
			a.rawPos = a.rawPos[:n:n]
		}
	}
	if n := len(a.rawLower); n < len(raw) {
		a.vc.builds.folded += len(raw) - n
		a.rawLower = append(a.rawLower, foldNames(raw[n:])...)
		for i := len(a.rawPos); a.rawPos != nil && i < len(raw); i++ {
			a.rawPos = append(a.rawPos, int32(i))
		}
	}
	a.rawBase = &raw[0]
	return a.rawLower, a.rawPos
}

// shareRaw has a complete listing take the sorted copy as raw, so that its
// entries are kept once: the array raw held until now goes. raw is in sort
// order from then on, and rawPos says where each entry came in the listing.
// The cache stays valid: the same entries, as many.
func (a *app) shareRaw() {
	sc := &a.srt
	n := len(a.raw)
	if !a.rawSettled || n == 0 || len(sc.all) != n || len(sc.pos) != n || len(sc.lower) != n || &sc.all[0] == &a.raw[0] {
		return
	}
	old := cap(a.raw)
	a.raw, a.rawLower, a.rawPos, a.rawBase = sc.all, sc.lower, sc.pos, &sc.all[0]
	a.mem.dropped(int64(old) * int64(unsafe.Sizeof(Entry{})))
}

// listingBytes is about what n entries of a listing hold: the entries, and the
// text of their keys and names.
func listingBytes(n int) int64 { return int64(n) * (int64(unsafe.Sizeof(Entry{})) + 64) }

// spareIndex is the index of the shown rows when the rebuild is about to replace
// it, so that indexRows can fill it again rather than allocate another. It is
// nil when it may be the cache's own (the unfiltered rows, kept to be shown
// again): that one has as many entries as the cache has rows.
func (a *app) spareIndex(sc *sortedCache) map[string]int {
	if sc.byKey != nil && len(a.byKey) == len(sc.byKey) {
		return nil
	}
	return a.byKey
}

// indexRows is the position of each row by key. It fills reuse, emptied, when
// one is given and its capacity is not far more than the rows need (a map never
// shrinks); the caller owns it from then on.
func indexRows(rows []Entry, reuse map[string]int) map[string]int {
	byKey := reuse
	if byKey == nil || len(byKey) > 2*len(rows) {
		byKey = make(map[string]int, len(rows))
	} else {
		clear(byKey)
	}
	for i, e := range rows {
		byKey[e.Key] = i
	}
	return byKey
}
