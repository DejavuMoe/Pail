package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

// Regression tests of the inspector, forms and dialogs of the object views
// (Wave 2, Track B). Each names the numbered Wave 1 review finding (#N) it
// guards.

// headCount is how many HEADs of key the service has been asked for.
func (h *harness) headCount(key string) int {
	n := 0
	for _, r := range h.env.Srv.Requests() {
		if r.Method == http.MethodHead && strings.HasSuffix(r.Path, "/"+key) {
			n++
		}
	}
	return n
}

// The header being typed in keeps its input, focus, caret and draft while a
// real read of the same object's details, held at the server, lands with
// another header changed: its row is not made again, and Enter and Escape
// still commit and cancel it.
func TestPerfHeaderEditRetainsFocus(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	const key = "manifest.json"
	p := h.chooseForHeaders(key)
	h.mustClick("Edit Cache-Control")
	// The one input typed in from here on: made once, never taken down.
	input, made, gone := p.edit.field, p.edit.made, p.edit.gone
	if input == nil {
		t.Fatal("no input is open")
	}
	field := func(want string) {
		t.Helper()
		if p.edit.cur() != "h4" || p.edit.text() != want {
			t.Fatalf("the open field is %q with %q, want h4 with %q", p.edit.cur(), p.edit.text(), want)
		}
		if active, _ := h.tt.TextInputActive(); !active || !h.tt.Focused("Cache-Control") {
			t.Fatal("the Cache-Control field lost the keyboard focus")
		}
		if p.edit.field != input || p.edit.made != made || p.edit.gone != gone {
			t.Fatalf("the field is another input (made %d, taken down %d since it opened)", p.edit.made-made, p.edit.gone-gone)
		}
	}

	// From here to the end of the typing, one sample: no node is made.
	before := h.tt.Stats()
	h.tt.Type("max-age")
	field("max-age")

	// The object changes on the server (its type; its metadata stays), and its
	// details are read again; the answer is held while the user goes on typing.
	h.env.Srv.PutObject(bkt, key, []byte(`{"v":2}`), "application/manifest+json", map[string]string{
		"build-id": "b-20261018.4", "uploaded-by": "ci-deploy", "source-sha": "9f2c1ae",
	})
	held := holdAnswers(h.env.Srv, func(r *http.Request) bool {
		return r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/"+key)
	})
	held.hold()
	h.a.refreshHead()
	h.waitFor("the details read to reach the server", func() bool { return held.matched.Load() > 0 })
	for range 4 { // the caret goes back before "-age"
		h.tt.Key(0, ui.KeyLeft)
	}
	h.tt.Type("=60")
	field("max=60-age")

	held.release()
	h.waitFor("the new details", func() bool {
		return p.data().hdr[hdrContentType].base.baseVal == "application/manifest+json"
	})
	h.tt.Frame()
	field("max=60-age")
	h.tt.Type("0") // the caret is where the user left it
	field("max=600-age")
	if made := h.tt.Stats().Made - before.Made; made != 0 {
		t.Fatalf("typing through a refresh of the same object made %d nodes (want 0)", made)
	}

	// Enter commits the draft; Escape cancels the next one.
	h.tt.Key(0, ui.KeyEnter)
	h.tt.Frame()
	if p.edit.cur() != "" || !p.hdrSet(hdrCacheControl) || p.hdrVal(hdrCacheControl) != "max=600-age" || !p.dirty() {
		t.Fatalf("Enter did not commit the draft: open %q, %+v", p.edit.cur(), p.data().hdr[hdrCacheControl])
	}
	h.mustHave("Revert")
	h.mustClick("Edit Cache-Control")
	h.tt.Type("no-store")
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Frame()
	if p.edit.cur() != "" || p.hdrVal(hdrCacheControl) != "max=600-age" {
		t.Fatalf("Escape did not cancel the draft: open %q, %+v", p.edit.cur(), p.data().hdr[hdrCacheControl])
	}
	assertCleanReactivity(t, h.tt)
}

