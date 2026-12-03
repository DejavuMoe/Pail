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
		a := &app{sort: ui.SortOrder{Column: "name"}}
		for i, name := range strings.Split(names, "\n") {
			a.raw = append(a.raw, Entry{Key: fmt.Sprint(i), Name: name, Size: int64(i % 3), Folder: (mask>>uint(i%8))&1 != 0})
			if i%2 == 0 {
				a.sel.Add(fmt.Sprint(i))
			}
		}
		a.sel.Add("stale key")
		for step, q := range []string{"", query, "", query, "", query, ""} {
			switch step {
			case 3:
				// Replacing a listing with the same length still changes its sort order.
				a.raw = slices.Clone(a.raw)
				slices.Reverse(a.raw)
				a.rawGen++
			case 5:
				a.sort = ui.SortOrder{Column: "size", Descending: true}
			}
			a.search = q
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
			if a.sort.Column == "size" {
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
			if !slices.Equal(a.raw, raw) || !slices.Equal(a.rows, want) || len(a.byKey) != len(want) {
				t.Fatalf("step %d, query %q: rows %+v, want %+v", step, q, a.rows, want)
			}
			var selected []string
			for i, e := range want {
				if index, ok := a.byKey[e.Key]; !ok || index != i {
					t.Fatalf("step %d: row %d for key %q, want %d", step, index, e.Key, i)
				}
				if a.sel.Has(e.Key) {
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
	a := &app{sort: ui.SortOrder{Column: "name"}, raw: []Entry{
		{Key: "z", Name: "Zoo", Size: 9},
		{Key: "k1", Name: "K", Size: 2},
		{Key: "a1", Name: "ALPHA", Size: 2},
		{Key: "dir", Name: "Zulu", Folder: true},
		{Key: "k2", Name: "k", Size: 2},
		{Key: "a2", Name: "alpha", Size: 2},
		{Key: "cjk", Name: "报告", Size: 3},
	}}
	raw := slices.Clone(a.raw)
	check := func(want ...string) {
		t.Helper()
		a.rebuildRows()
		var got []string
		for i, e := range a.rows {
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
	a.sort.Descending = true
	check("dir", "cjk", "z", "k1", "k2", "a1", "a2")
	a.search = "  ALpHa  "
	check("a1", "a2")
	a.search = "K"
	check("k1", "k2")
	a.search = ""
	a.sort.Column = "size"
	check("dir", "z", "cjk", "a1", "a2", "k1", "k2")
	a.raw = []Entry{{Key: "new", Name: "ALPHA"}}
	raw = slices.Clone(a.raw)
	check("new")
}

func TestRowsDueThrottlesOnlyWhileLoading(t *testing.T) {
	t.Parallel()
	a := &app{post: func(func()) {}} // the wake-up timer finds nobody to wake
	a.rowsDirty = true

	if !a.rowsDue() { // never rebuilt: the first page shows at once
		t.Fatal("the first rows wait")
	}
	a.rebuildRows()
	if a.rowsDue() {
		t.Fatal("clean rows are due")
	}

	a.loading, a.rowsDirty = true, true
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
	a.loading = false // the listing ended
	if !a.rowsDue() {
		t.Fatal("rows of a finished listing wait")
	}
}

func TestRowsDueSortChangeIsImmediate(t *testing.T) {
	t.Parallel()
	a := &app{post: func(func()) {}, loading: true}
	a.rebuildRows()
	a.sort = ui.SortOrder{Column: "size"}
	if !a.rowsDue() {
		t.Fatal("a sort change waits for the interval while loading")
	}
}

func BenchmarkRebuildRows(b *testing.B) {
	for _, lowercase := range []bool{false, true} {
		for _, n := range []int{1000, 10000} {
			b.Run(fmt.Sprintf("%d/lowercase=%t", n, lowercase), func(b *testing.B) {
				a := &app{sort: ui.SortOrder{Column: "name"}}
				rng := rand.New(rand.NewPCG(7, 42))
				for i := 0; i < n; i++ {
					name := fmt.Sprintf("Report-%08d-%08d.json", rng.Uint32(), i)
					if lowercase {
						name = strings.ToLower(name)
					}
					a.raw = append(a.raw, Entry{Key: name, Name: name})
				}
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					a.sort.Descending = !a.sort.Descending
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
			a.search = "not found"
			a.rebuildRows()
			filteredRows, filteredIndex := a.rows, a.byKey
			a.search = ""
			b.ReportAllocs()
			for b.Loop() {
				a.rows, a.byKey = filteredRows, filteredIndex
				a.rebuildRows()
			}
		})
	}
}
