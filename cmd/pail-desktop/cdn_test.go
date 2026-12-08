package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

const testCDN = "https://s3-cdn.example.com"

// setCDN stores the CDN settings on the demo account and refreshes the app's
// account list, as the account dialog does.
func (h *harness) setCDN(cdn string, buckets ...string) {
	h.t.Helper()
	ac := h.env.Svc.Accounts()[0]
	ac.CDNURL, ac.CDNBuckets = cdn, buckets
	if _, err := h.env.Svc.SaveAccount(ac, nil); err != nil {
		h.t.Fatal(err)
	}
	h.a.refreshAccounts()
	h.settle()
}

// opener swaps in an injected URL opener and returns the channel it reports to.
func (h *harness) opener() chan string {
	ch := make(chan string, 4)
	h.a.openURL = func(u string) error { ch <- u; return nil }
	return ch
}

func (h *harness) runCmd(id string) {
	h.t.Helper()
	h.a.run(id, "test")
	h.tt.Frame()
	time.Sleep(150 * time.Millisecond) // past the double-delivery guard
}

func TestCDNInspectorRowCopyAndOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	opened := h.opener()
	h.mustClick("manifest.json")
	h.mustNotHave("CDN URL") // not configured yet

	h.setCDN(testCDN)
	h.mustHave("CDN URL", testCDN+"/acme-assets/manifest.json")
	h.snapBoth("cdn-inspector")

	h.mustClick("Copy CDN URL")
	h.waitFor("clipboard", func() bool { return h.tt.Clipboard() == testCDN+"/acme-assets/manifest.json" })
	h.waitToast("CDN URL copied")

	h.mustClick("Open CDN URL")
	select {
	case u := <-opened:
		if u != testCDN+"/acme-assets/manifest.json" {
			t.Errorf("opened %q", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Open CDN URL opened nothing")
	}
}

func TestCDNOpenFailureIsReported(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openURL = func(string) error { return fmt.Errorf("no browser") }
	h.setCDN(testCDN)
	h.mustClick("manifest.json")
	h.mustClick("Open CDN URL")
	h.waitToast("Could not open the link: no browser")
}

func TestCDNCommandsFollowTheSelection(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	opened := h.opener()
	h.setCDN(testCDN)

	// Nothing selected: both are visible for this bucket but disabled.
	for _, id := range []string{"copycdn", "opencdn"} {
		if h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s enabled without a selection", id)
		}
	}
	// A folder alone has no CDN link.
	h.mustClick("assets")
	for _, id := range []string{"copycdn", "opencdn"} {
		if h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s enabled for a folder", id)
		}
	}

	// One object: copy and open work.
	h.mustClick("manifest.json")
	h.runCmd("copycdn")
	if got := h.tt.Clipboard(); got != testCDN+"/acme-assets/manifest.json" {
		t.Errorf("copycdn copied %q", got)
	}
	h.runCmd("opencdn")
	select {
	case u := <-opened:
		if u != testCDN+"/acme-assets/manifest.json" {
			t.Errorf("opencdn opened %q", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("opencdn opened nothing")
	}

	// Several objects plus a folder: the objects' links, newline-joined; open is single only.
	h.mustClick("assets")
	h.tt.HoldModifiers(ui.Cmd)
	_ = h.tt.Click("manifest.json")
	_ = h.tt.Click("README.txt")
	h.tt.HoldModifiers(0)
	h.settle()
	if n := h.a.selSet.Len(); n != 3 {
		t.Fatalf("selection = %d, want 3 (%v)", n, h.a.selectedKeys())
	}
	if h.a.enabled(h.a.cmd("opencdn")) {
		t.Error("opencdn enabled for several rows")
	}
	h.runCmd("copycdn")
	want := testCDN + "/acme-assets/manifest.json\n" + testCDN + "/acme-assets/README.txt"
	if got := h.tt.Clipboard(); got != want {
		t.Errorf("multi copy = %q, want %q", got, want)
	}
	h.waitToast("2 CDN URLs copied")
}

func TestCDNContextMenuAndBucketFilter(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	menuOf := func() []string {
		t.Helper()
		if err := h.tt.RightClick("manifest.json"); err != nil {
			t.Fatal(err)
		}
		h.tt.Frame()
		m := h.menuAll()
		h.closeMenu()
		h.settle()
		return m
	}
	if m := menuOf(); slices.Contains(m, "Copy link > Copy CDN URL") || slices.Contains(m, "Open CDN URL") {
		t.Errorf("CDN items without a CDN: %q", m)
	}

	h.setCDN(testCDN)
	m := menuOf()
	if missing := menuHas(m, "Copy link > Copy URL", "Copy link > Copy CDN URL", "Open CDN URL"); len(missing) > 0 {
		t.Errorf("context menu %q misses %q", m, missing)
	}

	// Limited to another bucket: nothing for this one.
	h.setCDN(testCDN, "other-bucket")
	if m := menuOf(); slices.Contains(m, "Copy link > Copy CDN URL") || slices.Contains(m, "Open CDN URL") {
		t.Errorf("CDN items for a filtered-out bucket: %q", m)
	}
	h.mustClick("manifest.json")
	h.mustNotHave("CDN URL")
	for _, id := range []string{"copycdn", "opencdn"} {
		if h.a.enabled(h.a.cmd(id)) {
			t.Errorf("%s enabled for a filtered-out bucket", id)
		}
	}

	// Listing this bucket brings it back.
	h.setCDN(testCDN, "other-bucket", bkt)
	h.mustClick("manifest.json")
	h.mustHave("CDN URL")
}

func TestCDNContextMenuChoose(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.setCDN("https://{bucket}.cdn.example.com/{key}")
	h.rightClickChoose("manifest.json", "Copy link", "Copy CDN URL")
	if got := h.tt.Clipboard(); got != "https://acme-assets.cdn.example.com/manifest.json" {
		t.Errorf("copied %q", got)
	}
}

func TestSignedURLDialogCopiesTheCDNURLWhenConfigured(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	h.a.run("copysigned", "test")
	h.settle()
	h.mustClick("Generate")
	h.waitFor("signed url shown", func() bool { return len(h.a.objOps.sg.data().res) == 1 })
	h.mustHave("Copy public URL")
	h.mustNotHave("Copy CDN URL")
	h.mustClick("Close")

	h.setCDN(testCDN)
	h.a.setInspectorOpen(false) // its own Copy CDN URL button would be found first
	h.a.run("copysigned", "test")
	h.settle()
	h.mustClick("Generate")
	h.waitFor("signed url shown", func() bool { return len(h.a.objOps.sg.data().res) == 1 })
	h.mustHave("Copy CDN URL")
	h.mustNotHave("Copy public URL")
	h.mustClick("Copy CDN URL")
	h.waitFor("clipboard", func() bool { return h.tt.Clipboard() == testCDN+"/acme-assets/manifest.json" })
}

func TestUploadToastOffersTheCDNLinkForOneFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.setCDN(testCDN)
	p := writeTemp(t, "hello cdn+1.txt", []byte("hi"))
	h.a.uploadPaths([]string{p})
	h.waitTask("Upload hello cdn+1.txt", core.StatusSucceeded)
	h.waitFor("toast action", func() bool { return h.tt.HasText("Copy CDN link") })
	h.mustClick("Copy CDN link")
	want := testCDN + "/acme-assets/hello%20cdn%2B1.txt"
	h.waitFor("clipboard", func() bool { return h.tt.Clipboard() == want })
}