// #2: a draft of several objects belongs to the objects, not to the order the
// table lists them in: the same objects keep it, other objects do not.
func TestMultiHeaderDraftFollowsSelectionIdentity(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.env.Srv.PutObject(bkt, "extra.txt", []byte("x"), "text/plain", nil)
	h.a.reload()
	h.settle()
	p := &h.a.mg.props
	h.a.setInspTab(1)
	h.a.selSet.Replace("README.txt", "manifest.json")
	h.settle()
	h.waitFor("the form of two objects", func() bool { d := p.data(); return d.ready && d.multi && d.count == 2 })
	p.setHdr(hdrCacheControl, "no-store")
	sig := p.data().sig

	// The same two objects, chosen in the other order and listed in another.
	h.a.selSet.Replace("manifest.json", "README.txt")
	h.a.sortBySig.Set([]ui.SortOrder{{Column: "name", Descending: true}})
	h.a.rebuildRows()
	h.settle()
	if d := p.data(); d.sig != sig || !p.hdrSet(hdrCacheControl) || p.hdrVal(hdrCacheControl) != "no-store" {
		t.Fatalf("the same objects lost their draft: sig %q -> %q, %+v", sig, d.sig, d.hdr[hdrCacheControl])
	}

	// Another pair of objects starts from the server's values.
	h.a.selSet.Replace("README.txt", "extra.txt")
	h.settle()
	h.waitFor("the form of another pair", func() bool { d := p.data(); return d.ready && d.sig != sig && d.count == 2 })
	if p.hdrSet(hdrCacheControl) || p.dirty() {
		t.Fatal("a draft of other objects was kept for this pair")
	}
}

// #7: the count of a dialog is told apart by a number that never repeats, whether
// the counter is the same one asked again or the one of another dialog.
func TestEstimateIdsNeverRepeat(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	sel := core.Selection{Location: h.loc(bkt), Keys: []string{"assets/"}}
	var c1, c2 estCounter
	var got1, got2 []estState
	h.a.countScope(&c1, sel, nil, func(e estState) { got1 = append(got1, e) })
	id1 := c1.id
	c1.stop()
	h.a.countScope(&c1, sel, nil, func(e estState) { got1 = append(got1, e) }) // reopened
	id2 := c1.id
	h.a.countScope(&c2, sel, nil, func(e estState) { got2 = append(got2, e) })
	id3 := c2.id
	if !(id1 != 0 && id2 > id1 && id3 > id2) {
		t.Fatalf("ids %d, %d, %d are not rising", id1, id2, id3)
	}
	h.settle()
	want := h.estimate(sel)
	last := func(g []estState) estState { return g[len(g)-1] }
	if e := last(got1); e.state != countReady || e.est != want {
		t.Fatalf("the reopened count says %+v, want %+v", e, want)
	}
	if e := last(got2); e.state != countReady || e.est != want {
		t.Fatalf("the other count says %+v, want %+v", e, want)
	}
	for _, e := range got1 {
		if e.state == countReady && e.est != want {
			t.Fatalf("an answer that is not the reopened count's was taken: %+v", e)
		}
	}
}

// #7, end to end: a dialog closed and opened again shows the count of its new
// opening.
func TestRewriteReopenedShowsItsOwnCount(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	d := &h.a.objOps.rw
	h.a.selSet.Replace("backups/")
	h.settle()
	h.a.openRewriteSelection(false)
	h.a.closeRewrite()
	h.a.selSet.Replace("assets/")
	h.settle()
	h.a.openRewriteSelection(false)
	h.settle()
	want := h.estimate(core.Selection{Location: h.loc(bkt), Keys: []string{"assets/"}})
	if e := d.data().est; e.state != countReady || e.est != want {
		t.Fatalf("the count shown is %+v, want %+v", e, want)
	}
}

