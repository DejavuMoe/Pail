package main

import (
	"fmt"
	"image/color"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// chosenKeys is the choice of the object table, sorted.
func (h *harness) chosenKeys() []string {
	keys := h.a.selectedKeys()
	slices.Sort(keys)
	return keys
}

func (h *harness) expectChosen(want ...string) {
	h.t.Helper()
	slices.Sort(want)
	if got := h.chosenKeys(); !slices.Equal(got, want) {
		h.t.Fatalf("chosen = %q, want %q", got, want)
	}
}

func TestSelectAllState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		chosen, n int
		want      checkState
	}{
		{0, 0, checkOff}, {0, 5, checkOff}, {1, 5, checkMixed}, {4, 5, checkMixed}, {5, 5, checkOn},
	} {
		if got := selectAllState(tc.chosen, tc.n); got != tc.want {
			t.Errorf("selectAllState(%d, %d) = %d, want %d", tc.chosen, tc.n, got, tc.want)
		}
	}
}

// A row's box adds the row to the choice or takes it out, leaving the others;
// a click elsewhere on a row still chooses it alone.
func TestRowCheckBoxTogglesOneRow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.mustClick("Select manifest.json")
	h.expectChosen("README.txt", "manifest.json")
	h.mustClick("Select tmp")
	h.expectChosen("tmp/", "README.txt", "manifest.json")
	h.mustClick("Select README.txt")
	h.expectChosen("tmp/", "manifest.json")
	h.mustClick("README.txt")
	h.expectChosen("README.txt")
	// The press on the box leaves the keyboard with the table.
	h.mustClick("Select manifest.json")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.settle()
	if got, want := len(h.chosenKeys()), len(h.a.rowsSig.Peek()); got != want {
		t.Fatalf("Ctrl+A after a box click chose %d of %d rows", got, want)
	}
}

