package main

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

func FuzzObjectListing(f *testing.F) {
	f.Add("Zoo\nK\nALPHA\nk\nalpha\n报告", "  ALpHa  ", uint8(1))
	f.Add("Report-01\nreport-02\nİ\ni\nΣ\nς", "i", uint8(42))
	f.Add("\xff\n\xfe\n\nx", "\uFFFD", uint8(5))
	f.Fuzz(func(t *testing.T, names, query string, mask uint8) {
		if len(names)+len(query) > 1024 {
			return
		}
		ui.TakeTurn(t)
		a := bareApp()
		a.selSet = ui.NewSet[string]()
		for i, name := range strings.Split(names, "\n") {
			a.raw = append(a.raw, Entry{Key: fmt.Sprint(i), Name: name, Size: int64(i % 3), Folder: (mask>>uint(i%8))&1 != 0})
			if i%2 == 0 {
				a.selSet.Add(fmt.Sprint(i))
			}
		}
		a.selSet.Add("stale key")
		for step, q := range []string{"", query, "", query, "", query, ""} {
			switch step {
			case 3:
				// Replacing a listing with the same length still changes its sort order.
				a.raw = slices.Clone(a.raw)
				slices.Reverse(a.raw)
				a.rawGen++
			case 5:
				a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: true}})
			}
			a.setSearch(q)
			raw := slices.Clone(a.raw)
			var want []Entry
			for _, e := range raw {
				if strings.Contains(strings.ToLower(e.Name), strings.ToLower(strings.TrimSpace(q))) {
					want = append(want, e)
				}
			}
			// Apply stable sorts from the least significant key to the most significant.
			slices.SortStableFunc(want, func(x, y Entry) int {
				return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
			})
			if a.activeSort()[0].Column == "size" {
				size := func(e Entry) int64 {
					if e.Folder {
						return 0
					}
					return e.Size
				}
				slices.SortStableFunc(want, func(x, y Entry) int { return cmp.Compare(size(y), size(x)) })
			}
			slices.SortStableFunc(want, func(x, y Entry) int {
				if x.Folder == y.Folder {
					return 0
				}
				if x.Folder {
					return -1
				}
				return 1
			})
			a.rebuildRows()
			if !slices.Equal(a.raw, raw) || !slices.Equal(a.rowsSig.Peek(), want) || len(a.byKey) != len(want) {
				t.Fatalf("step %d, query %q: rows %+v, want %+v", step, q, a.rowsSig.Peek(), want)
			}
			var selected []string
			for i, e := range want {
				if index, ok := a.byKey[e.Key]; !ok || index != i {
					t.Fatalf("step %d: row %d for key %q, want %d", step, index, e.Key, i)
				}
				if a.selSet.PeekHas(e.Key) {
					selected = append(selected, e.Key)
				}
			}
			if got := a.selectedKeys(); !slices.Equal(got, selected) || a.selectedCount() != len(selected) {
				t.Fatalf("step %d: selected %v, want %v", step, got, selected)
			}
		}
	})
}

func TestRebuildRowsPreservesNamesAndStableTies(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := bareApp([]Entry{
		{Key: "z", Name: "Zoo", Size: 9},
		{Key: "k1", Name: "K", Size: 2},
		{Key: "a1", Name: "ALPHA", Size: 2},
		{Key: "dir", Name: "Zulu", Folder: true},
		{Key: "k2", Name: "k", Size: 2},
		{Key: "a2", Name: "alpha", Size: 2},
		{Key: "cjk", Name: "报告", Size: 3},
	}...)
	raw := slices.Clone(a.raw)
	check := func(want ...string) {
		t.Helper()
		a.rebuildRows()
		var got []string
		for i, e := range a.rowsSig.Peek() {
			got = append(got, e.Key)
			if a.byKey[e.Key] != i {
				t.Fatalf("bad row index for %q", e.Key)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("rows=%v want=%v", got, want)
		}
		if !reflect.DeepEqual(a.raw, raw) {
			t.Fatal("sorting modified the source entries")
		}
	}
	check("dir", "a1", "a2", "k1", "k2", "z", "cjk")
	a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: true}})
	check("dir", "cjk", "z", "k1", "k2", "a1", "a2")
	a.setSearch("  ALpHa  ")
	check("a1", "a2")
	a.setSearch("K")
	check("k1", "k2")
	a.setSearch("")
	a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: true}})
	check("dir", "z", "cjk", "a1", "a2", "k1", "k2")
	a.raw = []Entry{{Key: "new", Name: "ALPHA"}}
	raw = slices.Clone(a.raw)
	check("new")
}