// #8: the end of a write is for the opening that sent it. A dialog closed and
// opened again while the write was on its way is neither shut nor made idle by it.
func TestWriteCompletionIsForItsOwnOpening(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	d := &h.a.objOps.rw
	h.a.setSingle("manifest.json")
	h.settle()
	h.a.openRewriteSelection(false)
	d.update(func(f *rewriteData) { f.class = "STANDARD_IA" })
	h.a.submitRewrite()
	first := d.formID
	// Still in the same turn: the answer of the first write is not handled yet.
	h.a.closeRewrite()
	h.a.openRewriteSelection(false)
	if d.formID == first {
		t.Fatal("a new opening has the form id of the one before")
	}
	h.settle()
	if !d.isOpen() {
		t.Fatal("the completion of the first write closed the dialog that was opened since")
	}
	if f := d.data(); f.busy || f.err != "" {
		t.Fatalf("the dialog opened since shows the first write's end: busy=%v err=%q", f.busy, f.err)
	}
	h.waitFollows()
	if got := h.head(bkt, "manifest.json").StorageClass; got != "STANDARD_IA" {
		t.Fatalf("the first write did not happen: class %q", got)
	}
}

// versioningGET is the read of the versioning status of the versioned bucket.
func versioningGET(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/"+demoVersioned && r.URL.Query().Has("versioning")
}

// #9: a read of the versioning that was dropped (the bucket's configuration
// changed) is not taken when it ends.
func TestVersioningCacheRejectsStaleRead(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	acct := h.env.Account.ID
	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	var n atomic.Int32
	first := make(chan struct{})
	h.a.invalidateVersioning(acct, demoVersioned) // the bucket list may have read it already
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if versioningGET(r) && n.Add(1) == 1 {
			close(first)
			<-gate // the first read stays on its way, then fails
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "late"}
		}
		return nil
	})
	h.a.ensureVersioning(acct, demoVersioned)
	waitStarted(t, first)
	h.a.invalidateVersioning(acct, demoVersioned)
	h.a.ensureVersioning(acct, demoVersioned)
	h.waitFor("the second read", func() bool { st, ok := h.a.versioningOf(acct, demoVersioned); return ok && st == "Enabled" })
	once.Do(func() { close(gate) })
	h.settle()
	if st, ok := h.a.versioningOf(acct, demoVersioned); !ok || st != "Enabled" {
		t.Fatalf("a read dropped before it ended changed the cache: %q known=%v", st, ok)
	}
	if got := h.a.mg.verSig().Peek().m[verKey(acct, demoVersioned)]; !got.ready {
		t.Fatalf("%+v after the stale read, want ready", got)
	}
}

// #9: a read that failed is made again by the next ask.
func TestVersioningCacheRetriesAfterTransientFailure(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	acct := h.env.Account.ID
	var n atomic.Int32
	h.a.invalidateVersioning(acct, demoVersioned) // the bucket list may have read it already
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if versioningGET(r) && n.Add(1) == 1 {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "once"}
		}
		return nil
	})
	h.a.ensureVersioning(acct, demoVersioned)
	h.settle()
	if _, ok := h.a.versioningOf(acct, demoVersioned); ok {
		t.Fatal("a failed read is known")
	}
	if got := h.a.mg.verSig().Peek().m[verKey(acct, demoVersioned)]; !got.failed {
		t.Fatalf("%+v after the failure, want failed", got)
	}
	h.a.ensureVersioning(acct, demoVersioned)
	h.settle()
	if st, ok := h.a.versioningOf(acct, demoVersioned); !ok || st != "Enabled" {
		t.Fatalf("the next ask did not read again: %q known=%v", st, ok)
	}
	if n.Load() != 2 {
		t.Fatalf("%d reads, want 2", n.Load())
	}
}