func TestUploadToastHasNoCDNActionForSeveralFilesOrNoCDN(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	a := writeTemp(t, "one.txt", []byte("1"))
	b := writeTemp(t, "two.txt", []byte("2"))

	// Several files with a CDN: plain toast.
	h.setCDN(testCDN)
	h.a.uploadPaths([]string{a, b})
	h.waitTask("Upload one.txt", core.StatusSucceeded)
	h.waitTask("Upload two.txt", core.StatusSucceeded)
	h.waitToast("Uploaded 2 files")
	h.mustNotHave("Copy CDN link")

	// One file without a CDN: plain toast.
	h.setCDN("")
	c := writeTemp(t, "three.txt", []byte("3"))
	h.a.uploadPaths([]string{c})
	h.waitTask("Upload three.txt", core.StatusSucceeded)
	h.waitToast("Uploaded 1 file")
	h.mustNotHave("Copy CDN link")
}

// ---- account dialog ----------------------------------------------------------------------------

func TestAccountDialogCDNFieldsSaveAndFill(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(true)
	h.settle()
	h.mustHave("CDN URL", "CDN buckets")
	h.a.af.update(func(f *acctState) { f.cdnURL, f.cdnBuckets = testCDN, "acme-assets, acme-backups" })
	h.settle()
	h.snapBoth("cdn-account-dialog")
	h.a.af.update(func(f *acctState) { f.cdnURL = " " + testCDN + "/ " })
	h.a.af.update(func(f *acctState) { f.cdnBuckets = "acme-assets, acme-backups ,,acme-assets" })
	h.mustClick("Save")
	h.waitFor("saved", func() bool { return !h.a.afOpenSig.Peek() && h.env.Svc.Accounts()[0].CDNURL != "" })
	got := h.env.Svc.Accounts()[0]
	if got.CDNURL != testCDN || strings.Join(got.CDNBuckets, ",") != "acme-assets,acme-backups" {
		t.Fatalf("saved %q %q", got.CDNURL, got.CDNBuckets)
	}
	h.waitFor("buckets reloaded", func() bool { return len(h.a.bucketsSig.Peek()) == len(demoBuckets) && h.a.bucketsErrSig.Peek() == "" })

	// Editing again shows the stored values; clearing them removes the CDN.
	h.a.openAccountForm(true)
	h.settle()
	if h.a.af.now().cdnURL != testCDN || h.a.af.now().cdnBuckets != "acme-assets, acme-backups" {
		t.Fatalf("form %q %q", h.a.af.now().cdnURL, h.a.af.now().cdnBuckets)
	}
	h.a.af.update(func(f *acctState) { f.cdnURL, f.cdnBuckets = "", "" })
	h.mustClick("Save")
	h.waitFor("cleared", func() bool { return !h.a.afOpenSig.Peek() && h.env.Svc.Accounts()[0].CDNURL == "" })
	if b := h.env.Svc.Accounts()[0].CDNBuckets; len(b) != 0 {
		t.Errorf("buckets not cleared: %q", b)
	}
}

