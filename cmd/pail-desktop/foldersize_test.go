package main

import (
	"bytes"
	"github.com/egoist/mygo/ui"
	"image/png"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo"
)

const sizeBkt = "acme-assets"

// seedSizes puts a folder "fs/" with two sub-folders into the browsed bucket
// and opens it.
func (h *harness) seedSizes() {
	h.t.Helper()
	for k, n := range map[string]int{
		"fs/alpha/1.bin":     1024,
		"fs/alpha/sub/2.bin": 2048,
		"fs/beta/3.bin":      10 * 1024,
		"fs/top.txt":         7,
	} {
		h.env.Srv.PutObject(sizeBkt, k, make([]byte, n), "", nil)
	}
	h.a.openPrefix("fs/")
	h.settle()
}

// failListing denies the flat listings of prefix, as a folder size makes them;
// the table's own listings (with a delimiter) go through.
func failListing(prefix string) func(*http.Request) *s3test.Fault {
	return func(r *http.Request) *s3test.Fault {
		q := r.URL.Query()
		if r.Method == http.MethodGet && q.Has("list-type") && q.Get("prefix") == prefix && q.Get("delimiter") == "" {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "listing denied"}
		}
		return nil
	}
}

func (h *harness) sizeState(folder string) int {
	if fs := h.a.folderSizeOf(folder); fs != nil {
		return fs.state
	}
	return -1
}

func TestFolderSizesAreCalculatedOnRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.seedSizes()
	// Nothing is listed below a folder until asked: its Size shows a dash.
	if h.sizeState("fs/alpha/") != -1 || h.sizeState("fs/beta/") != -1 {
		t.Fatal("a folder was sized without being asked")
	}
	h.mustHave("–", "7 B")

	// The folder's context menu sizes that folder only.
	h.rightClickChoose("alpha", "Calculate size")
	h.waitFor("alpha sized", func() bool { return h.sizeState("fs/alpha/") == sizeReady })
	h.settle()
	if fs := h.a.folderSizeOf("fs/alpha/"); fs.est != (core.Estimate{Objects: 2, Bytes: 3072}) {
		t.Fatalf("alpha: %+v", fs.est)
	}
	h.mustHave("3.0 KB")
	if h.sizeState("fs/beta/") != -1 {
		t.Fatal("beta was sized with alpha")
	}
	// A folder already sized can be calculated again, a file never.
	h.a.setSingle("fs/alpha/")
	if !h.a.enabled(h.a.cmd("foldersize")) {
		t.Fatal("Calculate size is disabled for a sized folder")
	}
	h.a.setSingle("fs/top.txt")
	if h.a.enabled(h.a.cmd("foldersize")) {
		t.Fatal("Calculate size is enabled for a file")
	}

	// The toolbar command sizes every folder shown.
	h.runCmd("foldersizes")
	h.settle()
	if h.sizeState("fs/beta/") != sizeReady {
		t.Fatalf("beta: state %d", h.sizeState("fs/beta/"))
	}
	h.mustHave("10.0 KB")
	if !h.a.enabled(h.a.cmd("foldersizes")) {
		t.Fatal("Calculate folder sizes is disabled with every folder sized")
	}

	// Folders sort by their size among themselves, still before the files.
	h.a.sortBySig.Set([]ui.SortOrder{{Column: "size", Descending: true}})
	h.a.rebuildRows()
	var order []string
	for _, e := range h.a.rowsSig.Peek() {
		order = append(order, e.Key)
	}
	if !slices.Equal(order, []string{"fs/beta/", "fs/alpha/", "fs/top.txt"}) {
		t.Fatalf("size order %v", order)
	}

	// Browsing elsewhere keeps the sizes; a refresh drops them.
	h.a.openPrefix("fs/alpha/")
	h.settle()
	h.a.up()
	h.settle()
	if h.sizeState("fs/alpha/") != sizeReady {
		t.Fatal("sizes were dropped by navigation")
	}
	h.runCmd("refresh")
	h.settle()
	if h.sizeState("fs/alpha/") != -1 || h.sizeState("fs/beta/") != -1 {
		t.Fatal("a refresh kept sizes that may be out of date")
	}
}