// #11: nothing is read for an inspector that is not there: not with the pane
// closed, and not while a tool covers it.
func TestNoHeadWhileInspectorIsClosedOrHidden(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.setInspectorOpen(false)
	h.settle()
	h.a.setSingle("manifest.json")
	h.settle()
	h.a.refreshHead()
	h.a.headTouched(h.a.scopeSig.Peek(), true)
	h.settle()
	if n := h.headCount("manifest.json"); n != 0 {
		t.Fatalf("%d HEADs with the inspector closed", n)
	}

	h.a.setInspectorOpen(true)
	h.settle()
	if n := h.headCount("manifest.json"); n != 1 {
		t.Fatalf("%d HEADs once the inspector is open, want 1", n)
	}

	// A tool hides the pane, and the object that is chosen next is not read.
	h.a.openTool("settings")
	h.settle()
	h.a.setSingle("README.txt")
	h.a.refreshHead()
	h.settle()
	if n := h.headCount("README.txt"); n != 0 {
		t.Fatalf("%d HEADs of README.txt while a tool hides the inspector", n)
	}
}

// #11: the read of several objects that waits for one of its eight slots ends
// with its context, and sends nothing.
func TestMultiHeadCancelsTheWaitingSlot(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	var keys []string
	for i := range 9 {
		k := fmt.Sprintf("hold/k%d.txt", i)
		h.env.Srv.PutObject(bkt, k, []byte("x"), "text/plain", nil)
		keys = append(keys, k)
	}
	var arrived atomic.Int32
	started, release := holdRequests(t, h, func(r *http.Request) bool {
		if r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/hold/") {
			arrived.Add(1)
			return true
		}
		return false
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		infos []core.ObjectInfo
		ok    bool
	}
	done := make(chan result, 1)
	go func() {
		infos, ok := h.a.headAll(ctx, h.a.scopeSig.Peek(), keys)
		done <- result{infos, ok}
	}()
	for range 8 {
		waitStarted(t, started)
	}
	cancel()
	select {
	case r := <-done:
		if r.ok || r.infos != nil {
			t.Fatalf("a canceled read answered: ok=%v", r.ok)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the read did not end with its context")
	}
	release()
	time.Sleep(100 * time.Millisecond)
	if n := arrived.Load(); n != 8 {
		t.Fatalf("%d requests reached the service, want 8: the waiting one started", n)
	}
}

// #11: the end of a restore clears the choice only if it is still the one the
// restore started from.
func TestRestoreCompletionKeepsTheNewChoice(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"selection", "scope"} {
		t.Run(how, func(t *testing.T) {
			h := newRawHarness(t, "light", true)
			h.openVersioned()
			started, release := holdRequests(t, h, func(r *http.Request) bool {
				return r.Method == http.MethodGet && r.URL.Query().Has("versions")
			})
			h.a.setSingle("notes.txt")
			h.settle()
			h.a.submitRestore(core.Selection{Location: h.a.scopeSig.Peek(), Keys: []string{"notes.txt"}}, h.a.scopeSig.Peek())
			waitStarted(t, started)
			h.waitFor("the restore followed", func() bool { return len(h.a.mg.follows) == 1 })
			want := "report.pdf"
			if how == "scope" {
				release() // the folder listing of the new bucket is not held back
				h.a.openBucket("acme-assets")
				h.settle()
				want = "README.txt"
			}
			h.a.setSingle(want)
			release()
			h.waitFollows()
			h.expectChosen(want)
		})
	}
}

