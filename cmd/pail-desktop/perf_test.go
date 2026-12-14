package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// These tests pin the cost of the UI's bookkeeping by counting what it does,
// not by timing it: how many times a task list was indexed, how many batches
// reached the UI thread, how many times a derived value was made again.

// ---- task events --------------------------------------------------------------------------------

func finishedTasks(n int) []Task {
	ts := make([]Task, n)
	for i := range ts {
		ts[i] = Task{ID: fmt.Sprintf("t%06d", i), Kind: core.KindUpload, Status: core.StatusSucceeded, Created: time.Unix(int64(i), 0)}
	}
	return ts
}

// The removals of one drain (Clear finished, the retention dropping the oldest)
// are applied in one pass: the list is compacted and indexed once, however
// many tasks go.
func TestTaskRemovalsAreAppliedInOnePass(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	const n = 50000
	h.a.setTasks(finishedTasks(n))
	reindexed, applied := h.a.reindexes, h.a.applies
	for i := 0; i < n; i += 2 {
		h.a.onEvent(core.Event{Task: Task{ID: fmt.Sprintf("t%06d", i)}, Removed: true})
	}
	h.a.drain()
	if h.a.applies != applied+1 {
		t.Fatalf("%d batches applied, want 1", h.a.applies-applied)
	}
	if h.a.reindexes != reindexed {
		t.Fatalf("the task list was indexed from scratch %d times for one drain of removals", h.a.reindexes-reindexed)
	}
	if len(h.a.tasks) != n/2 || len(h.a.taskIdx) != n/2 {
		t.Fatalf("%d tasks, %d indexed, want %d", len(h.a.tasks), len(h.a.taskIdx), n/2)
	}
	for i, tk := range h.a.tasks {
		if want := fmt.Sprintf("t%06d", 2*i+1); tk.ID != want || h.a.taskIdx[tk.ID] != i {
			t.Fatalf("position %d holds %s (indexed at %d), want %s", i, tk.ID, h.a.taskIdx[tk.ID], want)
		}
	}
	// A task dropped and sent again in one drain is the new one.
	h.a.onEvent(core.Event{Task: Task{ID: "t000001"}, Removed: true})
	h.a.onEvent(core.Event{Task: Task{ID: "t000001", Status: core.StatusQueued, Kind: core.KindUpload}})
	h.a.drain()
	if i, ok := h.a.taskIdx["t000001"]; !ok || h.a.tasks[i].Status != core.StatusQueued || len(h.a.tasks) != n/2 {
		t.Fatalf("re-added task: idx %d %v, %d tasks", i, ok, len(h.a.tasks))
	}
}

// Progress events reach the UI thread at a bounded rate, as one batch with the
// latest numbers; anything else is applied at once.
func TestProgressEventsAreCoalesced(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.settle()
	applied := h.a.applies
	run := func(done int64) core.Event {
		return core.Event{Task: Task{ID: "p", Kind: core.KindUpload, Status: core.StatusRunning, BytesTotal: 1000, BytesDone: done}}
	}
	for i := int64(1); i <= 1000; i++ {
		h.a.onEvent(run(i))
	}
	h.a.drain()
	if got := h.a.applies - applied; got != 1 {
		t.Fatalf("%d batches for 1000 progress events, want the first one at once", got)
	}
	// The rest waits for its slot, and is not lost.
	h.waitFor("the last progress", func() bool {
		i, ok := h.a.taskIdx["p"]
		return ok && h.a.tasks[i].BytesDone == 1000
	})
	if got := h.a.applies - applied; got > 3 {
		t.Fatalf("%d batches for 1000 progress events, want at most 3", got)
	}
	// A finish is not made to wait for the slot.
	applied = h.a.applies
	h.a.onEvent(run(1000))
	h.a.onEvent(core.Event{Task: Task{ID: "p", Kind: core.KindUpload, Status: core.StatusSucceeded, BytesTotal: 1000, BytesDone: 1000}})
	h.a.drain()
	if i := h.a.taskIdx["p"]; h.a.tasks[i].Status != core.StatusSucceeded || h.a.applies != applied+1 {
		t.Fatalf("the finish was not applied at once: %v, %d batches", h.a.tasks[i].Status, h.a.applies-applied)
	}
}