// Shift-clicking a box chooses the rows from the one last clicked to it.
func TestShiftClickOnABoxExtends(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("assets")
	if err := h.clickWith(ui.Shift, "Select logs"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.expectChosen("assets/", "backups/", "logs/")
}

// The header box chooses every row shown, or none once all are; the rows the
// filter hides are not chosen.
func TestSelectAllBox(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	n := len(h.a.rowsSig.Peek())
	h.mustClick("Select all")
	if got := len(h.chosenKeys()); got != n {
		t.Fatalf("Select all chose %d of %d rows", got, n)
	}
	if st := selectAllState(h.a.selectedCount(), n); st != checkOn {
		t.Fatalf("header state = %d after Select all", st)
	}
	h.mustClick("Select all")
	h.expectChosen()

	// Some chosen: the header is mixed, and a click chooses all.
	h.mustClick("README.txt")
	if st := selectAllState(h.a.selectedCount(), n); st != checkMixed {
		t.Fatalf("header state = %d with one row chosen", st)
	}
	h.mustClick("Select all")
	if got := len(h.chosenKeys()); got != n {
		t.Fatalf("Select all from mixed chose %d of %d rows", got, n)
	}

	// Filtered: only the rows shown are chosen.
	h.mustClick("Select all")
	h.a.setSearch("json")
	h.a.rebuildRows()
	h.settle()
	h.mustClick("Select all")
	h.expectChosen("manifest.json")
	h.a.setSearch("")
	h.a.rebuildRows()
	h.settle()
	h.expectChosen("manifest.json")
}

// Esc in the table clears the choice, but not while a row is renamed.
func TestEscClearsTheChoice(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.mustClick("Select manifest.json")
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	h.expectChosen()

	h.mustClick("README.txt")
	h.tt.Key(0, ui.KeyF2)
	h.settle()
	if h.a.mg.ren.Peek().key == "" {
		t.Fatal("F2 did not start renaming")
	}
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	if h.a.mg.ren.Peek().key != "" {
		t.Fatal("Esc did not end renaming")
	}
	h.expectChosen("README.txt")
}

// The selection bar shows for two or more rows: their count, the size of the
// objects and the folders among them; Clear selection folds it away.
func TestSelectionBar(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.mustNotHave("1 item selected")
	if _, ok := h.tt.Find("Selection"); ok {
		t.Fatal("the selection bar shows for one row")
	}
	h.mustClick("Select manifest.json")
	h.mustHave("2 items selected")
	h.mustNotHave("includes")
	_, _, bytes := h.a.selectedInfo()
	h.mustHave(humanBytes(bytes))
	h.mustClick("Select tmp")
	h.mustHave("3 items selected", "includes 1 folder")
	// The toolbar has buttons of the same names; these two are the bar's own.
	for _, s := range []string{"Object actions", "Clear selection"} {
		if _, ok := h.tt.Find(s); !ok {
			t.Errorf("the selection bar has no %q", s)
		}
	}
	h.snapBoth("selection-bar")
	h.mustClick("Clear selection")
	h.expectChosen()
	h.mustNotHave("items selected")
}

// "⋯" in the selection bar opens the table's menu for the choice.
func TestSelectionBarMoreMenu(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.mustClick("Select manifest.json")
	h.mustClick("Object actions")
	if items := h.menu(); !slices.Contains(items, "Delete") || !slices.Contains(items, "Copy") {
		t.Fatalf("menu = %q", items)
	}
	h.closeMenu()
	h.expectChosen("README.txt", "manifest.json")
}

// At the smallest window the bar fits beside the inspector: Clear selection,
// its last button, ends inside it.
func TestSelectionBarAtMinSize(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	sz := auditSize{"960x600", 960, 600}
	h.resize(sz.w, sz.h)
	h.mustClick("README.txt")
	h.mustClick("Select manifest.json")
	bar, ok := h.tt.Find("Selection")
	if !ok {
		t.Fatal("no selection bar")
	}
	h.expectOnScreen("en", sz, "Select all", "Clear selection", "Object actions")
	for _, s := range []string{"Object actions", "Clear selection"} {
		if r, _ := h.tt.Find(s); r.X < bar.X || r.X+r.W > bar.X+bar.W {
			t.Errorf("%q at %+v is outside the bar %+v", s, r, bar)
		}
	}
	h.snapAudit(sz, "selection-bar")
}

// The middle of the row showing name, and the middle of its check box.
func (h *harness) rowMid(name string) (checkX, y float32) {
	h.t.Helper()
	h.tt.Frame()
	r, ok := h.tt.Find(name)
	if !ok {
		h.t.Fatalf("no row %q; have %q", name, h.tt.Texts())
	}
	return h.a.tblRect.X + checkColW/2, r.Y + r.H/2
}

// dragTo presses at (x0, y0), moves to (x1, y1) in a few steps and releases.
func (h *harness) dragTo(x0, y0, x1, y1 float32) {
	h.t.Helper()
	h.tt.MoveTo(ui.Point{X: x0, Y: y0})
	h.tt.Press(ui.Point{X: x0, Y: y0}, 0)
	for i := 1; i <= 4; i++ {
		f := float32(i) / 4
		h.tt.MoveTo(ui.Point{X: x0 + (x1-x0)*f, Y: y0 + (y1-y0)*f})
		h.tt.Frame()
	}
	h.tt.Release(ui.Point{X: x1, Y: y1})
	h.settle()
}

// A drag down the check box column adds the rows it passes to the choice.
func TestCheckColumnDragAdds(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	x, y0 := h.rowMid("assets")
	_, y1 := h.rowMid("logs")
	h.dragTo(x, y0, x, y1)
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")
	// Over rows already chosen it takes none out.
	_, y2 := h.rowMid("backups")
	h.dragTo(x, y2, x, y1)
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")
}

// A drag from the blank space below the rows draws a rectangle and chooses
// the rows it reaches, in place of the choice; with Ctrl/Cmd, besides it.
func TestBlankSpaceDragSelects(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("assets")
	_, last := h.rowMid("README.txt")
	_, tmp := h.rowMid("tmp")
	x := h.a.tblRect.X + h.a.tblRect.W/2
	blank := last + tableRowH*2
	h.tt.MoveTo(ui.Point{X: x, Y: blank})
	h.tt.Press(ui.Point{X: x, Y: blank}, 0)
	h.tt.MoveTo(ui.Point{X: x - 40, Y: (blank + tmp) / 2})
	h.tt.Frame()
	h.tt.MoveTo(ui.Point{X: x - 60, Y: tmp})
	h.tt.Frame()
	h.tt.Frame()
	if _, ok := h.a.dragSelRect(h.a.tblRect); !ok {
		t.Error("no selection rectangle while dragging from blank space")
	}
	h.snapBoth("drag-select-rectangle")
	h.tt.Release(ui.Point{X: x - 60, Y: tmp})
	h.settle()
	if _, ok := h.a.dragSelRect(h.a.tblRect); ok {
		t.Error("the rectangle stayed after the release")
	}
	h.expectChosen("tmp/", "website/", "manifest.json", "README.txt")

	// With Ctrl/Cmd held, dragging from blank space adds to the choice.
	h.mustClick("assets")
	h.tt.HoldModifiers(ui.Cmd)
	h.tt.Press(ui.Point{X: x, Y: blank}, ui.Cmd)
	h.tt.MoveTo(ui.Point{X: x, Y: last})
	h.tt.Release(ui.Point{X: x, Y: last})
	h.tt.HoldModifiers(0)
	h.settle()
	h.expectChosen("assets/", "README.txt")
}

// A press below the rows that does not move clears the choice, unless with
// Ctrl/Cmd; one that moves less than the slop is still a click.
func TestBlankSpaceClick(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.mustClick("Select manifest.json")
	_, last := h.rowMid("README.txt")
	x, blank := h.a.tblRect.X+h.a.tblRect.W/2, last+tableRowH*2
	h.clickAtWith(ui.Cmd, ui.Point{X: x, Y: blank})
	h.settle()
	h.expectChosen("README.txt", "manifest.json")
	h.dragTo(x, blank, x+2, blank+1)
	h.expectChosen()
}

// Esc gives up a drag: the choice goes back to what it was before the press.
func TestEscGivesUpADrag(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	x, y0 := h.rowMid("assets")
	_, y1 := h.rowMid("logs")
	h.tt.MoveTo(ui.Point{X: x, Y: y0})
	h.tt.Press(ui.Point{X: x, Y: y0}, 0)
	h.tt.MoveTo(ui.Point{X: x, Y: y1})
	h.tt.Frame()
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")
	h.tt.Key(0, ui.KeyEscape)
	h.settle()
	h.expectChosen("README.txt")
	h.tt.MoveTo(ui.Point{X: x, Y: y1 + tableRowH})
	h.tt.Release(ui.Point{X: x, Y: y1 + tableRowH})
	h.settle()
	h.expectChosen("README.txt")
}

// A press the system cancels commits nothing: no box toggles, no click in
// blank space clears the choice, and a drag gives back the choice it found.
func TestCanceledPressCommitsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	x, y := h.rowMid("assets")
	h.tt.MoveTo(ui.Point{X: x, Y: y})
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.CancelPress()
	h.settle()
	h.expectChosen("README.txt")

	_, last := h.rowMid("README.txt")
	x, blank := h.a.tblRect.X+h.a.tblRect.W/2, last+tableRowH*2
	h.tt.MoveTo(ui.Point{X: x, Y: blank})
	h.tt.Press(ui.Point{X: x, Y: blank}, 0)
	h.tt.CancelPress()
	h.settle()
	h.expectChosen("README.txt")

	x, y0 := h.rowMid("assets")
	_, y1 := h.rowMid("logs")
	h.tt.MoveTo(ui.Point{X: x, Y: y0})
	h.tt.Press(ui.Point{X: x, Y: y0}, 0)
	h.tt.MoveTo(ui.Point{X: x, Y: y1})
	h.tt.Frame()
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")
	h.tt.CancelPress()
	h.settle()
	h.expectChosen("README.txt")
}