// A folder can change outside Pail, which nothing in the table shows; the
// commands must stay available after a size is known so it can be measured
// again.
func TestFolderSizeCanBeCalculatedAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.seedSizes()
	h.a.setSingle("fs/alpha/")
	h.runCmd("foldersize")
	h.settle()
	if fs := h.a.folderSizeOf("fs/alpha/"); fs.state != sizeReady || fs.est != (core.Estimate{Objects: 2, Bytes: 3072}) {
		t.Fatalf("first: %+v", fs)
	}

	// Two folders change behind the app's back; the old sizes stay shown.
	h.env.Srv.PutObject(sizeBkt, "fs/alpha/new.bin", make([]byte, 4096), "", nil)
	h.env.Srv.PutObject(sizeBkt, "fs/beta/4.bin", make([]byte, 2048), "", nil)
	if !h.a.enabled(h.a.cmd("foldersize")) {
		t.Fatal("Calculate size is disabled for a sized folder")
	}
	if fs := h.a.folderSizeOf("fs/alpha/"); fs == nil || fs.state != sizeReady || fs.est.Bytes != 3072 {
		t.Fatalf("alpha before: %+v", fs)
	}

	// The context menu measures that folder again.
	h.rightClickChoose("alpha", "Calculate size")
	h.waitFor("alpha measured again", func() bool {
		fs := h.a.folderSizeOf("fs/alpha/")
		return fs != nil && fs.state == sizeReady && fs.est.Bytes == 3072+4096
	})
	if fs := h.a.folderSizeOf("fs/alpha/"); fs.est.Objects != 3 {
		t.Fatalf("alpha: %+v", fs.est)
	}

	// While a folder is being measured, asking again would change nothing.
	setState := func(state int) {
		s := h.a.scopeSig.Peek()
		id := sizeKey(s.AccountID, s.Bucket, "fs/alpha/")
		h.a.sizes.Update(func(sz *folderSizes) {
			fs := sz.by[id]
			fs.state = state
			sz.by[id] = fs
		})
	}
	setState(sizeRunning)
	h.a.setSingle("fs/alpha/")
	if h.a.enabled(h.a.cmd("foldersize")) {
		t.Fatal("Calculate size is enabled for a folder being measured")
	}
	setState(sizeReady)

	// The toolbar command measures every folder shown again, sized or not.
	h.runCmd("foldersizes")
	h.settle()
	for key, want := range map[string]core.Estimate{
		"fs/alpha/": {Objects: 3, Bytes: 3072 + 4096},
		"fs/beta/":  {Objects: 2, Bytes: 10*1024 + 2048},
	} {
		if got := h.a.folderSizeOf(key); got == nil || got.state != sizeReady || got.est != want {
			t.Fatalf("%s: %+v, want %+v", key, got, want)
		}
	}
}

func TestFolderSizesGoStaleWithChangesAboveAndBelow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.seedSizes()
	h.runCmd("foldersizes")
	h.settle()
	// A change inside fs/alpha/sub/ makes fs/alpha/ (above it) wrong, not fs/beta/.
	sub := h.a.scopeSig.Peek()
	sub.Prefix = "fs/alpha/sub/"
	h.a.dropSizes(sub)
	if h.sizeState("fs/alpha/") != -1 || h.sizeState("fs/beta/") != sizeReady {
		t.Fatalf("alpha %d beta %d", h.sizeState("fs/alpha/"), h.sizeState("fs/beta/"))
	}
	// Another bucket's change touches none of them.
	other := h.a.scopeSig.Peek()
	other.Bucket, other.Prefix = "elsewhere", ""
	h.a.dropSizes(other)
	if h.sizeState("fs/beta/") != sizeReady {
		t.Fatal("a change in another bucket dropped a size")
	}
}