// ---- what a frame derives ----------------------------------------------------------------------

// A frame in which neither the choice nor the rows moved makes none of the
// values derived from them again, creates zero UI nodes, and does zero frame
// work; a click mygo's table handles updates only what depends on the choice.
func TestFramesReuseWhatIsDerivedFromTheSelection(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.selectAll()
	h.settle()
	b := h.a.vc.builds
	st0 := h.tt.Stats()
	for range 5 {
		h.tt.Frame()
	}
	if got := h.a.vc.builds; got != b {
		t.Fatalf("five frames with nothing changed built %+v, want %+v", got, b)
	}
	if st1 := h.tt.Stats(); st1.Made != st0.Made || st1.Frames != st0.Frames {
		t.Fatalf("idle frames did work: Made %d->%d, Frames %d->%d", st0.Made, st1.Made, st0.Frames, st1.Frames)
	}
	// mygo's table changes the choice on a click through a.selSet.
	h.mustClick("manifest.json")
	h.tt.Frame()
	if keys := h.a.selectedKeys(); len(keys) != 1 || keys[0] != "manifest.json" {
		t.Fatalf("selection after the click: %v", keys)
	}
	if got := h.a.vc.builds; got.keys == b.keys || got.selSum == b.selSum {
		t.Fatalf("a click did not invalidate what is derived from the choice: %+v then %+v", b, got)
	}
	b = h.a.vc.builds
	st0 = h.tt.Stats()
	for range 3 {
		h.tt.Frame()
	}
	if got := h.a.vc.builds; got != b {
		t.Fatalf("frames after the click built %+v, want %+v", got, b)
	}
	if st1 := h.tt.Stats(); st1.Made != st0.Made || st1.Frames != st0.Frames {
		t.Fatalf("idle frames after click did work: Made %d->%d, Frames %d->%d", st0.Made, st1.Made, st0.Frames, st1.Frames)
	}
	assertCleanReactivity(t, h.tt)
}

func assertCleanReactivity(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("signal writes in owned scope: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("static effects reading no signals: %v", got)
	}
	if got := tt.StoreWrites(); len(got) > 0 {
		t.Errorf("store writes outside Update: %v", got)
	}
}

func TestSelectionSetReactsToEveryChange(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := bareApp()
	gen := a.selGen()
	if a.selGen() != gen {
		t.Fatal("reading selGen with nothing changed advanced the counter")
	}
	for _, c := range []struct {
		name string
		f    func()
	}{
		{"add", func() { a.selSet.Add("a") }},
		{"delete", func() { a.selSet.Delete("a") }},
		{"toggle", func() { a.selSet.Toggle("b") }},
		{"clear", func() { a.selSet.Clear() }},
		{"replace", func() { a.selSet.Replace("c", "d") }},
	} {
		before := a.selGen()
		c.f()
		if a.selGen() == before {
			t.Errorf("%s through ui.Set went unnoticed by selGen", c.name)
		}
	}
}