// Held below the list, a drag scrolls it and goes on choosing the rows that
// come into view.
func TestDragSelectScrolls(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openPrefix("logs/access/")
	h.settle()
	if len(h.a.rowsSig.Peek()) < 1000 {
		t.Fatalf("logs/access/ lists %d rows", len(h.a.rowsSig.Peek()))
	}
	first := h.a.rowsSig.Peek()[0].Name
	x, y0 := h.rowMid(first)
	_, shown := h.a.rowsTable.Rows.Visible()
	below := h.a.tblRect.Y + h.a.tblRect.H + 20
	h.tt.MoveTo(ui.Point{X: x, Y: y0})
	h.tt.Press(ui.Point{X: x, Y: y0}, 0)
	h.tt.MoveTo(ui.Point{X: x, Y: below})
	h.tt.Frame()
	for range 40 {
		h.tt.Advance(50 * time.Millisecond)
		h.tt.Frame()
	}
	h.tt.Release(ui.Point{X: x, Y: below})
	h.settle()
	n := len(h.chosenKeys())
	if n <= shown+1 {
		t.Fatalf("the drag chose %d rows; %d were in view: it did not scroll", n, shown+1)
	}
	if !h.a.selSet.PeekHas(h.a.rowsSig.Peek()[0].Key) || !h.a.selSet.PeekHas(h.a.rowsSig.Peek()[n-1].Key) {
		t.Fatalf("the drag did not choose rows 0 to %d in a run", n-1)
	}
}

