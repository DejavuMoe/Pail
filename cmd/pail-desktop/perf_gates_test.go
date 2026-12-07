package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

// The perf gates of the object browser: what a turn may make and run when
// nothing it shows changed. They count nodes made (Tester.Stats) and the
// app's own counters, never time.

// TestOneListingPublicationPerChangedDrain: a dirty batch whose rows changed
// is published once (the drain does not publish again after rebuildRows), and
// a batch that brings the same rows in fresh memory is not published at all.
func TestOneListingPublicationPerChangedDrain(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	var published, bumps int
	ui.Effect(func() {
		a.rowsSig.Get()
		published++
	})
	ui.Effect(func() {
		a.listingRev.Get()
		bumps++
	})
	published, bumps = 0, 0

	// The same listing, every entry in fresh memory.
	shown, gen := a.rows, a.rowsGen
	a.setRaw(slices.Clone(a.raw), nil, true)
	a.rawGen++
	a.rowsDirty = true
	a.drain()
	if published != 0 || bumps != 0 {
		t.Fatalf("an identical listing was published %d times (listingRev moved %d), want 0", published, bumps)
	}
	if a.rowsGen != gen || !sameSlice(a.rows, shown) {
		t.Fatalf("an identical listing replaced the rows (rowsGen %d -> %d)", gen, a.rowsGen)
	}

	// One changed row: one publication.
	raw := slices.Clone(a.raw)
	i := slices.IndexFunc(raw, func(e Entry) bool { return !e.Folder })
	raw[i].Size += 4096
	a.setRaw(raw, nil, true)
	a.rawGen++
	a.rowsDirty = true
	a.drain()
	if published != 1 || bumps != 1 {
		t.Fatalf("a changed listing was published %d times (listingRev moved %d), want 1", published, bumps)
	}
	if got := a.rows[a.byKey[raw[i].Key]].Size; got != raw[i].Size {
		t.Fatalf("the changed row shows size %d, want %d", got, raw[i].Size)
	}
}

// heldAnswers holds the server's answers to the requests match picks until
// release: the app shows its loading state for as long as the test wants.
type heldAnswers struct {
	mu      sync.Mutex
	gate    chan struct{}
	matched atomic.Int32
}

func holdAnswers(srv *s3test.Server, match func(r *http.Request) bool) *heldAnswers {
	hr := &heldAnswers{}
	srv.Inject(func(r *http.Request) *s3test.Fault {
		if !match(r) {
			return nil
		}
		hr.mu.Lock()
		gate := hr.gate
		hr.mu.Unlock()
		hr.matched.Add(1)
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
			}
		}
		return nil
	})
	return hr
}

// hold makes the matched requests wait; release lets them answer.
func (hr *heldAnswers) hold() {
	hr.mu.Lock()
	hr.gate = make(chan struct{})
	hr.mu.Unlock()
}

func (hr *heldAnswers) release() {
	hr.mu.Lock()
	if hr.gate != nil {
		close(hr.gate)
		hr.gate = nil
	}
	hr.mu.Unlock()
}

func isListObjects(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2")
}

func isListBuckets(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Trim(r.URL.Path, "/") == ""
}

