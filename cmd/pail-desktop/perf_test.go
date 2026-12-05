package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"runtime"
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
// values derived from them again; a click mygo's table handles does.
func TestFramesReuseWhatIsDerivedFromTheSelection(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if stampField < 0 {
		t.Fatal("mygo's Selection has no stamp to read any more: every frame would recompute")
	}
	h.a.selectAll()
	h.tt.Frame()
	h.tt.Frame()
	b := h.a.vc.builds
	for range 5 {
		h.tt.Frame()
	}
	if got := h.a.vc.builds; got != b {
		t.Fatalf("five frames with nothing changed built %+v, want %+v", got, b)
	}
	// mygo's table changes the choice on a click, past the counters of ours.
	h.mustClick("manifest.json")
	h.tt.Frame()
	if keys := h.a.selectedKeys(); len(keys) != 1 || keys[0] != "manifest.json" {
		t.Fatalf("selection after the click: %v", keys)
	}
	if got := h.a.vc.builds; got.keys == b.keys || got.selSum == b.selSum {
		t.Fatalf("a click did not invalidate what is derived from the choice: %+v then %+v", b, got)
	}
	b = h.a.vc.builds
	for range 3 {
		h.tt.Frame()
	}
	if got := h.a.vc.builds; got != b {
		t.Fatalf("frames after the click built %+v, want %+v", got, b)
	}
}

func TestSelectionStampSeesEveryChangeOfMygo(t *testing.T) {
	t.Parallel()
	var s selection
	s.touch()
	gen := s.gen
	s.sync()
	if s.gen != gen {
		t.Fatal("a sync with nothing changed counts as a change")
	}
	// In this order: removing "a" changes nothing unless it was added first.
	for _, c := range []struct {
		name string
		f    func()
	}{
		{"add", func() { s.Selection.Add("a") }},
		{"remove", func() { s.Selection.Remove("a") }},
		{"clear", func() { s.Selection.Add("b"); s.sync(); s.Selection.Clear() }},
	} {
		before := s.gen
		c.f()
		s.sync()
		if s.gen == before {
			t.Errorf("%s through mygo's own methods went unnoticed", c.name)
		}
	}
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
	// The listing changing is what makes them again.
	a.raw = append(a.raw, Entry{Key: "zzz/", Name: "zzz", Folder: true})
	a.rawGen++
	if f, _, _ := a.folderSummary(); f != 7 {
		t.Fatalf("%d folders after one was added, want 7", f)
	}
	// Sizing a folder changes the answer of canSizeShown without the rows moving.
	a.rebuildRows()
	if !canSizeShown(a) {
		t.Fatal("folders are shown and none is being sized")
	}
	for _, e := range a.rows {
		if e.Folder {
			s := a.scope
			s.Prefix = e.Key
			a.sizes.by = map[string]*folderSize{}
			for _, e2 := range a.rows {
				if e2.Folder {
					s.Prefix = e2.Key
					a.sizes.by[sizeKey(s.AccountID, s.Bucket, e2.Key)] = &folderSize{scope: s, state: sizeRunning}
				}
			}
			a.sizeGen++
			break
		}
	}
	if canSizeShown(a) {
		t.Fatal("every shown folder is being sized, nothing is left to ask for")
	}
}

func TestFilterDoesNotSortAgain(t *testing.T) {
	t.Parallel()
	a := benchApp(2000)
	a.vc.builds.sorted = 0
	for _, q := range []string{"0001", "0001 ", "report-0000012", "", "REPORT-00000"} {
		a.search = q
		a.rebuildRows()
	}
	if got := a.vc.builds.sorted; got != 0 {
		t.Fatalf("filtering sorted the listing %d times", got)
	}
	a.search = "report-0000019"
	a.rebuildRows()
	if len(a.rows) != 10 || a.rows[0].Name != "folder/report-00000190.json" {
		t.Fatalf("filtered rows %d, first %q", len(a.rows), a.rows[0].Name)
	}
	a.sort = ui.SortOrder{Column: "size", Descending: true}
	a.rebuildRows()
	if a.vc.builds.sorted != 1 || a.rows[0].Name != "folder/report-00000199.json" {
		t.Fatalf("a new sort order: %d sorts, first %q", a.vc.builds.sorted, a.rows[0].Name)
	}
	a.search = ""
	a.raw = append(a.raw, Entry{Key: "x", Name: "report-new", Size: 1 << 40})
	a.rawGen++
	a.rebuildRows()
	if a.vc.builds.sorted != 2 || a.rows[0].Name != "report-new" {
		t.Fatalf("a new listing: %d sorts, first %q", a.vc.builds.sorted, a.rows[0].Name)
	}
}