// MyGo 1.0 deterministic work budgets:
//  1. Idle frames make 0 nodes and do 0 work.
//  2. Toggling row selection does not rebuild the object table.
//  3. Streaming transfer progress updates transfers without rebuilding object
//     table rows.
func TestMyGo10WorkBudgets(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	mod := time.Date(2026, 3, 14, 9, 26, 0, 0, time.UTC)
	for i := range 80 {
		name := fmt.Sprintf("budget-%03d.json", i)
		a.raw = append(a.raw, Entry{Key: name, Name: name, Size: int64(i+1) * 512, Modified: mod, StorageClass: "STANDARD"})
	}
	a.rawGen++
	a.rebuildRows()
	h.settle()

	// 1. Idle frames make 0 nodes and perform 0 work.
	before := h.tt.Stats()
	for range 5 {
		h.tt.Frame()
	}
	after := h.tt.Stats()
	if after.Made != before.Made || after.Frames != before.Frames {
		t.Fatalf("idle frames: Made %d->%d, Frames %d->%d (want 0 delta)", before.Made, after.Made, before.Frames, after.Frames)
	}

	// 2. Toggling selection with the selection bar already visible does not
	// rebuild the table rows.
	a.selSet.Replace("README.txt", "manifest.json")
	h.settle()
	rowTextBefore := a.vc.builds.rowText
	before = h.tt.Stats()
	a.selSet.Toggle("budget-000.json")
	h.tt.Frame()
	after = h.tt.Stats()
	if a.vc.builds.rowText != rowTextBefore {
		t.Fatalf("toggling selection rebuilt row texts: %d -> %d", rowTextBefore, a.vc.builds.rowText)
	}
	if made := after.Made - before.Made; made > 24 {
		t.Fatalf("toggling selection made %d nodes (want <= 24; table has %d rows)", made, len(a.rowsSig.Peek()))
	}

	// 3. Streaming transfer progress updates transfers without rebuilding
	// object table rows.
	a.onEvent(core.Event{Task: Task{
		ID: "stream-1", Kind: core.KindUpload, Title: "Upload archive.tar.gz",
		Status: core.StatusRunning, BytesTotal: 100 << 20, BytesDone: 10 << 20, Speed: 20 << 20, Created: mod,
	}})
	a.drain()
	a.setTransfersOpen(true)
	a.setTransTab(0)
	h.settle()

	rowTextBefore = a.vc.builds.rowText
	before = h.tt.Stats()
	a.onEvent(core.Event{Task: Task{
		ID: "stream-1", Kind: core.KindUpload, Title: "Upload archive.tar.gz",
		Status: core.StatusRunning, BytesTotal: 100 << 20, BytesDone: 50 << 20, Speed: 25 << 20, Created: mod,
	}})
	a.drain()
	h.tt.Frame()
	after = h.tt.Stats()
	if a.vc.builds.rowText != rowTextBefore {
		t.Fatalf("transfer progress rebuilt object table row texts: %d -> %d", rowTextBefore, a.vc.builds.rowText)
	}
	if made := after.Made - before.Made; made > 40 {
		t.Fatalf("transfer progress update made %d nodes (want <= 40; object table has %d rows)", made, len(a.rowsSig.Peek()))
	}
	assertCleanReactivity(t, h.tt)
}

func TestListingDerivedValuesAreKept(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.tt.Frame()
	a := h.a
	a.folderSummary()
	canSizeShown(a)
	b := a.vc.builds
	for range 4 {
		h.tt.Frame()
		a.folderSummary()
		canSizeShown(a)
	}
	if got := a.vc.builds; got != b {
		t.Fatalf("frames over an unchanged listing built %+v, want %+v", got, b)
	}
	// The listing changing, as the rows rebuilt from it show, is what makes
	// them again.
	a.setRaw(append(slices.Clone(a.raw), Entry{Key: "zzz/", Name: "zzz", Folder: true}), nil, true)
	a.rawGen++
	a.rebuildRows()
	if f, _, _ := a.folderSummary(); f != 7 {
		t.Fatalf("%d folders after one was added, want 7", f)
	}
	// Sizing a folder changes the answer of canSizeShown without the rows moving.
	if !canSizeShown(a) {
		t.Fatal("folders are shown and none is being sized")
	}
	for _, e := range a.rowsSig.Peek() {
		if e.Folder {
			s := a.scopeSig.Peek()
			s.Prefix = e.Key
			a.sizes.Update(func(sz *folderSizes) {
				sz.by = map[string]folderSize{}
				for _, e2 := range a.rowsSig.Peek() {
					if e2.Folder {
						s.Prefix = e2.Key
						sz.by[sizeKey(s.AccountID, s.Bucket, e2.Key)] = folderSize{scope: s, state: sizeRunning}
					}
				}
			})
			break
		}
	}
	if canSizeShown(a) {
		t.Fatal("every shown folder is being sized, nothing is left to ask for")
	}
}