func TestRowsDueThrottlesOnlyWhileLoading(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := bareApp()
	a.post = func(func()) {} // the wake-up timer finds nobody to wake
	a.rowsDirty = true

	if !a.rowsDue() { // never rebuilt: the first page shows at once
		t.Fatal("the first rows wait")
	}
	a.rebuildRows()
	if a.rowsDue() {
		t.Fatal("clean rows are due")
	}

	a.setLoading(true)
	a.rowsDirty = true
	if a.rowsDue() {
		t.Fatal("a page that arrived right after a rebuild rebuilds again")
	}
	if !a.rebuildWake {
		t.Fatal("no wake-up is set for the skipped rebuild")
	}
	a.rebuiltAt = time.Now().Add(-2 * rebuildEvery)
	if !a.rowsDue() {
		t.Fatal("rows are still held back after the interval")
	}

	a.rebuildRows()
	a.rowsDirty = true
	a.setLoading(false) // the listing ended
	if !a.rowsDue() {
		t.Fatal("rows of a finished listing wait")
	}
}

func TestRowsDueSortChangeIsImmediate(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := bareApp()
	a.post = func(func()) {}
	a.setLoading(true)
	a.rebuildRows()
	a.sortBySig.Set([]ui.SortOrder{{Column: "size"}})
	if !a.rowsDue() {
		t.Fatal("a sort change waits for the interval while loading")
	}
}

func BenchmarkRebuildRows(b *testing.B) {
	for _, lowercase := range []bool{false, true} {
		for _, n := range []int{1000, 10000} {
			b.Run(fmt.Sprintf("%d/lowercase=%t", n, lowercase), func(b *testing.B) {
				a := bareApp()
				rng := rand.New(rand.NewPCG(7, 42))
				for i := 0; i < n; i++ {
					name := fmt.Sprintf("Report-%08d-%08d.json", rng.Uint32(), i)
					if lowercase {
						name = strings.ToLower(name)
					}
					a.raw = append(a.raw, Entry{Key: name, Name: name})
				}
				desc := false
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					desc = !desc
					a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: desc}})
					a.rebuildRows()
				}
			})
		}
	}
}

func BenchmarkClearObjectFilter(b *testing.B) {
	for _, n := range []int{1_000, 100_000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := benchApp(n)
			a.setSearch("not found")
			a.rebuildRows()
			filteredRows, filteredIndex := a.rowsSig.Peek(), a.byKey
			a.setSearch("")
			b.ReportAllocs()
			for b.Loop() {
				a.rowsSig.Set(filteredRows)
				a.byKey = filteredIndex
				a.rebuildRows()
			}
		})
	}
}