// With the chosen rows hidden by the folder filter, Delete, Copy and the rest
// looked enabled and did nothing.
func TestHiddenSelectionDisablesItsCommands(t *testing.T) {
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.a.setSearch("zzzz-no-match")
	h.a.rowsDirty = true
	h.settle()
	for _, id := range []string{"delete", "copy", "cut", "download"} {
		if h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s is enabled with every chosen row filtered out", id)
		}
	}
}

// ---- performance ------------------------------------------------------------

// benchApp lists n objects and selects all of them, as Ctrl+A does.
func benchApp(n int) *app {
	a := bareApp()
	a.selSet = ui.NewSet[string]()
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("folder/report-%08d.json", i)
		a.raw = append(a.raw, Entry{Key: name, Name: name, Size: int64(i)})
	}
	a.rebuildRows()
	for _, e := range a.rowsSig.Peek() {
		a.selSet.Add(e.Key)
	}
	return a
}

// selectedKeys runs about a dozen times in one frame (the Enabled funcs of the
// commands, the selection bar, the inspector), so what one call costs with many
// rows chosen is what every frame pays.
func BenchmarkSelectedKeys(b *testing.B) {
	for _, n := range []int{10, 1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := benchApp(n)
			b.ReportAllocs()
			for b.Loop() {
				if len(a.selectedKeys()) != n {
					b.Fatal("wrong selection")
				}
			}
		})
	}
}

// selectedCount is the cheaper question most callers ask.
func BenchmarkSelectedCount(b *testing.B) {
	a := benchApp(10000)
	b.ReportAllocs()
	for b.Loop() {
		if a.selectedCount() != 10000 {
			b.Fatal("wrong selection")
		}
	}
}

func TestSoleSelected(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := benchApp(5)
	if _, one := a.soleSelected(); one {
		t.Fatal("five chosen rows reported as one")
	}
	a.selSet.Clear()
	if _, one := a.soleSelected(); one {
		t.Fatal("no chosen row reported as one")
	}
	a.selSet.Add("folder/report-00000003.json")
	a.selSet.Add("gone-since-listing") // a key that is no longer listed does not count
	if k, one := a.soleSelected(); !one || k != "folder/report-00000003.json" {
		t.Fatalf("soleSelected = %q, %v", k, one)
	}
	if a.selectedCount() != 1 || len(a.selectedKeys()) != 1 {
		t.Fatal("count and keys disagree with soleSelected")
	}
}

// A selection signature tells selections apart, whatever their size.
func TestSelectionSigDistinguishes(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	for _, n := range []int{3, sigExactMax, sigExactMax + 1, 500} {
		a := benchApp(n + 2)
		a.selSet.Clear()
		for i := 0; i < n; i++ {
			a.selSet.Add(a.rowsSig.Peek()[i].Key)
		}
		base := a.selectionSig()
		if again := a.selectionSig(); again != base {
			t.Fatalf("n=%d: the signature is not stable", n)
		}
		a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: true}})
		a.rebuildRows()
		if a.selectionSig() != base {
			t.Fatalf("n=%d: the signature changed after sorting", n)
		}
		a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: false}})
		a.rebuildRows()
		a.selSet.Add(a.rowsSig.Peek()[n].Key)
		more := a.selectionSig()
		a.scopeSig.Set(Scope{Prefix: "another-folder/"})
		if a.selectionSig() == more {
			t.Fatalf("n=%d: the signature did not follow the scope", n)
		}
		a.scopeSig.Set(Scope{Prefix: ""})
		a.selSet.Delete(a.rowsSig.Peek()[n].Key)
		a.selSet.Delete(a.rowsSig.Peek()[0].Key)
		a.selSet.Add(a.rowsSig.Peek()[n+1].Key) // the same number of rows, one of them another
		swapped := a.selectionSig()
		if base == more || base == swapped || more == swapped {
			t.Fatalf("n=%d: signatures collide (%q)", n, fmt.Sprint(base == more, base == swapped, more == swapped))
		}
	}
}

