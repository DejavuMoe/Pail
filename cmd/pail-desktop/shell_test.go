package main

import (
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

const testW, testH = 1440, 900

// harness drives the real app against the demo environment: an s3test server
// and a Service, no network beyond loopback.
type harness struct {
	t   *testing.T
	a   *app
	tt  *ui.Tester
	env *demoEnv
	// mounted shows the app's view; unmount takes it down.
	mounted *ui.Signal[bool]
}

// unmount takes the app's view down, as the window going to the tray does,
// and draws the frame that disposes its owners. The app keeps running.
func (h *harness) unmount() {
	h.t.Helper()
	if h.mounted == nil || !h.mounted.Peek() {
		return
	}
	h.mounted.Set(false)
	h.tt.Frame()
	if h.a.uiCtx != nil || h.a.uiCtxAtomic.Load() != nil {
		h.t.Errorf("the view was taken down and the app still holds its UI context")
	}
}

// remount shows the app's view again after unmount.
func (h *harness) remount() {
	h.t.Helper()
	h.mounted.Set(true)
	h.tt.Frame()
}

// newRawHarness builds the app over a demo environment without opening a
// bucket; seed false leaves the server empty.
func newRawHarness(t *testing.T, theme string, seed bool) *harness {
	t.Helper()
	env, err := newDemoEnv(t.TempDir(), seed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	return attach(t, env, theme)
}

func attach(t *testing.T, env *demoEnv, theme string) *harness {
	t.Helper()
	return attachMotion(t, env, theme, true)
}

// attachMotion is attach with the animations still (true: the behaviour tests)
// or playing (false: motion_test.go, which moves the tester's clock itself).
func attachMotion(t *testing.T, env *demoEnv, theme string, still bool) *harness {
	t.Helper()
	return attachWith(t, env, theme, still, nil)
}

// attachWith is attachMotion with probe, when not nil, mounted beside the app's
// view under the same Show: a test's own component that goes as the view does.
func attachWith(t *testing.T, env *demoEnv, theme string, still bool, probe func(a *app)) *harness {
	t.Helper()
	ui.TakeTurn(t)
	a := newApp(env.Svc, options{theme: theme, width: testW, height: testH, demo: true, still: still})
	t.Cleanup(a.close)
	var h *harness
	// The language is the process's, which the tests that follow share, those
	// without a harness too: a test that switched it leaves it English.
	t.Cleanup(func() {
		testLocale.Store("en")
		if h != nil && h.tt != nil {
			h.tt.SetLocale("en")
		}
	})
	a.localeSet = func(tag string) {
		if tag == "" {
			tag = "en"
		}
		testLocale.Store(tag)
		if h != nil && h.tt != nil {
			h.tt.SetLocale(tag)
		}
	}
	a.localAWS = nil
	// The app's view is mounted under a Show the test owns, so that the
	// cleanup can take it down as a window going to the tray does: MyGo's
	// Tester has no Close, and a view left mounted would keep its owners,
	// its async reads and the app's UI context past the test.
	mounted := ui.NewSignal(true)
	h = &harness{t: t, a: a, env: env, mounted: mounted, tt: ui.NewTester(func() {
		ui.Show(mounted, func() {
			a.view()
			if probe != nil {
				probe(a)
			}
		})
	}, testW, testH)}
	// MyGo tells the graph of a language change only when the language
	// differs from the one it last told of, which is the process's: a test
	// before this one may have left it at another. Each harness starts by
	// telling it English, so its own switches are heard.
	h.tt.SetLocale(testLocale.Load().(string))
	// Cleanups run last first: the reactivity check, then the unmount (with
	// the same check after it), then a.close, the fixture and the turn.
	t.Cleanup(func() {
		h.unmount()
		if !t.Failed() {
			h.checkReactivity()
		}
	})
	t.Cleanup(func() {
		if !t.Failed() {
			h.checkReactivity()
		}
	})
	h.settle()
	return h
}

// checkReactivity fails the test if any reactive anti-pattern occurred during
// the test: untracked reads, writes in owned scopes, static effects, or store
// mutations outside Update.
func (h *harness) checkReactivity() {
	h.t.Helper()
	if u := h.tt.Untracked(); len(u) > 0 {
		h.t.Errorf("untracked signal reads: %v", u)
	}
	if w := h.tt.OwnedWrites(); len(w) > 0 {
		h.t.Errorf("signal writes in owned scope: %v", w)
	}
	if se := h.tt.StaticEffects(); len(se) > 0 {
		h.t.Errorf("static effects (read no signal): %v", se)
	}
	if sw := h.tt.StoreWrites(); len(sw) > 0 {
		h.t.Errorf("store writes outside Update: %v", sw)
	}
}

// turn drains queued app work inside a window turn and draws one frame.
func (h *harness) turn() {
	if h.a.uiCtx != nil {
		h.a.uiCtx.Post(h.a.uiTurn)
	} else {
		h.a.uiTurn()
	}
	h.tt.Frame()
}

// clickWith clicks the element labelled or showing s with mods held.
func (h *harness) clickWith(mods ui.Modifiers, s string) error {
	h.t.Helper()
	h.tt.HoldModifiers(mods)
	err := h.tt.Click(s)
	h.tt.HoldModifiers(0)
	return err
}

// clickAtWith clicks point p with mods held.
func (h *harness) clickAtWith(mods ui.Modifiers, p ui.Point) {
	h.t.Helper()
	h.tt.HoldModifiers(mods)
	h.tt.ClickAt(p)
	h.tt.HoldModifiers(0)
}

// bareApp is an app with no service or window: its navigation, listing and
// selection state and its clipboard, the listing sorted by name with raw as
// loaded.
func bareApp(raw ...Entry) *app {
	a := &app{appNav: newAppNav(), appListing: newAppListing(ui.TableLayout{}), appSelection: newAppSelection()}
	a.mg.clip = ui.NewSignalFunc(clipData{}, sameClip)
	a.mg.ren = newForm(renameState{})
	a.raw = raw
	return a
}

// newHarness opens acme-assets, the bucket most tests browse.
func newHarness(t *testing.T, theme string) *harness {
	t.Helper()
	h := newRawHarness(t, theme, true)
	h.a.openBucket("acme-assets")
	h.settle()
	return h
}

// settle lets background loads finish, drawing frames as results arrive.
func (h *harness) settle() {
	h.t.Helper()
	for i := 0; i < 8000; i++ { // a refused connection is retried for a few seconds
		h.turn()
		if h.a.idle() && h.a.queue.len() == 0 {
			h.playOut()
			h.turn()
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("UI never settled; loading=%v bucketsLoad=%v busyOps=%d", h.a.loadingSig.Peek(), h.a.bucketsLoadSig.Peek(), h.a.busyOps.Load())
}

// playOut lets the animations in flight come to rest: the tester's clock stands
// still unless it is moved, so a dialog that just opened would stay at the first
// frame of its entrance (transparent, scaled) for as long as the test looks at
// it. It moves the clock a frame at a time until the picture has held still for
// a few frames and nothing asks for another (a pose that only repaints asks
// for none, hence the picture). Tests that are about the motion itself
// (motion_test.go) move the clock by hand instead.
func (h *harness) playOut() {
	h.t.Helper()
	if h.a.opts.still {
		return // nothing moves: the frame the test has is the resting one
	}
	prev, still := h.sig(), 0
	for i := 0; i < 90 && (still < 3 || h.tt.FrameRequested() || h.tt.Animating()); i++ {
		h.tt.Advance(16 * time.Millisecond)
		if s := h.sig(); s != prev {
			prev, still = s, 0
		} else {
			still++
		}
	}
	h.tt.Frame() // build once more, so that what the app measured is the resting layout
}

// sig is a cheap signature of the last frame: every 61st byte of its pixels.
func (h *harness) sig() uint64 {
	pix := h.tt.Image().Pix
	sum := uint64(14695981039346656037)
	for i := 0; i < len(pix); i += 61 {
		sum = (sum ^ uint64(pix[i])) * 1099511628211
	}
	return sum
}

// waitFor draws frames until cond holds.
func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	for i := 0; i < 2500; i++ {
		h.turn()
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s; texts %q", what, h.tt.Texts())
}

func (h *harness) mustClick(text string) {
	h.t.Helper()
	h.tt.Frame()
	h.playOut() // the click lands where the latest state laid the element out, once it has settled there
	if err := h.tt.Click(text); err != nil {
		h.t.Fatalf("click %q: %v", text, err)
	}
	h.settle()
}

func (h *harness) mustHave(texts ...string) {
	h.t.Helper()
	for _, s := range texts {
		if !h.tt.HasText(s) {
			h.t.Errorf("missing text %q; have %q", s, h.tt.Texts())
		}
	}
}

func (h *harness) mustNotHave(texts ...string) {
	h.t.Helper()
	for _, s := range texts {
		if h.tt.HasText(s) {
			h.t.Errorf("unexpected text %q", s)
		}
	}
}

func (h *harness) has(key string) bool {
	_, ok := h.a.byKey[key]
	return ok
}

// count is how many of texts are exactly s.
func count(texts []string, s string) int {
	n := 0
	for _, t := range texts {
		if t == s {
			n++
		}
	}
	return n
}

// snapDir is the directory under PAIL_UI_SNAPSHOT_DIR that snapshots go to,
// joined with sub; ok is false when the variable is not set and no snapshot is
// wanted.
func snapDir(sub ...string) (dir string, ok bool) {
	base := os.Getenv("PAIL_UI_SNAPSHOT_DIR")
	if base == "" {
		return "", false
	}
	return filepath.Join(append([]string{base}, sub...)...), true
}

// writePNG writes the tester's last frame as dir/name.png.
func (h *harness) writePNG(dir, name string) {
	h.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, h.tt.Image()); err != nil {
		h.t.Fatal(err)
	}
}

// writePNGThemes draws the window in both themes and writes each frame as
// dir/<theme>/name.png.
func (h *harness) writePNGThemes(dir, name string) {
	h.t.Helper()
	was := h.a.opts.theme
	defer func() { h.a.setThemeMode(was); h.tt.Frame() }()
	for _, th := range []string{"light", "dark"} {
		h.a.setThemeMode(th)
		h.tt.Frame()
		h.tt.Frame()
		h.writePNG(filepath.Join(dir, th), name)
	}
}

// snap draws a frame and writes it as name.png when PAIL_UI_SNAPSHOT_DIR is set.
func (h *harness) snap(name string) {
	h.t.Helper()
	if dir, ok := snapDir(); ok {
		h.tt.Frame()
		h.writePNG(dir, name)
	}
}

// ---- browsing -------------------------------------------------------------------------------

func TestShellRendersKeyTexts(t *testing.T) {
	h := newRawHarness(t, "light", true)
	// The first bucket opens by itself.
	if got := h.a.scopeSig.Peek().Bucket; got != "acme-analytics" {
		t.Fatalf("first bucket not opened, scope=%+v", h.a.scopeSig.Peek())
	}
	h.mustHave(demoAccountName, "BUCKETS", "TOOLS", "acme-assets", "acme-backups", "us-west-2", "eu-west-1", "ap-southeast-2",
		"Sync jobs", "CloudFront", "Upload rules", "MIME types", "Multipart uploads", "Settings",
		"Name", "Size", "Modified", "Storage class", "README.md", "Overview", "Current folder")
	// With no task the transfers strip is not built.
	h.mustNotHave("Transfers", "0 active")
	h.mustClick("acme-assets")
	h.mustHave("assets", "website", "README.txt", "manifest.json", "Standard")
	h.snap("main-light")
	if err := h.tt.Click("acme-assets"); err != nil {
		t.Fatal(err)
	}
}

func TestDoubleClickFolderAndBreadcrumbUp(t *testing.T) {
	h := newHarness(t, "light")
	r, ok := h.tt.Find("assets")
	if !ok {
		t.Fatal("no assets row")
	}
	h.tt.ClickCount(r.Center(), 1)
	h.tt.ClickCount(r.Center(), 2)
	h.settle()
	if h.a.scopeSig.Peek().Prefix != "assets/" {
		t.Fatalf("prefix = %q, want assets/ (selected=%v)", h.a.scopeSig.Peek().Prefix, h.a.selectedKeys())
	}
	h.mustHave("images", "fonts", "video")
	h.a.openPrefix("assets/images/")
	h.settle()
	// Breadcrumb: bucket > assets > images; clicking "assets" goes up one level.
	h.mustClick("assets")
	if h.a.scopeSig.Peek().Prefix != "assets/" {
		t.Fatalf("breadcrumb click left prefix %q", h.a.scopeSig.Peek().Prefix)
	}
}

func TestBackspaceGoesUp(t *testing.T) {
	h := newHarness(t, "light")
	h.a.openPrefix("assets/images/")
	h.settle()
	h.tt.Key(0, ui.KeyBackspace)
	h.settle()
	if h.a.scopeSig.Peek().Prefix != "assets/" {
		t.Fatalf("prefix = %q after Backspace", h.a.scopeSig.Peek().Prefix)
	}
}

// One chosen file is named in the status bar; two or more have the selection
// bar, and the status bar does not say it again.
func TestMultiSelectUpdatesStatusBar(t *testing.T) {
	h := newHarness(t, "light")
	h.mustClick("README.txt")
	h.settle()
	one := h.a.rowsSig.Peek()[h.a.byKey["README.txt"]].Size
	h.mustHave("1 selected · " + humanBytes(one))
	if err := h.clickWith(ui.Shift, "manifest.json"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if n := h.a.selSet.PeekLen(); n != 2 {
		t.Fatalf("selection = %d, want 2", n)
	}
	total := one + h.a.rowsSig.Peek()[h.a.byKey["manifest.json"]].Size
	h.mustHave("2 items selected", humanBytes(total), "2 items · "+humanBytes(total))
	h.mustNotHave("2 selected · " + humanBytes(total))
	h.mustNotHave("1 selected · " + humanBytes(one))
}

func TestBigFolderPagesToTheEnd(t *testing.T) {
	h := newHarness(t, "light")
	h.env.Srv.ResetRequests()
	h.a.openPrefix("logs/access/")
	h.settle()
	if got := len(h.a.rowsSig.Peek()); got != 5000 {
		t.Fatalf("rows = %d, want 5000 (all pages loaded)", got)
	}
	pages := 0
	for _, r := range h.env.Srv.Requests() {
		if strings.Contains(r.RawQuery, "list-type=2") && strings.Contains(r.RawQuery, "logs") {
			pages++
		}
	}
	if pages < 5 {
		t.Errorf("listing used %d requests, want at least 5 pages of 1000", pages)
	}
	h.mustHave("5,000 items", "access-0000.log.gz")
	if h.tt.HasText("access-4999.log.gz") {
		t.Error("the whole 5,000-row table was built; the table is not virtualised")
	}
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.settle()
	if h.a.selSet.PeekLen() != 5000 {
		t.Errorf("select all = %d", h.a.selSet.PeekLen())
	}
	h.mustHave("5,000 items selected") // the selection bar
}

func TestStaleListingIsDiscarded(t *testing.T) {
	h := newHarness(t, "light")
	h.a.openPrefix("logs/access/")
	h.a.openPrefix("assets/") // the user moved on before the first answer
	h.settle()
	if h.a.scopeSig.Peek().Prefix != "assets/" || len(h.a.rowsSig.Peek()) != 5 {
		t.Fatalf("scope %q has %d rows; a stale page leaked in", h.a.scopeSig.Peek().Prefix, len(h.a.rowsSig.Peek()))
	}
	for _, e := range h.a.rowsSig.Peek() {
		if strings.HasPrefix(e.Key, "logs/") {
			t.Fatalf("stale entry %q", e.Key)
		}
	}
}

func TestSearchFiltersLoadedEntries(t *testing.T) {
	h := newHarness(t, "light")
	h.a.setSearch("manifest")
	h.a.rebuildRows()
	h.tt.Frame()
	if len(h.a.rowsSig.Peek()) != 1 || h.a.rowsSig.Peek()[0].Name != "manifest.json" {
		t.Fatalf("filtered rows = %v", h.a.rowsSig.Peek())
	}
	h.mustHave("1 item of")
}

func TestSortKeepsFoldersFirst(t *testing.T) {
	h := newHarness(t, "light")
	h.mustClick("Size")
	h.mustClick("Size")
	if !h.a.rowsSig.Peek()[0].Folder {
		t.Fatalf("first row after sorting by size descending is %q, folders must stay first", h.a.rowsSig.Peek()[0].Key)
	}
	last := int64(-1)
	for _, e := range h.a.rowsSig.Peek() {
		if e.Folder {
			continue
		}
		if last >= 0 && e.Size > last {
			t.Fatalf("not sorted descending: %d after %d", e.Size, last)
		}
		last = e.Size
	}
}

func TestDarkModeRenders(t *testing.T) {
	h := newHarness(t, "dark")
	if !h.tt.HasText("acme-assets") {
		t.Fatal("dark shell missing content")
	}
	h.snap("main-dark")
	// A system dark appearance also applies in "system" mode.
	s := newHarness(t, "system")
	s.tt.SetDark(true)
	s.tt.Frame()
	r, g, b, _ := s.tt.Image().At(700, 300).RGBA()
	if r>>8 > 0x40 || g>>8 > 0x40 || b>>8 > 0x40 {
		t.Errorf("system dark did not darken the main area: %x %x %x", r>>8, g>>8, b>>8)
	}
}

func TestSelectionCommandsFollowTheSelection(t *testing.T) {
	// (every tool is wired and enabled: see tools_test.go)
	h := newHarness(t, "light")
	for _, id := range []string{"copy", "cut", "paste", "rename", "download", "delete"} {
		if h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s must be disabled without a selection or clipboard", id)
		}
	}
	if !h.a.enabled(h.a.cmd("bucketsettings")) || !h.a.enabled(h.a.cmd("newbucket")) {
		t.Error("bucket commands must be enabled while a bucket is open")
	}
	h.mustClick("manifest.json")
	for _, id := range []string{"copy", "cut", "rename", "download", "delete"} {
		if !h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s must be enabled with an object selected", id)
		}
	}
	if h.a.enabled(h.a.cmd("paste")) {
		t.Error("paste needs something on the clipboard")
	}
}

func TestContextMenuFromCommandTable(t *testing.T) {
	h := newHarness(t, "light")
	if err := h.tt.RightClick("manifest.json"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	// A row's menu: what applies to it, the links folded under "Copy link",
	// none of the folder's own commands and nothing greyed out.
	menu := h.menuAll()
	for _, want := range []string{"Download", "Copy link > Copy key", "Copy link > Copy URI", "Copy link > Copy URL", "Copy link > Copy signed URL…", "Delete"} {
		if !slices.Contains(menu, want) {
			t.Errorf("context menu %q missing %q", menu, want)
		}
	}
	for _, not := range []string{"Open", "Paste", "Refresh", "Select all", "Upload files…"} {
		if slices.Contains(menu, not) {
			t.Errorf("a file's context menu %q lists %q", menu, not)
		}
	}
	for _, it := range h.a.popup.levels[0].items {
		if it.disabled {
			t.Errorf("the context menu shows %q disabled: it should leave it out", it.label)
		}
	}
	if keys := h.a.selectedKeys(); len(keys) != 1 || keys[0] != "manifest.json" {
		t.Errorf("right click did not select the row under the pointer: %v", keys)
	}
	h.snap("context-menu-light")
	h.closeMenu()
	h.settle()
	// The space under the rows: the folder's own commands.
	h.a.clearSelection()
	h.a.hoverKey = ""
	mb := &menuBuilder{}
	h.a.buildMenu(mb)
	var blank []string
	for _, it := range tidyMenu(mb.items) {
		blank = append(blank, it.label)
	}
	for _, want := range []string{"Upload files…", "New folder", "Refresh", "Select all"} {
		if !slices.Contains(blank, want) {
			t.Errorf("the blank-space menu %q misses %q", blank, want)
		}
	}
	if slices.Contains(blank, "Delete") || slices.Contains(blank, "Download") {
		t.Errorf("the blank-space menu %q offers commands for rows", blank)
	}
}
func TestBucketListErrorHasRetry(t *testing.T) {
	h := newRawHarness(t, "light", true)
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "Access Denied"}
		}
		return nil
	})
	h.a.loadBuckets(false)
	h.settle()
	h.mustHave("Access denied", "Retry")
	h.env.Srv.Inject(nil)
	h.mustClick("Retry")
	h.mustHave("acme-assets")
	h.mustNotHave("Access denied")
}

