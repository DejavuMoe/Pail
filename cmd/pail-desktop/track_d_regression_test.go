package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/cloud"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

// Regression tests of the tools: a folder picked for one sync form must not land
// in another (#3), and what a tool's view reads, CloudFront's poll included,
// belongs to the mounted view: leaving the tool, choosing another target or the
// window going to the tray ends it, and nothing asks or wakes while it is
// unmounted (#10), while the work the app accepted goes on.

// ---- #3: the folder picker is tagged with the form that asked ----------------------------

// pickRig holds the picker of a test: each time the app asks for a folder the
// call waits for the test to answer it.
type pickRig struct {
	asked  chan chan []string
	posted chan struct{}
}

func newPickRig(h *harness) *pickRig {
	r := &pickRig{asked: make(chan chan []string, 8), posted: make(chan struct{}, 8)}
	h.a.pick = func(bool) []string {
		answer := make(chan []string, 1)
		r.asked <- answer
		return <-answer
	}
	post := h.a.post
	h.a.post = func(f func()) {
		post(f)
		r.posted <- struct{}{}
	}
	return r
}

// next waits for the app to ask for a folder and returns how to answer it.
func (r *pickRig) next(t *testing.T) chan []string {
	t.Helper()
	select {
	case a := <-r.asked:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("the app never asked for a folder")
		return nil
	}
}

// answer sends dirs to the pick and waits until the app has queued what it does
// with them, then lets the app run it.
func (r *pickRig) answer(t *testing.T, h *harness, to chan []string, dirs ...string) {
	t.Helper()
	to <- dirs
	select {
	case <-r.posted:
	case <-time.After(5 * time.Second):
		t.Fatal("the answer was never queued")
	}
	h.settle()
}

func TestSyncPickLandsOnlyInTheFormThatAsked(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	save := func(name string) core.SyncJob {
		j, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: name, LocalDir: t.TempDir(), Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website"}, Direction: "upload"})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	a, b := save("A"), save("B")
	h.openToolView("sync")
	rig := newPickRig(h)
	s := &h.a.tl.sync
	dir := func() string { return s.f.dir.Peek() }

	// The folder chosen for A, answered after B was chosen, is not B's.
	h.a.syncSelect(a.ID)
	h.settle()
	h.a.syncChoose()
	forA := rig.next(t)
	h.a.syncSelect(b.ID)
	h.settle()
	rig.answer(t, h, forA, "/picked/for/a")
	if dir() != b.LocalDir || s.edited() {
		t.Fatalf("the folder picked for A went into B: dir %q (B is %q), edited %v", dir(), b.LocalDir, s.edited())
	}

	// A pick that was asked again is superseded: only the last lands, whichever
	// answers first.
	h.a.syncChoose()
	first := rig.next(t)
	h.a.syncChoose()
	second := rig.next(t)
	rig.answer(t, h, second, "/the/second")
	if dir() != "/the/second" {
		t.Fatalf("the current pick did not land: dir %q", dir())
	}
	rig.answer(t, h, first, "/the/first")
	if dir() != "/the/second" {
		t.Fatalf("a superseded pick overwrote the current one: dir %q", dir())
	}

	// Leaving the tool and entering it again is a form of its own: the folder
	// asked for in the old one is dropped.
	s.f.dir.Set(b.LocalDir)
	h.a.syncOnFormEdit()
	h.a.syncChoose()
	stale := rig.next(t)
	h.a.closeTool()
	h.settle()
	h.openToolView("sync")
	before := dir()
	rig.answer(t, h, stale, "/after/leaving")
	if dir() != before {
		t.Fatalf("a pick of the left session landed: dir %q, was %q", dir(), before)
	}
}

// ---- #10: what a view reads is the view's ---------------------------------------------------

// pollCF is a CloudFront whose invalidation is always in progress, counting the
// requests it gets, and that can hold the request of one distribution until its
// context ends.
type pollCF struct {
	fakeCF
	n        sync.Map // distribution -> *atomic.Int32 of invalidation requests
	hold     atomic.Value
	started  chan string
	canceled atomic.Int32
}

func newPollCF() *pollCF { return &pollCF{started: make(chan string, 16)} }

func (f *pollCF) count(dist string) int {
	v, _ := f.n.LoadOrStore(dist, new(atomic.Int32))
	return int(v.(*atomic.Int32).Load())
}

func (f *pollCF) total() int { return f.count("E1ABC") + f.count("E2DEF") }

func (f *pollCF) Invalidations(ctx context.Context, _, dist string) ([]cloud.Invalidation, error) {
	v, _ := f.n.LoadOrStore(dist, new(atomic.Int32))
	v.(*atomic.Int32).Add(1)
	if h, _ := f.hold.Load().(string); h == dist {
		f.started <- dist
		<-ctx.Done()
		f.canceled.Add(1)
		return nil, ctx.Err()
	}
	return []cloud.Invalidation{{ID: "RUN-" + dist, DistributionID: dist, Status: "InProgress", CreateTime: time.Now()}}, nil
}

func (f *pollCF) holding(dist string) { f.hold.Store(dist) }

func TestCloudFrontPollBelongsToTheMountedView(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	api := newPollCF()
	h.openCloudFrontWith(api)
	cf := &h.a.tl.cf

	// While the view is up a running invalidation is read again, quietly.
	base := api.total()
	h.tt.Advance(cfPollEvery)
	h.settle()
	if got := api.total(); got != base+1 {
		t.Fatalf("a running invalidation was polled %d times in a period, want 1", got-base)
	}
	if h.tt.HasText("Loading…") {
		t.Error("a background poll shows loading")
	}

	// Leaving the tool ends the poll: no request and no wake for as long as it
	// is gone.
	open := h.tt.Timers()
	h.a.closeTool()
	h.settle()
	if cf.refresh != nil {
		t.Error("the view's refresh outlived it")
	}
	if h.tt.Timers() >= open {
		t.Errorf("the poll's timer outlived the view: %d timers, %d while it was open", h.tt.Timers(), open)
	}
	gone := api.total()
	h.tt.Advance(10 * cfPollEvery)
	h.settle()
	if got := api.total(); got != gone {
		t.Fatalf("%d requests while the tool was closed", got-gone)
	}
	h.a.cfTick() // even a stray tick reads nothing
	h.a.cfLoadInvs()
	h.settle()
	if got := api.total(); got != gone {
		t.Fatalf("%d requests from a tick or a refresh with no view", got-gone)
	}

	// Entering it again starts it again.
	h.openToolView("cloudfront")
	h.waitFor("invalidations", func() bool { return len(cf.st.Peek().invs) == 1 })
	again := api.total()
	h.tt.Advance(cfPollEvery)
	h.settle()
	if got := api.total(); got != again+1 {
		t.Fatalf("the poll did not start again: %d requests", got-again)
	}
}

func TestCloudFrontChoosingAnotherDistributionCancelsTheRead(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	api := newPollCF()
	h.openCloudFrontWith(api)
	cf := &h.a.tl.cf

	api.holding("E2DEF")
	cf.sel.Set("E2DEF")
	select {
	case <-api.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the invalidations of the second distribution were never asked for")
	}
	cf.sel.Set("E1ABC")
	h.waitFor("the read of the other distribution to end", func() bool { return api.canceled.Load() == 1 })
	h.settle()
	if invs := cf.st.Peek(); invs.invFor != "E1ABC" || len(invs.invs) != 1 || invs.invs[0].DistributionID != "E1ABC" {
		t.Fatalf("the invalidations shown are not the chosen distribution's: for %q %+v", invs.invFor, invs.invs)
	}
}

func TestMultipartReadStopsWhenTheToolIsLeft(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	var lists atomic.Int32
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "uploads") {
			lists.Add(1)
		}
		return nil
	})
	h.openToolView("multipart")
	h.waitFor("the list", func() bool { return h.a.tl.mp.st.Peek().loaded })
	if lists.Load() == 0 {
		t.Fatal("the view did not list the uploads")
	}
	h.a.closeTool()
	h.settle()
	gone := lists.Load()
	// What would refresh the list while it is not on screen asks for nothing.
	h.a.mpLoad()
	h.a.mpAborted(h.a.tl.mp.st.Peek().loc)(Task{Status: core.StatusSucceeded})
	h.tt.Advance(time.Minute)
	h.settle()
	if got := lists.Load(); got != gone {
		t.Fatalf("%d list requests while the tool was closed", got-gone)
	}
	// Coming back lists once, as the view starts.
	h.openToolView("multipart")
	h.waitFor("the list again", func() bool { return lists.Load() > gone })
}