// The shared selection summary follows every change: through selSet and a
// search that hides chosen rows.
func TestSelectionSummaryFollowsChanges(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	a := benchApp(6) // all six chosen; sizes are 0..5 (sum 15)
	check := func(when string, files int, bytes int64) {
		t.Helper()
		if f, n, b := a.selectedInfo(); f != 0 || n != files || b != bytes || a.selectedCount() != files {
			t.Fatalf("%s: info = %d folders, %d files, %d bytes, count %d; want %d files, %d bytes", when, f, n, b, a.selectedCount(), files, bytes)
		}
	}
	check("all", 6, 15)
	a.selSet.Delete(a.rowsSig.Peek()[5].Key)
	check("remove", 5, 10)
	a.selSet.Add(a.rowsSig.Peek()[5].Key)
	check("add", 6, 15)
	a.setSearch("0003")
	a.rebuildRows()
	check("search hides the rest", 1, 3)
	a.setSearch("")
	a.rebuildRows()
	check("search cleared", 6, 15)
	a.selSet.Delete(a.rowsSig.Peek()[0].Key)
	check("delete first", 5, 15)
	a.selSet.Clear()
	check("clear", 0, 0)
}

// One frame with every row chosen: the command states, the table, the
// inspector, the selection bar and the status bar each ask.
func BenchmarkSelectionFrameReads(b *testing.B) {
	for _, n := range []int{10000, 1000000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := benchApp(n)
			b.ReportAllocs()
			for b.Loop() {
				for range 3 {
					if a.selectedCount() != n {
						b.Fatal("wrong count")
					}
				}
				for range 3 {
					if _, files, _ := a.selectedInfo(); files != n {
						b.Fatal("wrong info")
					}
				}
			}
		})
	}
}

func BenchmarkSoleSelected(b *testing.B) {
	a := benchApp(10000)
	b.ReportAllocs()
	for b.Loop() {
		if _, one := a.soleSelected(); one {
			b.Fatal("many rows are chosen")
		}
	}
}

func BenchmarkSelectionSig(b *testing.B) {
	a := benchApp(10000)
	b.ReportAllocs()
	for b.Loop() {
		_ = a.selectionSig()
	}
}

// The chosen rows show ActiveFill, the neutral fill of every current row, with
// the keyboard focus in the table and once it is elsewhere (the search box
// here), in both themes (rowHover overrides MyGo's SurfacePressed for a chosen
// row without the focus): neither is a hue, and the checked boxes tell what is
// chosen.
func TestChosenRowsKeepFillWithoutTheFocus(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		h := newHarness(t, theme)
		h.mustClick("acme-assets")
		h.mustClick("manifest.json")
		h.tt.Key(ui.Shift, ui.KeyDown)
		h.settle()
		h.expectChosen("README.txt", "manifest.json")
		k := tokensFor(theme == "dark")
		fill := func() color.Color {
			r, ok := h.tt.Find("README.txt")
			if !ok {
				t.Fatalf("%s: no README.txt row", theme)
			}
			return px(h.tt.Image(), r.X+r.W/2, r.Y+r.H/2) // between its texts
		}
		if got := fill(); !near(got, k.ActiveFill, 3) {
			t.Errorf("%s: chosen row fill %v with the focus, want ActiveFill %v", theme, got, k.ActiveFill)
		}
		h.tt.Key(ui.Cmd, ui.KeyF) // the search box: Ctrl+F, ⌘F on macOS
		h.settle()
		if got := fill(); !near(got, k.ActiveFill, 3) {
			t.Errorf("%s: chosen row fill %v without the focus, want ActiveFill %v", theme, got, k.ActiveFill)
		}
		h.expectChosen("README.txt", "manifest.json")
	}
}