func TestFolderSizeFailureIsShownAndCanBeRetried(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.seedSizes()
	h.env.Srv.Inject(failListing("fs/beta/"))
	h.a.setSingle("fs/beta/")
	h.runCmd("foldersize")
	h.settle()
	if h.sizeState("fs/beta/") != sizeFailed {
		t.Fatalf("state %d", h.sizeState("fs/beta/"))
	}
	h.mustHave("Failed")
	h.env.Srv.Inject(nil)
	if !h.a.enabled(h.a.cmd("foldersize")) {
		t.Fatal("a failed size cannot be asked for again")
	}
	h.runCmd("foldersize")
	h.settle()
	if h.sizeState("fs/beta/") != sizeReady {
		t.Fatalf("retry: state %d", h.sizeState("fs/beta/"))
	}
}

func TestTrayStatusFollowsTransfers(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	trayStatus := func(ts []Task, gs []core.GroupProgress) string {
		h.setView(ts, gs)
		return h.a.trayStatus()
	}
	if got := trayStatus(nil, nil); got != "No transfers in progress" {
		t.Fatalf("idle: %q", got)
	}
	running := []Task{
		{ID: "1", Kind: core.KindUpload, Status: core.StatusRunning, BytesTotal: 200, BytesDone: 50},
		{ID: "2", Kind: core.KindDownload, Status: core.StatusRunning, BytesTotal: 200, BytesDone: 50},
	}
	if got := trayStatus(running, nil); got != "2 transfers · 25%" {
		t.Fatalf("running: %q", got)
	}
	if got := trayStatus([]Task{{ID: "1", Kind: core.KindUpload, Status: core.StatusQueued}}, nil); got != "1 transfer in progress" {
		t.Fatalf("queued: %q", got)
	}
	if got := trayTitle(mygo.ProgressBar{State: mygo.ProgressNormal, Value: 0.07}); got != "  7%" {
		t.Fatalf("title %q", got)
	}
	if got := trayTitle(mygo.ProgressBar{State: mygo.ProgressNormal, Value: 1}); got != "100%" {
		t.Fatalf("title %q", got)
	}
	if trayTitle(mygo.ProgressBar{}) != "" {
		t.Fatal("a title without transfers")
	}
}

// The icon keeps one ID across launches (where the user put it, whether it
// shows) and draws its title monospaced, so the macOS item keeps its width
// whatever the digits are; the title is then padded with ordinary spaces.
func TestTrayOptionsKeepTheIconsPlaceAndWidth(t *testing.T) {
	t.Parallel()
	o := trayOptions(nil, true, nil)
	if o.ID != "pail" {
		t.Errorf("the icon's ID is %q, want the released \"pail\"", o.ID)
	}
	if !o.MonospacedTitle {
		t.Error("the title is not monospaced: the macOS item would change width")
	}
	for _, v := range []float64{0, 0.07, 0.42, 1} {
		got := trayTitle(mygo.ProgressBar{State: mygo.ProgressNormal, Value: v})
		if n := len([]rune(got)); n != 4 || strings.ContainsRune(got, ' ') {
			t.Errorf("title %q for %v: want 4 characters padded with ordinary spaces", got, v)
		}
	}
}