// #12: a version list whose cursor comes back is stopped, and says why; so is
// one that never ends; neither is passed off as a whole list.
func TestVersionListCursorCycleAndCaps(t *testing.T) {
	t.Parallel()
	page := func(key, ver string) core.VersionPage {
		return core.VersionPage{NextKeyMarker: key, NextVersionMarker: ver}
	}
	count := func(next func(n int, km, vm string) core.VersionPage) (calls int, err error) {
		err = walkVersions(func(km, vm string) (core.VersionPage, error) {
			calls++
			return next(calls, km, vm), nil
		}, "", "", versionPageCap, func(core.VersionPage) bool { return false })
		return calls, err
	}

	// The page asked with a cursor names that same cursor as the next.
	if calls, err := count(func(_ int, _, _ string) core.VersionPage { return page("a", "1") }); !errors.Is(err, errVersionsLoop) || calls != 2 {
		t.Fatalf("a repeated cursor: %d calls, %v", calls, err)
	}
	// A cycle of two cursors, back to the first.
	cyc := []core.VersionPage{page("a", "1"), page("b", "2"), page("a", "1"), page("b", "2")}
	if calls, err := count(func(n int, _, _ string) core.VersionPage { return cyc[n-1] }); !errors.Is(err, errVersionsLoop) || calls != 3 {
		t.Fatalf("a cycle: %d calls, %v", calls, err)
	}
	// A cursor that goes on for ever is stopped at the cap, whichever list it is.
	endless := func(n int, _, _ string) core.VersionPage { return page(fmt.Sprintf("k%d", n), "v") }
	if calls, err := count(endless); !errors.Is(err, errVersionsCap) || calls != versionPageCap {
		t.Fatalf("an endless list: %d calls (cap %d), %v", calls, versionPageCap, err)
	}
	calls := 0
	err := walkVersions(func(km, vm string) (core.VersionPage, error) {
		calls++
		return endless(calls, km, vm), nil
	}, "", "", deletedPageCap, func(core.VersionPage) bool { return false })
	if !errors.Is(err, errVersionsCap) || calls != deletedPageCap {
		t.Fatalf("an endless folder list: %d calls (cap %d), %v", calls, deletedPageCap, err)
	}
	if errVersionsLoop.Error() == errVersionsCap.Error() {
		t.Fatal("the two stops say the same thing")
	}
	// A list that ends is a whole list, and the reader can stop it early.
	calls = 0
	if err := walkVersions(func(km, vm string) (core.VersionPage, error) {
		calls++
		if calls == 3 {
			return core.VersionPage{}, nil
		}
		return page(fmt.Sprintf("k%d", calls), ""), nil
	}, "", "", versionPageCap, func(core.VersionPage) bool { return false }); err != nil || calls != 3 {
		t.Fatalf("a list of three pages: %d calls, %v", calls, err)
	}
	calls = 0
	if err := walkVersions(func(km, vm string) (core.VersionPage, error) {
		calls++
		return page("next", ""), nil
	}, "", "", versionPageCap, func(core.VersionPage) bool { return true }); err != nil || calls != 1 {
		t.Fatalf("a reader that has seen enough: %d calls, %v", calls, err)
	}
}

// #15: the end of a cut-paste empties the clipboard it started from, and no other.
func TestCutPasteCompletionIsForItsClipboard(t *testing.T) {
	t.Parallel()
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprintf("copy-since=%v", later), func(t *testing.T) {
			h := newHarness(t, "light")
			dest := h.a.scopeSig.Peek()
			dest.Prefix = "tmp/"
			h.a.setSingle("README.txt")
			h.a.copySelection(true)
			first := h.a.mg.clip.Peek().gen
			h.a.transferKeys(h.a.scopeSig.Peek(), []string{"README.txt"}, dest, true, true)
			if later {
				// Before the move is told of: the user copies something else.
				h.a.setSingle("manifest.json")
				h.a.copySelection(false)
			}
			h.settle()
			c := h.a.mg.clip.Peek()
			switch {
			case later && (!slices.Equal(c.keys, []string{"manifest.json"}) || c.cut || c.gen == first):
				t.Fatalf("the move cleared a clipboard it did not start from: %+v", c)
			case !later && c.has():
				t.Fatalf("the clipboard of the move was not emptied: %+v", c)
			}
			h.waitFollows()
		})
	}
}