// Multi-column sort (Decision 5B): clicking a header sets the primary sort and
// Shift-clicking another adds a secondary tie-breaker while folders stay first.
func TestMultiColumnSort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	// Add two files with equal size so the secondary column breaks the tie.
	h.env.Srv.PutObject("acme-assets", "tie-a.txt", []byte("1234567890"), "", nil)
	h.env.Srv.PutObject("acme-assets", "tie-z.txt", []byte("0987654321"), "", nil)
	h.a.reload()
	h.settle()

	// Click Size (ascending), then Shift-click Name (ascending), then Shift-click
	// Name again (descending) to reverse the tie-breaker.
	h.mustClick("Size")
	if err := h.clickWith(ui.Shift, "Name"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	wantAsc := []ui.SortOrder{{Column: "size"}, {Column: "name"}}
	if got := h.a.sortBySig.Peek(); !slices.Equal(got, wantAsc) {
		t.Fatalf("sortBySig = %+v, want %+v", got, wantAsc)
	}
	if !h.a.rowsSig.Peek()[0].Folder {
		t.Fatalf("folders must stay first, got %q", h.a.rowsSig.Peek()[0].Key)
	}
	if h.a.byKey["tie-a.txt"] >= h.a.byKey["tie-z.txt"] {
		t.Fatalf("ascending secondary name sort: tie-a at %d, tie-z at %d", h.a.byKey["tie-a.txt"], h.a.byKey["tie-z.txt"])
	}

	if err := h.clickWith(ui.Shift, "Name"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	wantDesc := []ui.SortOrder{{Column: "size"}, {Column: "name", Descending: true}}
	if got := h.a.sortBySig.Peek(); !slices.Equal(got, wantDesc) {
		t.Fatalf("sortBySig = %+v, want %+v", got, wantDesc)
	}
	if h.a.byKey["tie-z.txt"] >= h.a.byKey["tie-a.txt"] {
		t.Fatalf("descending secondary name sort: tie-z at %d, tie-a at %d", h.a.byKey["tie-z.txt"], h.a.byKey["tie-a.txt"])
	}
}

// Column layout persistence (Decision 5B): changes to tableLayoutSig persist
// to Settings.TableColumns and are restored when a new app opens.
func TestTableColumnLayoutPersistence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	want := ui.TableLayout{
		Order:  []string{"check", "name", "modified", "size", "type", "class"},
		Widths: map[string]float32{"size": 120, "modified": 180},
	}
	h.a.tableLayoutSig.Set(want)
	h.settle()
	h.waitFor("tableColumns saved", func() bool {
		tc := h.env.Svc.Settings().TableColumns
		return slices.Equal(tc.Order, want.Order) && maps.Equal(tc.Widths, want.Widths)
	})
	a2 := newApp(h.env.Svc, options{theme: "light", width: testW, height: testH, demo: true, still: true})
	t.Cleanup(a2.close)
	got := a2.tableLayoutSig.Peek()
	if !got.Equal(want) {
		t.Fatalf("restored tableLayoutSig = %+v, want %+v", got, want)
	}
}

// Reordering columns in narrow tier 2 merges only the visible columns into
// their previous slots in the full order, keeping hidden columns (class, type)
// at their custom positions and preserving their saved widths.
func TestNarrowReorderPreservesHiddenColumns(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.setInspectorOpen(true)
	h.resize(1440, 900)
	if h.a.lay.colTier != 0 {
		t.Fatalf("colTier at 1440 = %d, want 0", h.a.lay.colTier)
	}

	// Custom wide order placing hidden columns ("class", "type") between visible ones.
	custom := ui.TableLayout{
		Order:  []string{"check", "name", "class", "size", "type", "modified"},
		Widths: map[string]float32{"size": 130, "type": 150, "modified": 170, "class": 160},
	}
	h.a.tableLayoutSig.Set(custom)
	h.settle()

	// Shrink to narrow tier 2 (hides "type" and "class").
	h.resize(960, 600)
	if h.a.lay.colTier != 2 {
		t.Fatalf("colTier at 960 = %d, want 2", h.a.lay.colTier)
	}

	// Perform a real header drag reorder in tier 2: drag "Size" past "Modified".
	sizeHdr, ok := h.tt.Find("Size")
	if !ok {
		t.Fatal("Size header not found in tier 2")
	}
	modHdr, ok := h.tt.Find("Modified")
	if !ok {
		t.Fatal("Modified header not found in tier 2")
	}
	if sizeHdr.X >= modHdr.X {
		t.Fatalf("before narrow drag: Size at %.1f, Modified at %.1f (want Size left of Modified)", sizeHdr.X, modHdr.X)
	}
	y := sizeHdr.Y + sizeHdr.H/2
	h.dragTo(sizeHdr.X+sizeHdr.W/2, y, modHdr.X+modHdr.W-4, y)

	// Hidden columns "class" (slot 2) and "type" (slot 4) must keep their custom
	// positions and saved widths, while "size" and "modified" swap.
	wantOrder := []string{"check", "name", "class", "modified", "type", "size"}
	got := h.a.tableLayoutSig.Peek()
	if !slices.Equal(got.Order, wantOrder) {
		t.Fatalf("after narrow reorder: full Order = %v, want %v", got.Order, wantOrder)
	}
	if !maps.Equal(got.Widths, custom.Widths) {
		t.Fatalf("after narrow reorder: full Widths = %v, want %v", got.Widths, custom.Widths)
	}

	// Widen back to tier 0 and verify headers render in the merged order.
	h.resize(1440, 900)
	if h.a.lay.colTier != 0 {
		t.Fatalf("colTier after widening = %d, want 0", h.a.lay.colTier)
	}
	titles := []string{"Name", "Storage class", "Modified", "Type", "Size"}
	prevX := float32(-1)
	for _, title := range titles {
		r, ok := h.tt.Find(title)
		if !ok {
			t.Fatalf("wide header %q not found", title)
		}
		if r.X <= prevX {
			t.Fatalf("wide header %q at x=%.1f is not right of previous (%.1f)", title, r.X, prevX)
		}
		prevX = r.X
	}
	assertCleanReactivity(t, h.tt)
}