func TestFolderSizesArriveInBatches(t *testing.T) {
	t.Parallel()
	a := benchApp(10)
	a.sort = ui.SortOrder{Column: "size"}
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

func TestClipboardLookupBuildsItsSetOnce(t *testing.T) {
	t.Parallel()
	a := benchApp(500)
	a.mg.clip = clipData{loc: a.scope, cut: true, keys: []string{a.rows[3].Key, a.rows[4].Key}}
	got := 0
	for range 4 {
		for _, e := range a.rows {
			if a.isCutRow(e.Key) {
				got++
			}
		}
	}
	if got != 8 || a.vc.builds.clip != 1 {
		t.Fatalf("%d cut rows over four passes (want 8), set built %d times (want 1)", got, a.vc.builds.clip)
	}
	a.mg.clip = clipData{loc: a.scope, cut: true, keys: []string{a.rows[7].Key}}
	if !a.isCutRow(a.rows[7].Key) || a.isCutRow(a.rows[3].Key) || a.vc.builds.clip != 2 {
		t.Fatal("a new clipboard did not replace the set")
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

// ---- preview ----------------------------------------------------------------------------------------

// pngHeader is just enough PNG for image.DecodeConfig: the signature and an
// IHDR of the given size, no pixels.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8 bits, RGBA
	_ = binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func TestPreviewRefusesPicturesWithTooManyPixels(t *testing.T) {
	t.Parallel()
	res := renderPreview("image", "big.png", "image/png", false, pngHeader(9000, 9000), false, maxImagePreview)
	if !res.huge || res.img != nil || res.bad {
		t.Fatalf("an 81-megapixel picture: %+v", res)
	}
	// Within the budget it goes on to the decoder (which rejects this stub).
	res = renderPreview("image", "ok.png", "image/png", false, pngHeader(4000, 4000), false, maxImagePreview)
	if res.huge || !res.bad {
		t.Fatalf("a 16-megapixel header: %+v", res)
	}
}

// A picture of more than scaleImagePixels is kept at scaleImageSide on its
// longer side; the panel still states its own size.
func TestPreviewScalesDownLargePictures(t *testing.T) {
	t.Parallel()
	res := renderPreview("image", "photo.jpg", "image/jpeg", false, benchPhoto(t, 5000, 4000), false, maxImagePreview)
	if res.img == nil || res.w != 5000 || res.h != 4000 {
		t.Fatalf("a 20-megapixel photo: %+v", res)
	}
	if w, h := res.img.Size(); w != scaleImageSide || h != 4000*scaleImageSide/5000 {
		t.Fatalf("kept at %d×%d, want %d wide", w, h, scaleImageSide)
	}
	// Within the budget a picture keeps its pixels.
	res = renderPreview("image", "small.jpg", "image/jpeg", false, benchPhoto(t, 1200, 800), false, maxImagePreview)
	if w, h := res.img.Size(); w != 1200 || h != 800 || res.w != 1200 || res.h != 800 {
		t.Fatalf("a small photo: %dx%d, stated %dx%d", w, h, res.w, res.h)
	}
	// A photo its camera turned shows upright: so does its size.
	turned := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 30, 40)))
	if w, h := uprightSize(4000, 3000, turned); w != 3000 || h != 4000 {
		t.Fatalf("a turned photo states %dx%d", w, h)
	}
	if w, h := uprightSize(3000, 4000, turned); w != 3000 || h != 4000 {
		t.Fatalf("an upright photo states %dx%d", w, h)
	}
}

func TestPreviewResultIsMadeOffTheUIThread(t *testing.T) {
	t.Parallel()
	res := renderPreview("json", "a.json", "application/json", false, []byte(`{"a":[1,2,3]}`), false, previewLimit)
	if res.ed == nil || res.body.kind != "json" || res.body.text == `{"a":[1,2,3]}` {
		t.Fatalf("json preview: %+v", res.body)
	}
	res = renderPreview("csv", "a.csv", "text/csv", false, []byte("a,b\n1,2\n"), false, previewLimit)
	if res.ed != nil || len(res.body.rows) != 2 || len(res.colW) != 2 {
		t.Fatalf("csv preview: %+v", res)
	}
}