// TestPerfEqualListingAndNavRefresh: reloading a folder and the bucket list
// that come back as they were makes no node, from the trigger, through the
// loading state held across frames, to the answer; the choice, the scroll
// position and the row texts stay. A changed row and a new bucket do show.
func TestPerfEqualListingAndNavRefresh(t *testing.T) {
	t.Parallel()
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	for i := range 120 {
		env.Srv.PutObject("acme-assets", fmt.Sprintf("bulk-%03d.log", i), []byte(strings.Repeat("x", i+1)), "text/plain", nil)
	}
	h := attach(t, env, "light")
	a := h.a
	a.openBucket("acme-assets")
	h.settle()

	const chosen = "bulk-040.log"
	a.setSingle(chosen)
	h.settle()
	tb := a.rowsTable
	if tb == nil {
		t.Fatal("no object table")
	}
	r := tb.Rows.Bounds()
	h.tt.Scroll(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 0, 600)
	h.settle()
	probeY := r.Y + tableRowH*2.5
	anchor := a.rowKeyAtWindowY(probeY)
	if anchor == "" || anchor == a.rows[2].Key {
		t.Fatalf("the table did not scroll: row %q under the probe", anchor)
	}

	held := holdAnswers(env.Srv, func(r *http.Request) bool { return isListObjects(r) || isListBuckets(r) })
	refresh := func(what string, trigger func()) {
		t.Helper()
		// Once unmeasured, so that what shows only after a first refresh (the
		// time the last one took) is there.
		trigger()
		h.settle()
		texts := a.vc.builds.rowText
		before := held.matched.Load()
		stats := h.tt.Stats()
		held.hold()
		trigger()
		for range 3 {
			h.turn()
		}
		held.release()
		h.settle()
		after := h.tt.Stats()
		if held.matched.Load() == before {
			t.Fatalf("%s: no request was made", what)
		}
		if made := after.Made - stats.Made; made != 0 {
			t.Errorf("%s of what came back as it was made %d nodes, want 0", what, made)
		}
		if got := a.selectedKeys(); !slices.Equal(got, []string{chosen}) {
			t.Errorf("%s: the choice is %v, want [%s]", what, got, chosen)
		}
		if got := a.rowKeyAtWindowY(probeY); got != anchor {
			t.Errorf("%s: row %q under the probe, want %q (the scroll moved)", what, got, anchor)
		}
		if got := a.vc.builds.rowText; got != texts {
			t.Errorf("%s formatted %d row texts, want 0", what, got-texts)
		}
	}
	refresh("reload", a.reload)
	refresh("loadBuckets", func() { a.loadBuckets(false) })

	// The control: a changed row and a new bucket show.
	env.Srv.PutObject("acme-assets", chosen, []byte(strings.Repeat("y", 5000)), "text/plain", nil)
	env.Srv.CreateBucket("acme-zz-new", false)
	a.reload()
	a.loadBuckets(false)
	h.settle()
	if e := a.rows[a.byKey[chosen]]; e.Size != 5000 {
		t.Errorf("the changed row shows size %d, want 5000", e.Size)
	}
	if !slices.ContainsFunc(a.bucketsSig.Peek(), func(b Bucket) bool { return b.Name == "acme-zz-new" }) {
		t.Errorf("the new bucket is not listed")
	}
	h.mustHave("acme-zz-new")
}

// TestPerfIdleFrame: frames with nothing to do make, lay out and run nothing,
// and ask for no further frame: browsing, with rows chosen, and with an idle
// Transfers panel open.
func TestPerfIdleFrame(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	idle := func(what string) {
		t.Helper()
		h.settle()
		before := h.tt.Stats()
		for range 5 {
			h.tt.Frame()
		}
		after := h.tt.Stats()
		if after.Made != before.Made || after.Frames != before.Frames || after.Bindings != before.Bindings {
			t.Errorf("%s: idle frames made %d nodes, drew %d frames and ran %d bindings, want 0",
				what, after.Made-before.Made, after.Frames-before.Frames, after.Bindings-before.Bindings)
		}
		if h.tt.FrameRequested() {
			t.Errorf("%s: an idle window asks for a frame", what)
		}
	}
	idle("browsing")
	a.selSet.Replace("README.txt", "manifest.json")
	idle("two rows chosen")
	a.setTransfersOpen(true)
	idle("the Transfers panel open")
}

// TestSelectionOwnerDisposesAcrossRemount: the readers of the choice belong to
// the view that made them. With the view taken down, a change of the choice
// runs none of them; mounted again, exactly the new view's reader runs, and
// selGen and the chosen keys stay right throughout.
func TestSelectionOwnerDisposesAcrossRemount(t *testing.T) {
	t.Parallel()
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	var runs, live int
	h := attachWith(t, env, "light", true, func(a *app) {
		live++
		ui.OnCleanup(func() { live-- })
		ui.Effect(func() {
			a.selectedCount()
			runs++
		})
	})
	a := h.a
	a.openBucket("acme-assets")
	h.settle()
	choose := func(keys ...string) {
		t.Helper()
		gen := a.selGen()
		a.selSet.Replace(keys...)
		h.settle()
		if a.selGen() == gen {
			t.Fatalf("selGen did not move for %v", keys)
		}
		if got := a.selectedKeys(); len(got) != len(keys) {
			t.Fatalf("chose %v, the chosen keys are %v", keys, got)
		}
	}
	for round := range 2 {
		h.unmount()
		if live != 0 {
			t.Fatalf("round %d: %d readers live with the view down", round, live)
		}
		runs = 0
		choose("README.txt")
		if runs != 0 {
			t.Fatalf("round %d: a change of the choice ran %d readers of a view taken down", round, runs)
		}
		h.remount()
		h.settle()
		if live != 1 {
			t.Fatalf("round %d: %d readers live after the view came back, want 1", round, live)
		}
		runs = 0
		choose("README.txt", "manifest.json")
		if runs != 1 {
			t.Fatalf("round %d: a change of the choice ran the reader %d times, want once", round, runs)
		}
	}
}