// Narrow tier 2 uses an independent width budget so oversized saved wide widths
// never overflow the 960px viewport, while preserving saved wide widths intact;
// the checkbox column is both Fixed and Frozen.
func TestNarrowTierIgnoresWideWidthsAndFreezesCheck(t *testing.T) {
	t.Parallel()
	cols := objectColumns()
	if cols[0].ID != "check" || !cols[0].Fixed || !cols[0].Frozen {
		t.Fatalf("check column = %+v, want Fixed and Frozen", cols[0])
	}

	h := newHarness(t, "light")
	h.a.setInspectorOpen(true)
	h.resize(1440, 900)

	wide := ui.TableLayout{
		Widths: map[string]float32{"name": 380, "size": 240, "type": 200, "modified": 260, "class": 220},
	}
	h.a.tableLayoutSig.Set(wide)
	h.settle()

	// Shrink to 960x600 (tier 2): wide saved widths must not overflow the table.
	h.resize(960, 600)
	if h.a.lay.colTier != 2 {
		t.Fatalf("colTier at 960 = %d, want 2", h.a.lay.colTier)
	}
	var date string
	for i := range h.a.rowsSig.Peek() {
		if !h.a.rowsSig.Peek()[i].Folder && !h.a.rowsSig.Peek()[i].Modified.IsZero() {
			date = formatTime(h.a.rowsSig.Peek()[i].Modified)
			break
		}
	}
	if date == "" {
		t.Fatal("no file with a date in the table")
	}
	r, ok := h.tt.Find(date)
	if !ok {
		t.Fatalf("date %q not shown in tier 2", date)
	}
	tbl := h.a.tblRect
	if gap := tbl.X + tbl.W - (r.X + r.W); gap < scrollGutter {
		t.Fatalf("narrow tier overflowed with wide saved widths: date ends %.1f short of table end (want >= %d)", gap, scrollGutter)
	}
	if !maps.Equal(h.a.tableLayoutSig.Peek().Widths, wide.Widths) {
		t.Fatalf("tier 2 mutated saved wide widths: got %v, want %v", h.a.tableLayoutSig.Peek().Widths, wide.Widths)
	}

	// Widening back restores the saved wide widths.
	h.resize(1440, 900)
	if !maps.Equal(h.a.tableLayoutSig.Peek().Widths, wide.Widths) {
		t.Fatalf("wide widths lost after returning to tier 0: got %v, want %v", h.a.tableLayoutSig.Peek().Widths, wide.Widths)
	}
	sizeHdr, ok := h.tt.Find("Size")
	if !ok {
		t.Fatal("Size header not found after widening")
	}
	if sizeHdr.W < 200 {
		t.Fatalf("Size header width = %.1f after widening back, want saved wide width (~240)", sizeHdr.W)
	}
	assertCleanReactivity(t, h.tt)
}