func TestTrayGlyphIsATemplate(t *testing.T) {
	t.Parallel()
	img, err := png.Decode(bytes.NewReader(trayGlyph(32)))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("size %v", b)
	}
	opaque := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a > 0 && (r|g|bl) != 0 {
				t.Fatalf("(%d,%d) is not black: a template is black and alpha", x, y)
			}
			if a == 0xffff {
				opaque++
			}
		}
	}
	// The corners are clear, the three strata are drawn, and the gaps between
	// them stay clear at the 16px the taskbar shows.
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatal("corner drawn")
	}
	if opaque < 300 {
		t.Fatalf("only %d opaque pixels", opaque)
	}
	small, _ := png.Decode(bytes.NewReader(trayGlyph(16)))
	for _, y := range []int{5, 9} { // the gaps between the bars, at 16px
		if _, _, _, a := small.At(8, y).RGBA(); a > 0x4000 {
			t.Fatalf("gap at y=%d is filled (alpha %d)", y, a)
		}
	}
}

func TestToastsBecomeNotificationsWhileTheWindowIsHidden(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	var sent []string
	shown := false
	h.a.tray.visible = func() bool { return shown }
	h.a.tray.notify = func(msg string) { sent = append(sent, msg) }
	h.a.toast("Uploaded 3 files")
	h.tt.Frame()
	if len(sent) != 1 || h.tt.HasText("Uploaded 3 files") {
		t.Fatalf("hidden: sent %q texts %q", sent, h.tt.Texts())
	}
	shown = true
	h.a.toast("Key copied")
	h.tt.Frame()
	if len(sent) != 1 || !h.tt.HasText("Key copied") {
		t.Fatalf("shown: sent %q texts %q", sent, h.tt.Texts())
	}
}

func TestTraySettingIsSavedAndApplied(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if !h.a.tray.on {
		t.Fatal("the icon is off by default")
	}
	var applied []bool
	h.a.tray.set = func(on bool) { applied = append(applied, on) }
	h.a.openTool("settings")
	h.settle()
	label := "Show in notification area"
	if runtime.GOOS == "darwin" {
		label = "Show in menu bar"
	}
	h.mustHave(label)
	h.a.setTrayShown(false)
	h.settle()
	if h.a.tray.on || !slices.Equal(applied, []bool{false}) || !h.a.svc.Settings().HideTrayIcon {
		t.Fatalf("on=%v applied=%v saved hide=%v", h.a.tray.on, applied, h.a.svc.Settings().HideTrayIcon)
	}
	h.a.setTrayShown(true)
	h.settle()
	if !h.a.tray.on || h.a.svc.Settings().HideTrayIcon {
		t.Fatal("turning it back on was not saved")
	}
}

func TestCloseQuitsWhenIdleOnlyIfAsked(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if !h.a.closeHides() {
		t.Fatal("closing hides to the tray by default")
	}
	h.a.setQuitWhenIdle(true)
	h.settle()
	if !h.a.svc.Settings().QuitWhenIdle {
		t.Fatal("the choice was not saved")
	}
	if h.a.closeHides() {
		t.Fatal("an idle window should quit on close")
	}
	h.a.tasks = []Task{{ID: "1", Kind: core.KindUpload, Status: core.StatusRunning}}
	if !h.a.closeHides() {
		t.Fatal("a running transfer must keep Pail in the tray")
	}
	h.a.tasks = nil
	h.a.tray.on = false
	h.a.tray.quitIdle = false
	if h.a.closeHides() {
		t.Fatal("without the icon closing quits")
	}
}

func TestTrayUploadAvailabilityFollowsNavigation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openTool("settings")
	h.settle()
	calls, enabled := 0, false
	h.a.tray.refresh = func(string) { calls++; enabled = h.a.enabled(h.a.cmd("upload.files")) }
	h.a.syncTray()
	h.a.openBucket(bkt)
	h.settle()
	if calls != 2 || !enabled {
		t.Fatalf("tray stayed disabled after navigation: refreshes=%d enabled=%v", calls, enabled)
	}
	h.a.syncTray()
	if calls != 2 {
		t.Error("unchanged menu was needlessly refreshed")
	}
	h.a.openTool("settings")
	h.settle()
	if calls != 3 || enabled {
		t.Fatalf("tray stayed enabled outside browser: refreshes=%d enabled=%v", calls, enabled)
	}
}