// A listing that arrives in pages has its names folded as they come, and once
// it is complete raw takes the sorted copy as its own: one array of entries
// for raw and the rows, sorted and filtered as a listing kept in its order.
func TestCompleteListingKeepsOneArrayOfEntries(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	pages := [][]Entry{
		{{Key: "z", Name: "Zoo", Size: 9}, {Key: "k1", Name: "K", Size: 2, StorageClass: "GLACIER"}, {Key: "a1.txt", Name: "ALPHA", Size: 2}},
		{{Key: "dir/", Name: "Zulu", Folder: true}, {Key: "k2", Name: "k", Size: 2}, {Key: "a2.TXT", Name: "alpha", Size: 2}, {Key: "cjk.md", Name: "报告", Size: 3}},
	}
	a := bareApp()
	a.setRaw(pages[0], foldNames(pages[0]), false)
	a.rawGen++
	a.rebuildRows()
	a.appendRaw(pages[1], foldNames(pages[1]))
	a.rawGen++
	a.rawSettled = true // the last page
	a.rebuildRows()
	if a.vc.builds.folded != 0 {
		t.Fatalf("the UI thread folded %d names the pages brought folded", a.vc.builds.folded)
	}
	if &a.raw[0] != &a.rowsSig.Peek()[0] || len(a.raw) != 7 {
		t.Fatal("a complete listing keeps its entries twice")
	}
	// The same listing kept in listing order is what every sort must match.
	ref := bareApp(slices.Concat(pages...)...)
	for _, s := range []ui.SortOrder{
		{Column: "name", Descending: true}, {Column: "size"}, {Column: "size", Descending: true},
		{Column: "type"}, {Column: "class", Descending: true}, {Column: "name"},
	} {
		for _, q := range []string{"", "a", " K "} {
			a.sortBySig.Set([]ui.SortOrder{s})
			ref.sortBySig.Set([]ui.SortOrder{s})
			a.setSearch(q)
			ref.setSearch(q)
			a.rebuildRows()
			ref.rebuildRows()
			if !slices.Equal(a.rowsSig.Peek(), ref.rowsSig.Peek()) {
				t.Fatalf("sort %+v, filter %q: rows %v, want %v", s, q, keysOf(a.rowsSig.Peek()), keysOf(ref.rowsSig.Peek()))
			}
			if q == "" && &a.raw[0] != &a.rowsSig.Peek()[0] {
				t.Fatalf("sort %+v: raw and the rows are two arrays again", s)
			}
		}
	}
	if f, n, b := a.folderSummary(); f != 1 || n != 6 || b != 20 {
		t.Fatalf("summary %d folders, %d files, %d bytes", f, n, b)
	}
	if a.vc.builds.folded != 0 {
		t.Fatalf("sorting folded %d names again", a.vc.builds.folded)
	}
	// A new listing starts over in its own order.
	a.setSearch("")
	a.setRaw([]Entry{{Key: "new", Name: "NEW"}}, nil, false)
	a.rawGen++
	a.rebuildRows()
	if len(a.rowsSig.Peek()) != 1 || a.rowsSig.Peek()[0].Key != "new" || a.vc.builds.folded != 1 || a.rawPos != nil {
		t.Fatalf("a new listing: rows %v, folded %d, positions %v", keysOf(a.rowsSig.Peek()), a.vc.builds.folded, a.rawPos)
	}
}

func keysOf(rows []Entry) []string {
	keys := make([]string, len(rows))
	for i, e := range rows {
		keys[i] = e.Key
	}
	return keys
}

// BenchmarkRebuildRowsBySize sorts 10 000 entries, half of them folders with a
// known size, by the Size column: each folder comparison asks for a size.
func BenchmarkRebuildRowsBySize(b *testing.B) {
	a := bareApp()
	by := map[string]folderSize{}
	for i := 0; i < 5000; i++ {
		name := fmt.Sprintf("dir-%05d/", i)
		a.raw = append(a.raw, Entry{Key: name, Name: name, Folder: true})
		by[sizeKey("", "", name)] = folderSize{state: sizeReady, est: core.Estimate{Bytes: int64(i*7919) % 5000}}
		file := fmt.Sprintf("file-%05d", i)
		a.raw = append(a.raw, Entry{Key: file, Name: file, Size: int64(i)})
	}
	a.sizes = ui.NewStore(folderSizes{by: by, ver: 1})
	desc := false
	b.ReportAllocs()
	for b.Loop() {
		desc = !desc
		a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: desc}})
		a.rebuildRows()
	}
}
