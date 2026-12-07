package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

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