func TestListErrorShowsRetry(t *testing.T) {
	h := newHarness(t, "light")
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type=2") && strings.Contains(r.URL.RawQuery, "reports") {
			return &s3test.Fault{Status: 404, Code: "NoSuchBucket", Message: "gone"}
		}
		return nil
	})
	h.a.openPrefix("reports/")
	h.settle()
	h.mustHave("Could not list acme-assets", "Not found", "Retry")
	h.env.Srv.Inject(nil)
	h.mustClick("Retry")
	h.mustHave("customers-export.csv")
}

// idle reports whether no background request is in flight.
func (a *app) idle() bool {
	return !a.bucketsLoadSig.Peek() && !a.loadingSig.Peek() &&
		(!a.delOpenSig.Peek() || a.del.st.Peek().state != delCounting) && !a.af.busy() && !a.folderDlg.st.Peek().busy && a.busyOps.Load() == 0 && !a.vu.busyNow()
}

// busyNow reports whether a vault dialog waits on the service (idle).
func (v *vaultUI) busyNow() bool {
	return v.create.busy() || v.unlock.busy() || v.change.busy() || v.toKeychain.busy() || v.reset.busy()
}

// Take a real UI completion out of the queue so the test chooses its order.
func nextCompletion(t *testing.T, a *app) func() {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if f, ok := a.queue.pop(); ok {
			return f
		}
	}
	t.Fatal("missing UI completion")
	return nil
}

// hasExactText reports whether an element shows exactly s; HasText also matches
// inside longer texts, such as a toast that names the bucket.
func (h *harness) hasExactText(s string) bool {
	h.t.Helper()
	h.tt.Frame()
	return slices.Contains(h.tt.Texts(), s)
}

// busy reports whether a save or a test is running.
func (f *acctForm) busy() bool { return f.now().busy() }

// pop takes the oldest closure alone (tests choose the order of completions).
func (q *uiQueue) pop() (func(), bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.fns) == 0 {
		return nil, false
	}
	fn := q.fns[0]
	q.fns[0] = nil
	q.fns = q.fns[1:]
	if len(q.fns) == 0 {
		q.fns = nil
	}
	return fn, true
}

// len is how many closures wait.
func (q *uiQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.fns)
}