func TestFilterDoesNotSortAgain(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := benchApp(2000)
	a.vc.builds.sorted = 0
	for _, q := range []string{"0001", "0001 ", "report-0000012", "", "REPORT-00000"} {
		a.setSearch(q)
		a.rebuildRows()
	}
	if got := a.vc.builds.sorted; got != 0 {
		t.Fatalf("filtering sorted the listing %d times", got)
	}
	a.setSearch("report-0000019")
	a.rebuildRows()
	if len(a.rowsSig.Peek()) != 10 || a.rowsSig.Peek()[0].Name != "folder/report-00000190.json" {
		t.Fatalf("filtered rows %d, first %q", len(a.rowsSig.Peek()), a.rowsSig.Peek()[0].Name)
	}
	a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: true}})
	a.rebuildRows()
	if a.vc.builds.sorted != 1 || a.rowsSig.Peek()[0].Name != "folder/report-00000199.json" {
		t.Fatalf("a new sort order: %d sorts, first %q", a.vc.builds.sorted, a.rowsSig.Peek()[0].Name)
	}
	a.setSearch("")
	a.raw = append(a.raw, Entry{Key: "x", Name: "report-new", Size: 1 << 40})
	a.rawGen++
	a.rebuildRows()
	if a.vc.builds.sorted != 2 || a.rowsSig.Peek()[0].Name != "report-new" {
		t.Fatalf("a new listing: %d sorts, first %q", a.vc.builds.sorted, a.rowsSig.Peek()[0].Name)
	}
}

func TestFolderSizesArriveInBatches(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := benchApp(10)
	a.sortBySig.Set([]ui.SortOrder{{Column: "size"}})
	a.rebuildRows()
	a.post = func(func()) {} // the wake-up timer finds nobody to wake
	a.sizeDirty = true
	if a.rowsDue() {
		t.Fatal("a folder size that just arrived rebuilt the rows at once, right after a rebuild")
	}
	a.rebuiltAt = time.Now().Add(-time.Second)
	if !a.rowsDue() {
		t.Fatal("the folder sizes that arrived were not applied after the wait")
	}
	a.rowsDirty = true
	a.rebuiltAt = time.Now()
	if !a.rowsDue() {
		t.Fatal("a finished listing waited")
	}
}

// The commands the native menu asks about every frame are answered from the
// summary, not from the keys.
func TestMenuPredicatesDoNotWalkTheSelection(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	h.tt.Frame()
	h.a.vc.builds.keys = 0
	for range 10 {
		if !hasObjectSelection(h.a) {
			t.Fatal("an object is chosen")
		}
		hasCDNSelection(h.a)
	}
	if h.a.vc.builds.keys != 0 {
		t.Fatalf("the predicates built the selected keys %d times", h.a.vc.builds.keys)
	}
}

// ---- frames (benchmarks) ------------------------------------------------------------------------

// benchTable is the app over the demo account with n more objects in the open
// folder and its table drawn, for the frame benchmarks: what a frame costs is
// read from its allocations, the headless renderer drawing it all the same.
func benchTable(b *testing.B, n int) (*app, *ui.Tester) {
	b.Helper()
	ui.TakeTurn(b)
	env, err := newDemoEnv(b.TempDir(), true)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(env.Close)
	a := newApp(env.Svc, options{theme: "light", width: testW, height: testH, demo: true, still: true})
	b.Cleanup(a.close)
	a.localAWS = nil
	tt := ui.NewTester(a.view, testW, testH)
	a.openBucket("acme-assets")
	for i := 0; !a.idle() || a.queue.len() > 0; i++ {
		if i > 5000 {
			b.Fatal("the demo bucket never loaded")
		}
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	mod := time.Date(2026, 3, 14, 9, 26, 0, 0, time.UTC)
	for i := range n {
		name := fmt.Sprintf("report-%06d.json", i)
		a.raw = append(a.raw, Entry{Key: name, Name: name, Size: int64(i) * 1337, Modified: mod.Add(time.Duration(i) * time.Minute), StorageClass: "STANDARD"})
	}
	a.rawGen++
	a.rebuildRows()
	tt.Frame()
	tt.Frame()
	return a, tt
}

// BenchmarkObjectTableFrame is one frame of a table of 2,000 objects: with
// nothing changed, with the pointer moving between two rows, and scrolled.
func BenchmarkObjectTableFrame(b *testing.B) {
	b.Run("idle", func(b *testing.B) {
		_, tt := benchTable(b, 2000)
		b.ReportAllocs()
		for b.Loop() {
			tt.Frame()
		}
	})
	b.Run("hover", func(b *testing.B) {
		a, tt := benchTable(b, 2000)
		var ys []float32
		for _, e := range a.rowsSig.Peek() {
			if r, ok := a.rowRects[e.Key]; ok && !e.Folder && len(ys) < 2 {
				ys = append(ys, r.Y+r.H/2)
			}
		}
		if len(ys) < 2 {
			b.Fatalf("no rows to hover: %d laid out", len(a.rowRects))
		}
		x := float32(a.lay.sidebarW + 200)
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			tt.MoveTo(ui.Point{X: x, Y: ys[i%2]})
			i++
		}
	})
	b.Run("scroll", func(b *testing.B) {
		a, tt := benchTable(b, 2000)
		x, y := float32(a.lay.sidebarW+200), float32(testH/2)
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			dy := float32(3 * tableRowH)
			if i%2 == 1 {
				dy = -dy
			}
			tt.Scroll(ui.Point{X: x, Y: y}, 0, dy)
			i++
		}
	})
}