func TestAccountDialogCDNValidation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(true)
	h.settle()
	h.a.af.update(func(f *acctState) { f.cdnURL = "ftp://cdn.example.com" })
	h.a.af.update(func(f *acctState) { f.cdnBuckets = "Not_A_Bucket" })
	h.mustClick("Save")
	h.mustHave("CDN URL must be an http(s) URL without credentials, query or fragment")
	h.mustHave("Not_A_Bucket: bucket name")
	h.snapBoth("cdn-account-dialog-errors")
	if !h.a.afOpenSig.Peek() || h.env.Svc.Accounts()[0].CDNURL != "" {
		t.Fatal("an invalid CDN was saved")
	}

	h.a.af.update(func(f *acctState) { f.cdnURL, f.cdnBuckets = "https://{bucket}.cdn.example.com", "" })
	h.settle()
	h.mustHave("CDN URL template with {bucket} must also contain {key}")
	h.mustNotHave("Not_A_Bucket")
	h.a.af.update(func(f *acctState) { f.cdnURL = "https://{bucket}.cdn.example.com/{key}" })
	h.settle()
	h.mustNotHave("must also contain")
	h.mustClick("Save")
	h.waitFor("saved", func() bool { return !h.a.afOpenSig.Peek() })
	if got := h.env.Svc.Accounts()[0].CDNURL; got != "https://{bucket}.cdn.example.com/{key}" {
		t.Errorf("saved template %q", got)
	}
}

// Only a web address launches the browser: whatever else the link holds (a
// file, a script, another program, credentials, no host) is refused with a
// toast and nothing is opened.
func TestOpenExternalRefusesWhatIsNotAWebAddress(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"file:///C:/Windows/System32/calc.exe", "javascript:alert(1)", "ms-msdt:/id", "https://", "https:///path", "https://user:pw@cdn.example.com/k", "cdn.example.com/k", "http://%zz/", ""} {
		if checkWebURL(u) == nil {
			t.Errorf("%q passes as a web address", u)
		}
	}
	for _, u := range []string{"https://cdn.example.com/k", "http://localhost:9000/b/k", "HTTPS://CDN.example.com/a%20b"} {
		if err := checkWebURL(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	h := newHarness(t, "light")
	opened := h.opener()
	h.a.openExternal("file:///etc/passwd")
	h.waitToast("Could not open the link: not a web address")
	select {
	case u := <-opened:
		t.Fatalf("opened %q", u)
	case <-time.After(200 * time.Millisecond):
	}
}
