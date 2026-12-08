package main

// Regressions of the Wave 1 audit that this part of the app owns: #3 picker
// target, #12 stalled page tokens, #13 a finish cleared in the same
// batch, #14 quit drains accepted writes, #16 timers and retained slots, #17
// the harness takes the view down before the app.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// ---- #3: the picker's answer goes where the picker was opened ---------------------------------

func TestPickerResultUsesOriginalTarget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dir    bool
		cancel bool
	}{{"files", false, false}, {"folder", true, false}, {"canceled", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "light")
			local := t.TempDir()
			picked := filepath.Join(local, "picked-file.txt")
			if tc.dir {
				picked = filepath.Join(local, "picked-dir")
				if err := os.Mkdir(picked, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(picked, "inner-file.txt"), []byte("in"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(picked, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			opened := make(chan bool, 1)
			release := make(chan []string)
			h.a.pick = func(dir bool) []string {
				opened <- dir
				return <-release
			}
			h.a.openPrefix("assets/")
			h.settle()
			from := h.a.scopeSig.Peek()
			h.a.startUpload(tc.dir)
			if dir := <-opened; dir != tc.dir {
				t.Fatalf("picker opened for dir=%v, want %v", dir, tc.dir)
			}
			// The user goes elsewhere while the picker is up.
			h.a.openBucket("acme-backups")
			h.settle()
			if tc.cancel {
				release <- nil
			} else {
				release <- []string{picked}
			}
			h.settle()
			if tc.cancel {
				if len(h.a.tasks) != 0 {
					t.Fatalf("a canceled picker queued %d tasks", len(h.a.tasks))
				}
				return
			}
			h.waitFor("the upload to finish", func() bool {
				if len(h.a.tasks) == 0 {
					return false
				}
				for _, tk := range h.a.tasks {
					if !tk.Status.Finished() {
						return false
					}
				}
				return true
			})
			ctx := context.Background()
			want := "picked-file.txt"
			if tc.dir {
				want = "inner-file.txt"
			}
			has := func(loc Scope) bool {
				p, err := h.env.Svc.List(ctx, loc, core.ListOptions{Flat: true})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range p.Entries {
					if strings.HasSuffix(e.Key, want) {
						return true
					}
				}
				return false
			}
			if !has(from) {
				t.Errorf("%s is not in %s/%s, where the picker was opened", want, from.Bucket, from.Prefix)
			}
			if has(Scope{AccountID: from.AccountID, Bucket: "acme-backups"}) {
				t.Errorf("%s went to acme-backups, where the user went after opening the picker", want)
			}
		})
	}
}

// ---- #12: a page token the server gave before stops the listing ------------------------------

// pagingServer is an S3 endpoint with one bucket "b" whose ListObjectsV2
// pages follow script: the token asked with (""for the first page) to the
// key on that page and the token it hands back ("" ends the listing).
type pagingServer struct {
	mu     sync.Mutex
	script map[string][2]string
	asked  map[string]int // requests per token
}

func (p *pagingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	q := r.URL.Query()
	switch {
	case r.URL.Path == "/" || r.URL.Path == "":
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>o</ID></Owner><Buckets><Bucket><Name>b</Name><CreationDate>2024-01-01T00:00:00.000Z</CreationDate></Bucket></Buckets></ListAllMyBucketsResult>`)
	case strings.Trim(r.URL.Path, "/") == "b" && q.Get("list-type") == "2":
		tok := q.Get("continuation-token")
		p.mu.Lock()
		p.asked[tok]++
		page, ok := p.script[tok]
		p.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `<Error><Code>InvalidArgument</Code><Message>unknown token</Message></Error>`)
			return
		}
		next := ""
		if page[1] != "" {
			next = "<NextContinuationToken>" + page[1] + "</NextContinuationToken>"
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>b</Name><Prefix></Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys><Delimiter>/</Delimiter><IsTruncated>%v</IsTruncated><Contents><Key>%s</Key><LastModified>2024-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag><Size>1</Size><StorageClass>STANDARD</StorageClass></Contents>%s</ListBucketResult>`, page[1] != "", page[0], next)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>not here</Message></Error>`)
	}
}

func TestPaginationRejectsStalledCursor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script map[string][2]string
		keys   []string
		stall  bool
	}{
		{"repeated", map[string][2]string{"": {"k1", "X"}, "X": {"k2", "X"}}, []string{"k1", "k2"}, true},
		{"cycle", map[string][2]string{"": {"k1", "X"}, "X": {"k2", "Y"}, "Y": {"k3", "X"}}, []string{"k1", "k2", "k3"}, true},
		{"control", map[string][2]string{"": {"k1", "X"}, "X": {"k2", "Y"}, "Y": {"k3", ""}}, []string{"k1", "k2", "k3"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &pagingServer{script: tc.script, asked: map[string]int{}}
			ts := httptest.NewServer(srv)
			t.Cleanup(ts.Close)
			dir := t.TempDir()
			svc, err := core.New(core.Options{ConfigDir: dir, Keyring: core.NewMemoryKeyring()})
			if err != nil {
				t.Fatal(err)
			}
			acct, err := svc.SaveAccount(core.Account{Name: "paging", Provider: core.ProviderS3, Endpoint: ts.URL, Region: "us-east-1",
				PathStyle: true, Credentials: core.CredStatic, AccessKeyID: "k"}, &core.Secrets{SecretAccessKey: "s"})
			if err != nil {
				t.Fatal(err)
			}
			env := &demoEnv{Svc: svc, Dir: dir, Account: acct}
			t.Cleanup(env.Close)
			h := attach(t, env, "light")
			if h.a.scopeSig.Peek().Bucket != "b" {
				h.a.openBucket("b")
				h.settle()
			}
			for tok, n := range srv.asked {
				if n != 1 {
					t.Errorf("token %q was asked with %d times", tok, n)
				}
			}
			var got []string
			for _, e := range h.a.rowsSig.Peek() {
				got = append(got, e.Key)
			}
			if strings.Join(got, ",") != strings.Join(tc.keys, ",") {
				t.Errorf("rows %v, want %v (each page once)", got, tc.keys)
			}
			if h.a.loadingSig.Peek() {
				t.Error("the listing still says it is loading")
			}
			if tc.stall {
				if h.a.listErrSig.Peek() == "" {
					t.Fatal("a repeated page token ended the listing without an error")
				}
				h.mustHave("Could not list b")
				if len(h.a.ops) == 0 || h.a.ops[len(h.a.ops)-1].state != opFailed {
					t.Errorf("the partial listing was recorded as %+v, want a failure", h.a.ops)
				}
			} else if h.a.listErrSig.Peek() != "" {
				t.Fatalf("a listing that ended was reported failed: %s", h.a.listErrSig.Peek())
			}
		})
	}
}

// ---- #13: a finish and its Clear finished in one batch ----------------------------------------

// uploadOps is how many uploads the list of recent operations recorded.
func uploadOps(a *app) int {
	n := 0
	for _, op := range a.ops {
		if op.what == tookUpload {
			n++
		}
	}
	return n
}

func TestApplyInboxSettlesTerminalThenRemoved(t *testing.T) {
	h := newHarness(t, "light")
	a := h.a
	loc := a.scopeSig.Peek()
	queued := Task{ID: "fast-1", Kind: core.KindUpload, Status: core.StatusQueued, Items: 1}
	a.onEvent(core.Event{Task: queued})
	a.drain()
	var followed []core.Status
	a.follow(queued.ID, func(t Task) { followed = append(followed, t.Status) })
	a.addWatch(queued.ID, &watch{loc: loc, kind: "upload"})
	if a.watches[queued.ID] == nil {
		t.Fatal("the watch finished before the task did")
	}
	before := uploadOps(a)

	// The finish and the Clear finished reach the UI in one drain.
	done := queued
	done.Status, done.ItemsDone = core.StatusSucceeded, 1
	a.onEvent(core.Event{Task: done})
	a.onEvent(core.Event{Task: done}) // a duplicate of the finish
	a.onEvent(core.Event{Task: done, Removed: true})
	a.drain()

	if len(followed) != 1 || followed[0] != core.StatusSucceeded {
		t.Fatalf("the follower saw %v, want one success", followed)
	}
	if got := uploadOps(a) - before; got != 1 {
		t.Fatalf("the watch reported %d finishes, want 1", got)
	}
	if a.watches[queued.ID] != nil || a.retryWatches[queued.ID] != nil {
		t.Fatal("the watch of a task cleared with its finish is still kept")
	}
	if _, ok := a.taskIdx[queued.ID]; ok || len(a.tasks) != 0 {
		t.Fatalf("the cleared task is still listed: %d tasks", len(a.tasks))
	}

	// A watch made after a very fast task finished reports it once.
	fast := Task{ID: "fast-2", Kind: core.KindUpload, Status: core.StatusSucceeded, Items: 1, ItemsDone: 1}
	a.onEvent(core.Event{Task: fast})
	a.drain()
	a.addWatch(fast.ID, &watch{loc: loc, kind: "upload"})
	a.onEvent(core.Event{Task: fast})
	a.onEvent(core.Event{Task: fast, Removed: true})
	a.drain()
	if got := uploadOps(a) - before; got != 2 {
		t.Fatalf("the late watch reported %d finishes in all, want 2", got)
	}
	if len(a.watches) != 0 || len(a.retryWatches) != 0 || len(a.tasks) != 0 {
		t.Fatalf("left %d watches, %d retry watches, %d tasks", len(a.watches), len(a.retryWatches), len(a.tasks))
	}
}

// ---- #14: quitting waits for the writes it accepted --------------------------------------------

func TestQuitDrainsAcceptedSettingsAndLanguage(t *testing.T) {
	h := newHarness(t, "light")
	a := h.a
	hold := make(chan struct{})
	var mu sync.Mutex
	var saved []string
	first := true
	a.langSave = func(tag string) error {
		if first {
			first = false
			<-hold
		}
		mu.Lock()
		defer mu.Unlock()
		saved = append(saved, tag)
		return nil
	}
	a.setLanguage("zh-Hans") // held
	a.setLanguage("")
	a.setLanguage("zh-Hans")
	a.setLanguage("") // the last choice
	// A settings write, held behind the one before it.
	a.settingsMu.Lock()
	a.applySetting("quitidle", func(st *core.Settings) { st.QuitWhenIdle = true }, nil)

	done := make(chan error, 1)
	go func() { done <- a.flushWrites(10 * time.Second) }() // quit, the UI thread turning no more
	select {
	case err := <-done:
		t.Fatalf("the quit went on while writes were held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	a.settingsMu.Unlock()
	select {
	case err := <-done:
		t.Fatalf("the quit went on while the language write was held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatalf("flushWrites: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), saved...)
	mu.Unlock()
	if len(got) < 2 || got[0] != "zh-Hans" || got[len(got)-1] != "" {
		t.Fatalf("saved %q: want the first choice, then the last one last", got)
	}
	if !a.svc.Settings().QuitWhenIdle {
		t.Fatal("the settings write accepted before the quit was not written")
	}

	// A write that fails is what the shutdown reports.
	a.langSave = func(string) error { return errors.New("disk full") }
	a.setLanguage("zh-Hans")
	if err := a.flushWrites(10 * time.Second); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("flushWrites = %v, want the failed write", err)
	}
	h.settle()
}

// ---- #16: close stops the timers; drained queues keep nothing ---------------------------------

// timerApp is an app without a service subscription or a window, for the
// tests of its timers and queues.
func timerApp(t *testing.T) (*app, *atomic.Int32) {
	t.Helper()
	ui.TakeTurn(t)
	a := bareApp()
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.unsub = func() {}
	a.mem = newMemPolicy()
	var posts atomic.Int32
	a.post = func(func()) { posts.Add(1) }
	a.postQuiet = a.post
	return a, &posts
}

func TestCloseStopsPendingTimers(t *testing.T) {
	a, posts := timerApp(t)
	// The progress that waits for its slot sets the inbox timer.
	a.inbox.lastApply = time.Now()
	a.onEvent(core.Event{Task: Task{ID: "p", Kind: core.KindUpload, Status: core.StatusRunning}})
	// Pages that arrive while a listing loads set the rebuild timer.
	a.rebuildRows()
	a.setLoading(true)
	a.rowsDirty = true
	if a.rowsDue() {
		t.Fatal("a page right after a rebuild rebuilt at once")
	}
	if a.inbox.timer == nil || a.rebuildTimer == nil {
		t.Fatalf("timers not set: inbox %v, rebuild %v", a.inbox.timer, a.rebuildTimer)
	}
	base := posts.Load()
	a.close()
	if a.inbox.timer != nil || a.rebuildTimer != nil {
		t.Fatal("close left a timer set")
	}
	time.Sleep(progressEvery + rebuildEvery + 50*time.Millisecond)
	// A callback that was already running as close ran, and events after it.
	a.inboxTimer()
	a.onEvent(core.Event{Task: Task{ID: "p", Kind: core.KindUpload, Status: core.StatusRunning}})
	a.onEvent(core.Event{Task: Task{ID: "p", Kind: core.KindUpload, Status: core.StatusSucceeded}})
	if got := posts.Load() - base; got != 0 {
		t.Fatalf("%d posts after close", got)
	}
	if n := len(a.inbox.events); n != 0 {
		t.Fatalf("the inbox kept %d events that came after close", n)
	}
	if a.inbox.timer != nil {
		t.Fatal("an event after close set the timer again")
	}
}

func TestFolderSizeQueueReleasesDrainedEntries(t *testing.T) {
	a, _ := timerApp(t)
	defer a.close()
	a.sizes = ui.NewStore(folderSizes{})
	ids := []string{"k1", "k2", "k3", "k4", "k5"}
	a.sizes.Update(func(sz *folderSizes) {
		sz.by = map[string]folderSize{}
		for _, id := range ids {
			sz.by[id] = folderSize{state: sizeReady} // nothing left to walk
		}
	})
	a.sizeWork.queue = append([]string(nil), ids...)
	backing := a.sizeWork.queue[:len(ids):len(ids)]
	a.pumpSizes()
	for i, s := range backing {
		if s != "" {
			t.Errorf("slot %d still holds %q after it was taken", i, s)
		}
	}
	if a.sizeWork.queue != nil {
		t.Fatalf("the drained queue keeps its array: len %d cap %d", len(a.sizeWork.queue), cap(a.sizeWork.queue))
	}
}

// ---- #17: the harness takes the view down before the app --------------------------------------

func TestHarnessUnmountRetiresAsyncOwner(t *testing.T) {
	env, err := newDemoEnv(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	started := make(chan struct{}, 4)
	gate := make(chan struct{})
	canceled := make(chan error, 4)
	var cleanups, lateApplied atomic.Int32
	var read viewRead[string]
	// The probe reads at once for key 0, which lets the harness settle, and
	// holds the read of key 1 until the gate opens.
	key := ui.NewSignal(0)
	h := attachWith(t, env, "light", true, func(a *app) {
		read = viewAsync(a, time.Minute, key.Get, func(ctx context.Context, k int) (string, error) {
			if k == 0 {
				return "ready", nil
			}
			started <- struct{}{}
			select {
			case <-gate:
				return "late", nil
			case <-ctx.Done():
				canceled <- ctx.Err()
				return "", ctx.Err()
			}
		})
		ui.OnCleanup(func() { cleanups.Add(1) })
		ui.Text(func() string {
			v, _ := read.value()
			if v == "late" {
				lateApplied.Add(1)
			}
			return "probe " + v
		})
	})
	key.Set(1)
	h.tt.Frame()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the probe's read never started")
	}
	if h.a.busyOps.Load() == 0 {
		t.Fatal("the read in flight is not counted")
	}
	// An app job that outlives the view: applied while it is down.
	jobRan := make(chan struct{})
	var jobApplied atomic.Bool
	h.a.bg(func() func() {
		<-jobRan
		return func() { jobApplied.Store(true) }
	})
	base := cleanups.Load() // the harness may have made the view anew as it set the language
	h.unmount()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the read ended with %v, want canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("taking the view down did not cancel its read")
	}
	if got := cleanups.Load() - base; got != 1 {
		t.Fatalf("the probe's owner was cleaned up %d times, want 1", got)
	}
	close(gate) // a late answer finds no view
	close(jobRan)
	// The tray drains the app's work without a view.
	for i := 0; i < 2000 && !jobApplied.Load(); i++ {
		h.a.uiTurn()
		time.Sleep(time.Millisecond)
	}
	if !jobApplied.Load() {
		t.Fatal("the app job was not applied while the view was down")
	}
	if n := h.a.busyOps.Load(); n != 0 {
		t.Fatalf("%d counts held after the view went and the job applied", n)
	}
	if lateApplied.Load() != 0 {
		t.Fatal("the late answer reached a view that was taken down")
	}
	h.remount()
	h.settle()
	if got := cleanups.Load() - base; got != 1 {
		t.Fatalf("the remount cleaned up the old owner again: %d", got)
	}
	if h.a.uiCtx == nil {
		t.Fatal("the remounted view did not take the UI context")
	}
}