// BenchmarkPanelToggle measures a round-trip toggle (open + close, or close +
// open) of the inspector and transfers panels over a 2,000-object table,
// reporting both allocations and newly created UI nodes.
func BenchmarkPanelToggle(b *testing.B) {
	b.Run("inspector", func(b *testing.B) {
		a, tt := benchTable(b, 2000)
		b.ReportAllocs()
		var made int64
		for b.Loop() {
			before := tt.Stats().Made
			a.toggleInspector()
			tt.Frame()
			a.toggleInspector()
			tt.Frame()
			made += int64(tt.Stats().Made - before)
		}
		b.ReportMetric(float64(made)/float64(b.N), "nodes/op")
	})
	b.Run("transfers", func(b *testing.B) {
		a, tt := benchTable(b, 2000)
		b.ReportAllocs()
		var made int64
		for b.Loop() {
			before := tt.Stats().Made
			a.toggleTransfers()
			tt.Frame()
			a.toggleTransfers()
			tt.Frame()
			made += int64(tt.Stats().Made - before)
		}
		b.ReportMetric(float64(made)/float64(b.N), "nodes/op")
	})
}

// ---- the object table's text --------------------------------------------------------------------

// A frame in which nothing changed formats no text of the table's rows (the
// sizes, types, dates, storage classes and the check boxes' labels): each row
// shown formats its texts once, the first frame it shows. The pointer moving
// over the rows and a click choosing one change none of them; new rows and
// another language make them again.
func TestFramesWithNothingChangedFormatNoRowText(t *testing.T) {
	h := newHarness(t, "light") // not parallel: it changes the language
	a := h.a
	h.tt.Frame()
	shown := a.vc.builds.rowText
	if n := len(a.texts.by); n == 0 || n > len(a.rowsSig.Peek()) {
		t.Fatalf("the table keeps the texts of %d rows of %d", n, len(a.rowsSig.Peek()))
	}
	for range 5 {
		h.tt.Frame()
	}
	for _, e := range a.rowsSig.Peek() {
		if r, ok := a.rowRects[e.Key]; ok {
			h.tt.MoveTo(ui.Point{X: r.X + 4, Y: r.Y + r.H/2})
		}
	}
	h.mustClick("manifest.json")
	if got := a.vc.builds.rowText; got != shown {
		t.Fatalf("frames over unchanged rows formatted %d row texts", got-shown)
	}
	// The texts kept are what the formatting functions say.
	for _, e := range a.rowsSig.Peek() {
		if txt, ok := a.texts.by[e.Key]; ok {
			want := rowText{label: locales.ObjectsSelectRow(e.Name), typ: typeLabel(e), mod: folderDash(&e, formatTime(e.Modified)), class: folderDash(&e, storageLabel(e.StorageClass))}
			if !e.Folder {
				want.size = humanBytes(e.Size)
			}
			if txt != want {
				t.Fatalf("%s: kept %+v, want %+v", e.Key, txt, want)
			}
		}
	}
	// Re-sorting the same visible keys reuses mounted rows without reformatting
	// row texts.
	firstBefore := a.rowsSig.Peek()[0].Key
	a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: true}})
	h.tt.Frame()
	if a.rowsSig.Peek()[0].Key == firstBefore && len(a.rowsSig.Peek()) > 1 {
		t.Logf("note: first row stayed %q after size sort", firstBefore)
	}
	if a.vc.builds.rowText != shown {
		t.Fatalf("re-sorting unchanged keys formatted %d row texts, want 0", a.vc.builds.rowText-shown)
	}
	// A newly added row formats its text once, then stays cached.
	a.raw = append(a.raw, Entry{Key: "fresh-row.txt", Name: "fresh-row.txt", Size: 42, Modified: time.Now(), StorageClass: "STANDARD"})
	a.rawGen++
	a.rebuildRows()
	h.tt.Frame()
	added := a.vc.builds.rowText
	if added == shown {
		t.Fatal("a new row did not format its text")
	}
	h.tt.Frame()
	if a.vc.builds.rowText != added {
		t.Fatal("the frame after adding a row formatted row texts again")
	}
	// Another language formats the rows in the new language: labels and class names are words.
	h.setLocale("zh-Hans")
	if a.vc.builds.rowText == added {
		t.Fatal("a new language kept the texts of the old one")
	}
	for key, txt := range a.texts.by {
		if i, ok := a.byKey[key]; ok && txt.label != locales.ObjectsSelectRow(a.rowsSig.Peek()[i].Name) {
			t.Fatalf("%s: label %q in the new language", key, txt.label)
		}
	}
}