// ---- frames and pictures (benchmarks) ------------------------------------------------------------

// benchTable is the app over the demo account with n more objects in the open
// folder and its table drawn, for the frame benchmarks: what a frame costs is
// read from its allocations, the headless renderer drawing it all the same.
func benchTable(b *testing.B, n int) (*app, *ui.Tester) {
	b.Helper()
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
	for i := 0; !a.idle() || len(a.pending) > 0; i++ {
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
	a.rowsDirty = true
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
		for _, e := range a.rows {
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
			tt.Move(x, ys[i%2])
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
			tt.Scroll(x, y, 0, dy)
			i++
		}
	})
}

// benchPhoto is a JPEG of w×h pixels, a smooth picture as a camera's.
func benchPhoto(b testing.TB, w, h int) []byte {
	b.Helper()
	img := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for y := range h {
		for x := range w {
			img.Y[y*img.YStride+x] = uint8((x/7 + y/5) & 0xff)
		}
	}
	for y := range h / 2 {
		for x := range w / 2 {
			img.Cb[y*img.CStride+x], img.Cr[y*img.CStride+x] = uint8(x*255/(w/2)), uint8(y*255/(h/2))
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 70}); err != nil {
		b.Fatal(err)
	}
	if out.Len() > maxImagePreview {
		b.Fatalf("the picture is %d bytes, over the preview's %d", out.Len(), maxImagePreview)
	}
	return out.Bytes()
}

// BenchmarkPreviewLargeImage decodes a 24-megapixel photo for the Preview
// tab. retained-MB is the heap the result keeps once collected: what the
// inspector holds for as long as it shows the picture.
func BenchmarkPreviewLargeImage(b *testing.B) {
	data := benchPhoto(b, 6000, 4000)
	var res previewResult
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res = renderPreview("image", "photo.jpg", "image/jpeg", false, data, false, maxImagePreview)
		if res.img == nil {
			b.Fatalf("the photo did not decode: %+v", res)
		}
	}
	b.StopTimer()
	var before, after runtime.MemStats
	res = previewResult{}
	runtime.GC()
	runtime.ReadMemStats(&before)
	res = renderPreview("image", "photo.jpg", "image/jpeg", false, data, false, maxImagePreview)
	runtime.GC()
	runtime.ReadMemStats(&after)
	b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/(1<<20), "retained-MB")
	runtime.KeepAlive(res)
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
	if n := len(a.vc.texts); n == 0 || n > len(a.rows) {
		t.Fatalf("the table keeps the texts of %d rows of %d", n, len(a.rows))
	}
	for range 5 {
		h.tt.Frame()
	}
	for _, e := range a.rows {
		if r, ok := a.rowRects[e.Key]; ok {
			h.tt.Move(r.X+4, r.Y+r.H/2)
		}
	}
	h.mustClick("manifest.json")
	if got := a.vc.builds.rowText; got != shown {
		t.Fatalf("frames over unchanged rows formatted %d row texts", got-shown)
	}
	// The texts kept are what the formatting functions say.
	for _, e := range a.rows {
		if txt, ok := a.vc.texts[e.Key]; ok {
			want := rowText{label: locales.ObjectsSelectRow(e.Name), typ: typeLabel(e), mod: folderDash(&e, formatTime(e.Modified)), class: folderDash(&e, storageLabel(e.StorageClass))}
			if !e.Folder {
				want.size = humanBytes(e.Size)
			}
			if txt != want {
				t.Fatalf("%s: kept %+v, want %+v", e.Key, txt, want)
			}
		}
	}
	// New rows format their texts again, once.
	a.sort = ui.SortOrder{Column: "size", Descending: true}
	h.tt.Frame()
	h.tt.Frame()
	resorted := a.vc.builds.rowText
	if resorted == shown {
		t.Fatal("a new sort kept the texts of the rows before it")
	}
	h.tt.Frame()
	if a.vc.builds.rowText != resorted {
		t.Fatal("the frame after the sort formatted the rows again")
	}
	// So does another language: the labels and the class names are words.
	h.setLocale("zh-Hans")
	if a.vc.builds.rowText == resorted {
		t.Fatal("a new language kept the texts of the old one")
	}
	for key, txt := range a.vc.texts {
		if i, ok := a.byKey[key]; ok && txt.label != locales.ObjectsSelectRow(a.rows[i].Name) {
			t.Fatalf("%s: label %q in the new language", key, txt.label)
		}
	}
}