// Reordering or updating the listing mid-drag cancels an active marquee or
// checkbox auto-scroll drag cleanly so unrelated keys are never selected.
func TestMarqueeDragCancelsOnListingReorder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	_, last := h.rowMid("README.txt")
	_, tmp := h.rowMid("tmp")
	_, assets := h.rowMid("assets")
	x := h.a.tblRect.X + h.a.tblRect.W/2
	blank := last + tableRowH*2

	// Start marquee drag from blank space and select up to "tmp".
	h.tt.MoveTo(ui.Point{X: x, Y: blank})
	h.tt.Press(ui.Point{X: x, Y: blank}, 0)
	h.tt.MoveTo(ui.Point{X: x - 40, Y: tmp})
	h.tt.Frame()
	if !h.a.drag.on {
		t.Fatal("marquee drag did not start")
	}
	h.expectChosen("tmp/", "website/", "manifest.json", "README.txt")

	// Listing reorders mid-drag.
	h.a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: true}})
	h.a.rebuildRows()
	h.tt.Frame()
	if _, ok := h.a.dragSelRect(h.a.tblRect); ok {
		t.Fatal("marquee rectangle still shown after listing reorder")
	}

	// Further pointer movement cancels the drag and restores pre-drag base.
	h.tt.MoveTo(ui.Point{X: x - 40, Y: assets})
	h.tt.Frame()
	if h.a.drag.on {
		t.Fatal("marquee drag stayed active after listing reorder")
	}
	h.expectChosen("README.txt")
	h.tt.Release(ui.Point{X: x - 40, Y: assets})
	h.settle()
	h.expectChosen("README.txt")

	// Auto-scroll timer also cancels cleanly when rowsGen advances mid-drag.
	h.a.sortBySig.Set([]ui.SortOrder{{Column: "name"}})
	h.a.openPrefix("logs/access/")
	h.settle()
	if len(h.a.rowsSig.Peek()) < 50 {
		t.Fatalf("logs/access/ lists only %d rows", len(h.a.rowsSig.Peek()))
	}
	baseKey := h.a.rowsSig.Peek()[0].Key
	h.a.setSingle(baseKey)
	h.settle()
	cx, y1 := h.rowMid(h.a.rowsSig.Peek()[1].Name)
	below := h.a.tblRect.Y + h.a.tblRect.H + 20
	h.tt.MoveTo(ui.Point{X: cx, Y: y1})
	h.tt.Press(ui.Point{X: cx, Y: y1}, 0)
	h.tt.MoveTo(ui.Point{X: cx, Y: below})
	h.tt.Frame()
	if !h.a.drag.on {
		t.Fatal("auto-scroll checkbox drag did not start")
	}
	h.a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: true}})
	h.a.rebuildRows()
	h.tt.Advance(50 * time.Millisecond)
	h.tt.Frame()
	if h.a.drag.on {
		t.Fatal("auto-scroll drag did not cancel on listing reorder")
	}
	h.tt.Release(ui.Point{X: cx, Y: below})
	h.settle()
	h.expectChosen(baseKey)
}

// The object table header is 32px (MyGo 1.0's fixed header height), while data
// rows remain 30px; selectAllBox and bodyTop match the 32px header + 1px line.
func TestObjectTableHeaderAlignment(t *testing.T) {
	t.Parallel()
	if tableHeaderH != 32 || tableRowH != 30 || tableBodyTop != 33 {
		t.Fatalf("metrics = header %v, row %v, bodyTop %v; want 32, 30, 33", tableHeaderH, tableRowH, tableBodyTop)
	}
	h := newHarness(t, "light")
	h.settle()
	sa, ok := h.tt.Find("Select all")
	if !ok {
		t.Fatal("Select all box not found")
	}
	if sa.H != tableHeaderH {
		t.Fatalf("Select all height = %.1f, want %d", sa.H, tableHeaderH)
	}
	if bt := h.a.bodyTop(); bt != tableBodyTop {
		t.Fatalf("bodyTop() = %.1f, want %d", bt, tableBodyTop)
	}
}

// The click a box's release arms to skip does not outlive that release: a
// drag that ends over another box, or a press the system cancels, leaves
// nothing armed, so the next click of a box by the keyboard or assistive
// technology toggles it; a click in place toggles once and spends what it armed.
func TestCheckBoxSkipClickDoesNotOutliveItsRelease(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	x, y0 := h.rowMid("assets")
	_, y1 := h.rowMid("logs")
	h.dragTo(x, y0, x, y1) // let go over another box: MyGo clicks none
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")
	if h.a.drag.skipClick != "" {
		t.Fatalf("a drag left the click of %q armed", h.a.drag.skipClick)
	}

	_, y2 := h.rowMid("tmp")
	h.tt.MoveTo(ui.Point{X: x, Y: y2})
	h.tt.Press(ui.Point{X: x, Y: y2}, 0)
	h.tt.CancelPress()
	h.settle()
	if h.a.drag.on || h.a.drag.skipClick != "" {
		t.Fatalf("a canceled press: drag on %v, armed %q", h.a.drag.on, h.a.drag.skipClick)
	}
	h.expectChosen("README.txt", "assets/", "backups/", "logs/")

	h.a.checkBoxClicked("assets/", 0) // what assistive technology clicks
	h.settle()
	h.expectChosen("README.txt", "backups/", "logs/")

	h.mustClick("Select tmp")
	h.expectChosen("README.txt", "backups/", "logs/", "tmp/")
	if h.a.drag.skipClick != "" {
		t.Fatalf("a click in place left %q armed", h.a.drag.skipClick)
	}
}