// rowTexts syncs against rowsGen and locale on entry so an updated entry never
// serves stale cached strings even before a frame/effect flush runs.
func TestRowTextsSyncsWithoutEffectFlush(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	h.tt.Frame()

	idx := -1
	for i := range a.raw {
		if !a.raw[i].Folder {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("no file row in demo listing")
	}
	key := a.raw[idx].Key
	oldSize := a.raw[idx].Size
	newSize := oldSize + 4096
	if got := a.rowTexts(&a.raw[idx]).size; got != humanBytes(oldSize) {
		t.Fatalf("initial cached size = %q, want %q", got, humanBytes(oldSize))
	}

	// Update raw and rebuildRows without running any frame flush; rowTexts must
	// immediately invalidate the stale entry. The listing is a snapshot,
	// replaced rather than edited (setRows): the new one is a copy.
	raw := slices.Clone(a.raw)
	raw[idx].Size = newSize
	a.setRaw(raw, nil, true)
	a.rawGen++
	a.rebuildRows()
	rowIdx := a.byKey[key]
	if got := a.rowTexts(&a.rowsSig.Peek()[rowIdx]).size; got != humanBytes(newSize) {
		t.Fatalf("rowTexts after rebuildRows returned stale size %q, want %q", got, humanBytes(newSize))
	}
}

// TestSelVerSurvivesOwnerChurn: tearing down and making again the views that
// read the choice (the selection bar, the table's tiers, a language switch)
// does not move selGen nor make the chosen keys again: the memos over the
// choice belong to the app, and what reads them comes and goes.
func TestSelVerSurvivesOwnerChurn(t *testing.T) {
	h := newHarness(t, "light") // not parallel: switches locale
	a := h.a
	h.settle()

	// Toggle selection bar visibility (Show branch mount/unmount).
	a.selSet.Replace("README.txt", "manifest.json")
	h.settle()
	a.selSet.Clear()
	h.settle()
	a.selSet.Replace("README.txt")
	h.settle()
	if got := a.selectedKeys(); !slices.Equal(got, []string{"README.txt"}) {
		t.Fatalf("after the selection bar came and went the choice is %v", got)
	}

	// Resize across table column tiers (DynamicOn teardown/rebuild) without
	// changing selection: selGen does not advance and the keys are not made again.
	genBefore := a.selGen()
	built := a.vc.builds.keys
	h.resize(960, 600)
	h.resize(1440, 900)
	if got := a.selGen(); got != genBefore {
		t.Fatalf("selGen advanced across tier resize with unchanged selection: %d -> %d", genBefore, got)
	}

	// Language switch rebuilds the table DynamicOn branch too.
	h.setLocale("zh-Hans")
	h.setLocale("en")
	if got := a.selGen(); got != genBefore {
		t.Fatalf("selGen advanced across locale switch with unchanged selection: %d -> %d", genBefore, got)
	}
	if a.vc.builds.keys != built {
		t.Fatalf("the chosen keys were made %d times across the churn, want 0", a.vc.builds.keys-built)
	}
	assertCleanReactivity(t, h.tt)
}