// TestPerfSelectionRetainsTableAndChrome: with two files chosen and the
// selection bar showing, a real click on a third file's check box and a
// second click to take it back make no node, keep the table, and show the
// count and the bytes moving 2 -> 3 -> 2.
func TestPerfSelectionRetainsTableAndChrome(t *testing.T) {
	t.Parallel()
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	env.Srv.PutObject("acme-assets", "notes.txt", []byte("seven b"), "text/plain", nil)
	h := attach(t, env, "light")
	a := h.a
	a.openBucket("acme-assets")
	h.settle()
	var files []Entry
	for _, e := range a.rows {
		if !e.Folder {
			files = append(files, e)
		}
	}
	if len(files) < 3 {
		t.Fatalf("the demo folder lists %d files, want 3", len(files))
	}
	// The inspector is not part of this gate: its summary of several rows
	// (inspector.go, Track B) is made again on each change of the choice, 18
	// nodes here. The table, the bars and the sidebar are.
	a.setInspectorOpen(false)
	a.selSet.Replace(files[0].Key, files[1].Key)
	h.settle()
	tb := a.rowsTable
	want := func(chosen ...Entry) {
		t.Helper()
		var keys []string
		var bytes int64
		for _, e := range chosen {
			keys = append(keys, e.Key)
			bytes += e.Size
		}
		slices.SortFunc(keys, func(x, y string) int { return a.byKey[x] - a.byKey[y] })
		if got := a.selectedKeys(); !slices.Equal(got, keys) {
			t.Fatalf("chosen %v, want %v", got, keys)
		}
		for _, e := range files[:3] {
			if on, in := h.tt.Checked("Select "+e.Name), slices.Contains(keys, e.Key); on != in {
				t.Errorf("the box of %s is checked %v, want %v", e.Name, on, in)
			}
		}
		h.mustHave(fmt.Sprintf("%d items selected", len(chosen)), humanBytes(bytes))
	}
	want(files[0], files[1])
	toggle := func(chosen ...Entry) {
		t.Helper()
		before := h.tt.Stats()
		if err := h.tt.Click("Select " + files[2].Name); err != nil {
			t.Fatal(err)
		}
		h.tt.Frame()
		if made := h.tt.Stats().Made - before.Made; made != 0 {
			t.Errorf("a click on a check box made %d nodes, want 0", made)
		}
		if a.rowsTable != tb {
			t.Error("the click made the table again")
		}
		want(chosen...)
	}
	toggle(files[0], files[1], files[2])
	toggle(files[0], files[1])
}

// TestPerfTransferProgressRetainsTree: progress of a running transfer (the
// same task, the same status, more bytes at another speed) makes no node in
// the open Transfers panel nor, with the panel closed, in the strip, through
// the drain and the frames after it, formats no object row, and shows the
// new numbers.
func TestPerfTransferProgressRetainsTree(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := h.a
	task := Task{
		ID: "stream-1", Kind: core.KindUpload, Title: "Upload archive.tar.gz",
		Status: core.StatusRunning, BytesTotal: 100 << 20, BytesDone: 10 << 20, Speed: 20 << 20,
	}
	a.onEvent(core.Event{Task: task})
	h.settle()
	// Progress waits for its slot in the inbox (a timer); the frames until it
	// comes are part of what is measured.
	arrived := func(want Task) {
		t.Helper()
		h.waitFor("the progress", func() bool {
			ts := a.taskList.Peek()
			return len(ts) == 1 && ts[0].BytesDone == want.BytesDone
		})
	}
	step := func(what string, done int64) {
		t.Helper()
		// Warm: the first progress shows what a later one only changes.
		task.BytesDone, task.Speed = done, task.Speed+1<<20
		a.onEvent(core.Event{Task: task})
		arrived(task)
		h.settle()
		texts := a.vc.builds.rowText
		before := h.tt.Stats()
		task.BytesDone, task.Speed = done+5<<20, task.Speed+1<<20
		a.onEvent(core.Event{Task: task})
		arrived(task) // the drain, once the progress had its slot
		h.tt.Frame()
		h.settle()
		if made := h.tt.Stats().Made - before.Made; made != 0 {
			t.Errorf("%s: progress made %d nodes, want 0", what, made)
		}
		if got := a.vc.builds.rowText; got != texts {
			t.Errorf("%s: progress formatted %d object rows, want 0", what, got-texts)
		}
		if got := a.taskList.Peek(); len(got) != 1 || got[0].BytesDone != task.BytesDone || got[0].Speed != task.Speed {
			t.Errorf("%s: the task list holds %+v, want %d bytes at %v", what, got, task.BytesDone, task.Speed)
		}
	}
	a.setTransfersOpen(true)
	a.setTransTab(0)
	step("the open panel", 30<<20)
	h.mustHave(humanBytes(35 << 20))
	a.setTransfersOpen(false)
	step("the strip", 60<<20)
	if a.trShown.Peek().up != 1 {
		t.Errorf("the strip counts %d uploads, want 1", a.trShown.Peek().up)
	}
}