// The window going to the tray unmounts the whole view: what the tools were
// reading ends and nothing wakes it, while a sync run the app accepted before
// goes on and finishes.
func TestToolReadsStopInTheTrayButAcceptedSyncRunsFinish(t *testing.T) {
	ui.TakeTurn(t)
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	a := newApp(env.Svc, options{theme: "light", width: testW, height: testH, demo: true, still: true})
	t.Cleanup(a.close)
	t.Cleanup(func() { testLocale.Store("en") })
	a.localAWS = nil

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() { ui.Show(mounted, a.view) }, testW, testH)
	tt.SetLocale("en") // the process's language is shared with the other tests
	h := &harness{t: t, a: a, env: env, tt: tt}
	h.settle()
	a.openBucket("acme-assets")
	h.settle()

	api := newPollCF()
	h.openCloudFrontWith(api)
	cf := &a.tl.cf

	// A sync run is accepted; a read of the chosen distribution is in flight.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tray.txt"), []byte("kept going"), 0o600)
	job, err := env.Svc.SaveSyncJob(core.SyncJob{Name: "tray", LocalDir: dir, Direction: "upload", Mode: "new", Compare: "size_time",
		Remote: core.Location{AccountID: env.Account.ID, Bucket: "acme-website", Prefix: "tray/"}})
	if err != nil {
		t.Fatal(err)
	}
	pv, err := env.Svc.PreviewSync(a.ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	a.runSync(pv)
	api.holding("E1ABC")
	a.cfLoadInvs()
	select {
	case <-api.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the read never started")
	}

	// To the tray.
	mounted.Set(false)
	tt.Frame()
	for i := 0; api.canceled.Load() == 0 && i < 2500; i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if api.canceled.Load() != 1 {
		t.Fatal("the read in flight was not canceled as the window went")
	}
	if cf.refresh != nil {
		t.Error("the view's refresh outlived the window")
	}
	api.holding("")
	gone := api.total()
	tt.Advance(10 * cfPollEvery)
	a.cfTick()
	a.cfLoadInvs()
	if got := api.total(); got != gone {
		t.Fatalf("%d requests while the window was in the tray", got-gone)
	}

	// The run the app accepted finishes in the tray.
	h.waitFor("the accepted sync run to finish", func() bool {
		_, ok := env.Srv.Object("acme-website", "tray/tray.txt")
		return ok && len(a.tasks) > 0 && a.tasks[len(a.tasks)-1].Status.Finished()
	})
	if got := api.total(); got != gone {
		t.Fatalf("%d requests after the run finished in the tray", got-gone)
	}
	if n := a.busyOps.Load(); n != 0 {
		t.Errorf("%d operations still counted after the work ended", n)
	}
}

// runSync starts the plan pv.
func (a *app) runSync(pv core.SyncPreview) { a.runSyncFrom(pv, nil, nil) }
