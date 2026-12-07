package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/cloud"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

func (h *harness) openToolView(id string) {
	h.t.Helper()
	h.tt.Frame() // the first frame enables the tool commands
	h.a.run("tool."+id, "test")
	h.settle()
	if h.a.tool != id {
		h.t.Fatalf("tool %q did not open (tool=%q)", id, h.a.tool)
	}
}

// openCloudFront opens the CloudFront tool for an AWS account whose API is
// the returned fake, and waits for its distributions.
func (h *harness) openCloudFront() *fakeCF {
	h.t.Helper()
	fake := &fakeCF{}
	h.a.tl.cf.api = fake
	h.a.accounts = []Account{{ID: "aws1", Name: "Production AWS", Provider: core.ProviderAWS}}
	h.a.accountID = "aws1"
	h.a.scope = Scope{AccountID: "aws1", Bucket: "acme-assets"}
	h.a.notifyNav()
	h.openToolView("cloudfront")
	h.waitFor("distributions", func() bool { return len(h.a.tl.cf.invs) == 1 })
	return fake
}

// openAdvancedAccountForm opens the add-account dialog for an S3-compatible
// service with its advanced fields shown.
func (h *harness) openAdvancedAccountForm() {
	h.t.Helper()
	h.a.openAccountForm(false)
	h.a.af.update(func(f *acctState) { f.provider = 1 })
	h.a.af.update(func(f *acctState) { f.advanced = true })
	h.a.notifyDlg()
	h.settle()
}

func TestToolsAreEnabledAndOpenFromTheSidebar(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.tt.Frame()
	for _, id := range []string{"sync", "cloudfront", "rules", "mime", "multipart", "settings"} {
		if !h.a.enabled(h.a.cmd("tool." + id)) {
			t.Errorf("tool %s is disabled", id)
		}
	}
	h.mustClick("Upload rules")
	if h.a.tool != "rules" {
		t.Fatalf("clicking Upload rules opened %q", h.a.tool)
	}
	// No rule yet: one empty state, and no editor footer to manage secrets or save.
	h.mustHave("No upload rules", "Add rule", "Test")
	h.mustNotHave("Manage secrets…", "Save", "No rule selected")
	h.mustClick("Back")
	if h.a.tool != "" {
		t.Fatal("Back did not close the tool")
	}
}

// ---- upload rules ---------------------------------------------------------------------------

func TestRulesEditReorderSaveAndDraftResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("rules")
	rs := &h.a.tl.rules

	h.a.rulesAdd()
	rs.form.name, rs.form.key = "Images", "*.png"
	rs.form.headers = []ruleKV{{"Cache-Control", "max-age=60"}}
	rs.form.meta = []ruleKV{{"owner", "web"}}
	rs.form.class = "STANDARD_IA"
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	h.a.rulesAdd()
	rs.form.name, rs.form.key = "Logs", "logs/*"
	rs.form.comp, rs.form.level = "gzip", "6"
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	h.a.rulesMove(-1) // Logs first
	h.settle()
	if !rs.dirty() || len(rs.draft) != 2 || rs.draft[0].Name != "Logs" || rs.draft[1].Name != "Images" {
		t.Fatalf("draft after reorder: %+v dirty=%v", rs.draft, rs.dirty())
	}
	h.mustHave("Logs", "Images", "*.png", "Headers · STANDARD_IA", "GZIP 6")
	if len(h.a.svc.UploadRules()) != 0 {
		t.Fatal("editing must not save")
	}

	// The draft result evaluates the unsaved list.
	rs.testBucket, rs.testKey = "acme-assets", "hero.png"
	setSig(&rs.testBucketSig, rs.testBucket)
	setSig(&rs.testKeySig, rs.testKey)
	rs.bump()
	h.tt.Frame()
	want, ok := rs.draftResult()
	if !ok || !strings.Contains(want, "Cache-Control: max-age=60") || !strings.Contains(want, "STANDARD_IA") || !strings.Contains(want, "meta owner=web") {
		t.Fatalf("draft result = %q", want)
	}
	h.mustHave("Draft result", want)
	rs.testKey = "logs/a.txt"
	if got, _ := rs.draftResult(); !strings.Contains(got, "GZIP level 6") {
		t.Errorf("draft result for logs = %q", got)
	}
	h.snap("rules-editor-light")

	h.mustClick("Save")
	h.waitFor("rules saved", func() bool { return len(h.a.svc.UploadRules()) == 2 })
	h.settle()
	saved := h.a.svc.UploadRules()
	if saved[0].Name != "Logs" || saved[0].Compression == nil || saved[0].Compression.Method != "gzip" || saved[0].Compression.Level != 6 {
		t.Errorf("first saved rule = %+v", saved[0])
	}
	if saved[1].Headers["Cache-Control"] != "max-age=60" || saved[1].StorageClass != "STANDARD_IA" || saved[1].Metadata["owner"] != "web" {
		t.Errorf("second saved rule = %+v", saved[1])
	}
	if rs.dirty() {
		t.Error("still dirty after saving")
	}

	// Revert drops edits.
	rs.form.name = "Renamed"
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	if !rs.dirty() {
		t.Fatal("edit did not make the draft dirty")
	}
	h.mustClick("Revert")
	if rs.dirty() || rs.form.name != "Logs" {
		t.Errorf("revert left name %q dirty=%v", rs.form.name, rs.dirty())
	}

	// A rule the service rejects shows its error and saves nothing.
	rs.form.headers = []ruleKV{{"Expires", "tomorrow"}}
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	if rs.problem() == "" {
		t.Fatal("bad Expires was not flagged")
	}
	h.mustHave(rs.problem())
	h.mustClick("Save")
	h.waitFor("save error", func() bool { return rs.err != "" })
	if got := h.a.svc.UploadRules()[0]; got.Headers != nil {
		t.Errorf("invalid rule saved: %+v", got)
	}

	// Duplicate and delete, then the switch disables a rule.
	h.a.rulesRevert()
	h.a.rulesDuplicate()
	if len(rs.draft) != 3 || rs.draft[1].Name != "Logs copy" || rs.sel != 1 {
		t.Fatalf("duplicate: sel=%d %+v", rs.sel, rs.draft)
	}
	h.a.rulesDelete()
	if len(rs.draft) != 2 || rs.sel != 1 {
		t.Fatalf("delete: sel=%d len=%d", rs.sel, len(rs.draft))
	}
}

func TestSecretsAddDeleteAndReferenceSelect(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("rules")
	h.a.rulesAdd()
	h.settle()
	h.mustClick("Manage secrets…")
	h.mustHave("Secrets", "No secrets yet", "Done")
	s := h.a.tl.secrets.st()
	s.Update(func(f *secretsForm) { f.name, f.value = "backup-zip", "p4ss" })
	h.a.notifyDlg()
	h.snap("secrets-dialog-light")
	h.mustClick("Add")
	h.waitFor("secret saved", func() bool { return slices.Contains(h.a.svc.SecretRefs(), "backup-zip") })
	h.settle()
	h.mustHave("backup-zip")
	if f := s.Peek(); f.name != "" || f.value != "" {
		t.Error("the fields were not cleared after adding")
	}
	// An empty value is refused before the service is asked.
	s.Update(func(f *secretsForm) { f.name = "x" })
	h.a.notifyDlg()
	h.mustClick("Add")
	if f := s.Peek(); f.err != "Enter a value" {
		t.Errorf("error = %q", f.err)
	}
	// The reference is offered to rules.
	if got := h.a.refChoices("Choose…", ""); len(got) != 2 || got[1].Value != "backup-zip" {
		t.Errorf("ref choices = %+v", got)
	}

	h.mustClick("Delete backup-zip")
	if !h.a.confirm.open || h.a.confirm.title != "Delete secret?" {
		t.Fatalf("confirm = %+v", h.a.confirm)
	}
	h.mustHave("Delete secret?", "backup-zip")
	if len(h.a.svc.SecretRefs()) != 1 {
		t.Fatal("asking must not delete")
	}
	h.a.confirm.run()
	h.a.setConfirmOpen(false)
	h.waitFor("secret deleted", func() bool { return len(h.a.svc.SecretRefs()) == 0 })
	h.settle()
	h.mustHave("No secrets yet")
}

func TestRuleEncryptionAndZipPasswordReferences(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if err := h.a.svc.SetSecret("ssec-key", "x"); err != nil {
		t.Fatal(err)
	}
	h.openToolView("rules")
	h.a.rulesAdd()
	rs := &h.a.tl.rules
	rs.form.enc, rs.form.keyRef = "SSE-C", "ssec-key"
	rs.form.comp, rs.form.level, rs.form.pwRef = "zipaes", "-1", ""
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	if rs.problem() != "Choose a password reference for AES-256 ZIP" {
		t.Errorf("problem = %q", rs.problem())
	}
	rs.form.pwRef = "ssec-key"
	h.a.rulesCommit()
	rs.syncFormSigs()
	rs.bump()
	h.tt.Frame()
	if rs.problem() != "" {
		t.Errorf("problem = %q", rs.problem())
	}
	r := rs.draft[0]
	if r.SSE == nil || r.SSE.Type != "SSE-C" || r.SSE.CustomerKeyRef != "ssec-key" || r.Compression == nil || r.Compression.Method != "zip" || r.Compression.PasswordRef != "ssec-key" {
		t.Errorf("rule = %+v", r)
	}
	if f := formFromRule(r); f.comp != "zipaes" || f.enc != "SSE-C" {
		t.Errorf("round trip = %+v", f)
	}
	h.mustHave("Key reference", "Password", "AES-256 ZIP")
}

// ---- MIME types ---------------------------------------------------------------------------------

func TestMIMEAddEditDeleteSaveAndTest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("mime")
	m := &h.a.tl.mime
	h.mustHave("No custom types", "Extension", "Content type")

	m.addExt, m.addType = "XYZ", "bad"
	setSig(&m.addExtSig, m.addExt)
	setSig(&m.addTypeSig, m.addType)
	m.bump()
	h.mustClick("Add")
	if m.addErr == "" {
		t.Fatal("a type without a slash was accepted")
	}
	m.addType = "application/x-xyz"
	setSig(&m.addTypeSig, m.addType)
	m.bump()
	h.mustClick("Add")
	if len(m.rows) != 1 || m.rows[0].ext != ".xyz" || m.rows[0].typ != "application/x-xyz" {
		t.Fatalf("rows = %+v", m.rows)
	}
	m.addExt, m.addType = "xyz", "text/plain"
	setSig(&m.addExtSig, m.addExt)
	setSig(&m.addTypeSig, m.addType)
	m.bump()
	h.mustClick("Add")
	if m.addErr == "" {
		t.Error("a duplicate extension was accepted")
	}
	m.addExt, m.addType, m.addErr = "", "", ""
	setSig(&m.addExtSig, m.addExt)
	setSig(&m.addTypeSig, m.addType)

	m.rows[0].typ = "application/x-xyz2" // inline edit
	m.rebuildEntries(true)
	m.testName = "movie.XYZ"
	setSig(&m.testNameSig, m.testName)
	m.bump()
	h.settle()
	if got := m.draftType("movie.XYZ"); got != "application/x-xyz2" {
		t.Errorf("draft type = %q", got)
	}
	h.mustHave("Draft result", "application/x-xyz2")
	m.testName = "x.nosuchext"
	setSig(&m.testNameSig, m.testName)
	m.bump()
	if got := m.draftType("x.nosuchext"); got != "application/octet-stream" {
		t.Errorf("fallback = %q", got)
	}
	m.testName = "a.xyz"
	setSig(&m.testNameSig, m.testName)
	m.bump()
	h.snap("mime-light")
	if len(h.a.svc.MIMETypes()) != 0 {
		t.Fatal("editing must not save")
	}
	h.mustClick("Save")
	h.waitFor("saved", func() bool { return h.a.svc.MIMETypes()[".xyz"] == "application/x-xyz2" })
	h.settle()
	if got := h.a.svc.ContentTypeFor("a.xyz"); got != "application/x-xyz2" || m.dirty() {
		t.Errorf("service type %q, dirty %v", got, m.dirty())
	}

	h.mustClick("Delete .xyz")
	if len(m.rows) != 0 || !m.dirty() {
		t.Fatalf("rows after delete = %+v", m.rows)
	}
	h.mustClick("Save")
	h.waitFor("deleted", func() bool { return len(h.a.svc.MIMETypes()) == 0 })
}

// ---- multipart uploads ----------------------------------------------------------------------------

func startMultipart(t *testing.T, h *harness, key string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.env.Srv.URL+"/"+bkt+"/"+key+"?uploads", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=demo/20260101/us-east-1/s3/aws4_request")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("create multipart upload: %d", res.StatusCode)
	}
}

func TestMultipartListAndAbort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("multipart")
	m := &h.a.tl.mp
	h.mustHave("No incomplete uploads", "Abort…")

	startMultipart(t, h, "big/one.bin")
	startMultipart(t, h, "big/two.bin")
	h.mustClick("Refresh")
	h.waitFor("uploads listed", func() bool { return len(m.items) == 2 })
	h.settle()
	h.mustHave("big/one.bin", "big/two.bin", "Initiated", "Upload ID")
	h.snap("multipart-light")

	for _, u := range m.items {
		m.selSet().Add(u.UploadID)
	}
	h.tt.Frame()
	h.mustHave("2 selected")
	h.mustClick("Abort…")
	if !h.a.confirm.open || h.a.confirm.title != "Abort 2 uploads?" {
		t.Fatalf("confirm = %+v", h.a.confirm)
	}
	h.mustHave("Abort 2 uploads?", bkt)
	h.a.confirm.run()
	h.a.setConfirmOpen(false)
	h.waitFor("list emptied after the abort", func() bool { return m.loaded && len(m.items) == 0 })
	h.settle()
	h.mustHave("No incomplete uploads")
	if !h.a.transfersOpen {
		t.Error("the transfers panel did not open for the abort task")
	}
}

func TestMultipartNeedsABucketSelection(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	h.a.openTool("multipart")
	h.a.scope = Scope{AccountID: h.a.accountID}
	h.a.tl.active = ""
	h.a.notifyNav()
	h.a.notifyTool()
	h.settle()
	h.mustHave("Choose a bucket")
}

// ---- CloudFront ---------------------------------------------------------------------------------------

func TestCloudFrontNeedsAnAWSAccount(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("cloudfront")
	h.mustHave("CloudFront is available for AWS accounts")
	h.mustNotHave("New invalidation…")
	h.snap("cloudfront-empty-light")
}

type fakeCF struct {
	mu      sync.Mutex
	status  string
	made    bool
	paths   [][]string
	toggled []string
}

var cfDists = []cloud.Distribution{
	{ID: "E1ABC", DomainName: "d1.cloudfront.net", Status: "Deployed", Enabled: true, Aliases: []string{"cdn.acme.test"}},
	{ID: "E2DEF", DomainName: "d2.cloudfront.net", Status: "Deployed", Enabled: false},
}

func (f *fakeCF) Distributions(context.Context, string) ([]cloud.Distribution, error) {
	return cfDists, nil
}

func (f *fakeCF) DistributionsForBucket(_ context.Context, _, bucket string) ([]cloud.Distribution, error) {
	return cfDists[:1], nil
}

func (f *fakeCF) Invalidate(_ context.Context, _, dist string, paths []string) (cloud.Invalidation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.made, f.status = true, "InProgress"
	f.paths = append(f.paths, paths)
	return cloud.Invalidation{ID: "INEW1", DistributionID: dist, Status: "InProgress", CreateTime: time.Now()}, nil
}

func (f *fakeCF) Invalidations(_ context.Context, _, dist string) ([]cloud.Invalidation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []cloud.Invalidation{{ID: "IOLD1", DistributionID: dist, Status: "Completed", CreateTime: time.Now().Add(-time.Hour)}}
	if f.made {
		out = append([]cloud.Invalidation{{ID: "INEW1", DistributionID: dist, Status: f.status, CreateTime: time.Now()}}, out...)
	}
	return out, nil
}

func (f *fakeCF) SetDistributionEnabled(_ context.Context, _, dist string, enabled bool) (cloud.Distribution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toggled = append(f.toggled, fmt.Sprintf("%s=%v", dist, enabled))
	return cloud.Distribution{ID: dist, Enabled: enabled, Status: "InProgress"}, nil
}

func (f *fakeCF) set(status string) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func TestCloudFrontInvalidationFlowWithAFake(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	fake := h.openCloudFront()
	cf := &h.a.tl.cf
	h.mustHave("E1ABC", "d1.cloudfront.net", "cdn.acme.test", "E2DEF", "Disabled", "IOLD1", "Completed", "New invalidation…")
	h.snap("cloudfront-light")

	h.mustClick("New invalidation…")
	h.waitFor("whole-bucket helper", func() bool { return cf.dlg.forBucket["E1ABC"] })
	h.mustHave("New invalidation", "Invalidate whole bucket", "Production AWS")
	if secondary := h.tt.HasText("Invalidate whole bucket"); !secondary {
		t.Fatal("helper missing")
	}
	h.mustClick("Invalidate whole bucket")
	if cf.dlg.paths != "/*" {
		t.Fatalf("paths = %q", cf.dlg.paths)
	}
	h.mustClick("Invalidate")
	h.waitFor("result", func() bool { return cf.dlg.result != nil })
	h.settle()
	h.mustHave("Invalidation INEW1 · InProgress")
	if len(fake.paths) != 1 || fake.paths[0][0] != "/*" {
		t.Fatalf("paths sent = %v", fake.paths)
	}
	h.waitFor("new row", func() bool { return len(cf.invs) == 2 })

	// Polling: the status turns Completed on the next tick.
	fake.set("Completed")
	h.a.cfTick()
	h.waitFor("status polled", func() bool { return cf.dlg.result.Status == "Completed" && cf.invs[0].Status == "Completed" })
	h.mustClick("Close")
	if cf.dlg.open {
		t.Error("dialog still open")
	}

	// The helper only appears for distributions of the bucket.
	cf.cursor = 1
	cf.bump()
	h.settle()
	h.a.cfOpenDialog("")
	h.waitFor("dialog", func() bool { return cf.dlg.open && cf.dlg.forBucket != nil })
	h.settle()
	h.mustNotHave("Invalidate whole bucket")
	cf.dlg.open = false
	if cf.dlgOpenSig != nil {
		cf.dlgOpenSig.Set(false)
	}
	cf.bump()

	// Opened with a browser selection.
	h.a.openInvalidation(invalidationPaths([]string{"a.txt", "dir/"}))
	h.settle()
	if cf.dlg.paths != "/a.txt\n/dir/*" {
		t.Errorf("prefill = %q", cf.dlg.paths)
	}
}

// ---- sync jobs ---------------------------------------------------------------------------------------------

func waitTasksDone(h *harness) {
	h.t.Helper()
	h.waitFor("tasks finished", func() bool {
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
}

func TestSyncJobPreviewRunAndMirrorWarning(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("bravo bravo"), 0o600)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o700)
	os.WriteFile(filepath.Join(dir, "sub", "c.txt"), []byte("charlie"), 0o600)
	os.WriteFile(filepath.Join(dir, "skip.tmp"), []byte("junk"), 0o600)

	h.openToolView("sync")
	s := &h.a.tl.sync
	h.mustHave("No sync jobs", "New job")
	h.mustNotHave("Create a sync job", "No job selected")
	h.mustClick("New job")
	h.mustHave("Direction", "Local folder", "Excludes", "Preview", "Run sync", "Choose…")
	s.f.name, s.f.dir = "Site", dir
	s.f.acct, s.f.bucket, s.f.prefix = h.env.Account.ID, "acme-website", "sync-it/"
	s.f.excludes = "*.tmp"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.tt.Frame()
	h.snap("sync-editor-light")
	h.mustClick("Save")
	h.waitFor("job saved", func() bool { return len(h.a.svc.SyncJobs()) == 1 && !s.hasDraft })
	h.settle()
	saved := h.a.svc.SyncJobs()[0]
	if saved.Name != "Site" || saved.Direction != "upload" || saved.Remote.Bucket != "acme-website" || len(saved.Excludes) != 1 {
		t.Fatalf("saved job = %+v", saved)
	}
	h.mustHave("Site")
	if s.dirty() {
		t.Error("dirty right after saving")
	}

	// Preview lists the three files; the excluded one is skipped.
	h.mustClick("Preview")
	h.waitFor("preview", func() bool { return s.pv != nil })
	h.settle()
	if s.pv.Uploads != 3 || s.pv.Deletes != 0 {
		t.Fatalf("preview = uploads %d deletes %d: %+v", s.pv.Uploads, s.pv.Deletes, s.pv.Actions)
	}
	h.mustHave("3 uploads", "0 deletes", "a.txt", "sub/c.txt", "All", "Changes", "Deletes", "Skipped")
	h.snap("sync-preview-light")

	// Filters.
	h.mustClick("Skipped")
	if len(s.shown) != s.pv.Skips || (s.pv.Skips > 0 && s.shown[0].Op != "skip") {
		t.Errorf("skipped filter shows %+v", s.shown)
	}
	h.mustClick("All")

	// Editing the job makes the preview stale.
	s.f.prefix = "other/"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.tt.Frame()
	if s.pv != nil {
		t.Fatal("the preview survived an edit")
	}
	h.mustHave("Save")
	s.f.prefix = "sync-it/"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.mustClick("Preview")
	h.waitFor("preview again", func() bool { return s.pv != nil })

	// A plan that deletes nothing runs from its button: the preview beside it
	// already said what it does.
	h.mustClick("Run sync")
	if h.a.confirm.open {
		t.Fatalf("a run with no deletes asked to confirm: %+v", h.a.confirm)
	}
	h.waitFor("objects uploaded", func() bool {
		_, ok := h.env.Srv.Object("acme-website", "sync-it/sub/c.txt")
		return ok
	})
	waitTasksDone(h)
	if b, _ := h.env.Srv.Object("acme-website", "sync-it/b.txt"); string(b) != "bravo bravo" {
		t.Errorf("b.txt = %q", b)
	}
	if _, ok := h.env.Srv.Object("acme-website", "sync-it/skip.tmp"); ok {
		t.Error("the excluded file was uploaded")
	}
	if !h.a.transfersOpen {
		t.Error("the transfers panel did not open")
	}

	// A second preview has nothing to do.
	h.mustClick("Preview")
	h.waitFor("clean preview", func() bool { return s.pv != nil })
	h.settle()
	if s.pv.Uploads+s.pv.Downloads+s.pv.Deletes != 0 {
		t.Fatalf("second preview is not clean: %+v", s.pv.Actions)
	}

	// Mirror mode: the extra object is deleted, and the dialog says so.
	h.env.Srv.PutObject("acme-website", "sync-it/extra.txt", []byte("stale"), "text/plain", nil)
	s.f.mode = "mirror"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.tt.Frame()
	h.mustHave("Deletes extra files at the destination")
	h.mustClick("Preview")
	h.waitFor("mirror preview", func() bool { return s.pv != nil })
	h.settle()
	if s.pv.Deletes != 1 {
		t.Fatalf("mirror preview deletes = %d: %+v", s.pv.Deletes, s.pv.Actions)
	}
	h.mustHave("1 delete")
	h.mustClick("Deletes")
	if len(s.shown) != 1 || s.shown[0].Path != "extra.txt" {
		t.Fatalf("deletes filter shows %+v", s.shown)
	}
	h.mustClick("Run sync")
	if !h.a.confirm.danger {
		t.Error("a sync with deletes must use the danger button")
	}
	h.mustHave("1 file will be deleted at the destination")
	h.snap("sync-confirm-deletes-light")
	h.a.confirm.run()
	h.a.setConfirmOpen(false)
	h.waitFor("extra object deleted", func() bool {
		_, ok := h.env.Srv.Object("acme-website", "sync-it/extra.txt")
		return !ok
	})
	waitTasksDone(h)
}

func TestSyncDownloadDeleteConfirmMentionsTrash(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("sync")
	s := &h.a.tl.sync
	h.a.syncNew()
	s.f.dir, s.f.up, s.f.mode = t.TempDir(), 1, "mirror"
	s.f.acct, s.f.bucket = h.env.Account.ID, "acme-website"
	os.WriteFile(filepath.Join(s.f.dir, "local-only.txt"), []byte("x"), 0o600)
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.settle()
	h.mustClick("Preview")
	h.waitFor("preview", func() bool { return s.pv != nil })
	h.settle()
	if s.pv.Deletes != 1 || s.pv.Downloads == 0 {
		t.Fatalf("preview = %+v", s.pv)
	}
	h.mustClick("Run sync")
	h.mustHave("1 file will be deleted at the destination", "moved to the "+trashName())
}

func TestSyncDeleteJobAsksFirst(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if _, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "J", LocalDir: t.TempDir(), Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website"}, Direction: "upload"}); err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	h.mustHave("J")
	h.mustClick("Delete")
	if !h.a.confirm.open || len(h.a.svc.SyncJobs()) != 1 {
		t.Fatal("delete must ask first")
	}
	h.a.confirm.run()
	h.a.setConfirmOpen(false)
	h.waitFor("job deleted", func() bool { return len(h.a.svc.SyncJobs()) == 0 })
}

// ---- transfers panel ---------------------------------------------------------------------------------------

func TestTransfersCollapseWithoutTasksAndExpandOnANewTask(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if h.a.transfersOpen {
		t.Fatal("the panel is open with no tasks")
	}
	// Nothing to show: no strip, so the table keeps the room.
	h.mustNotHave("Transfers", "0 active", "0 completed", "0 failed")
	h.snap("transfers-hidden-light")

	upload := func(name string) {
		_, err := h.a.svc.Upload(core.UploadRequest{Dest: h.a.scope, Paths: []string{writeTemp(t, name, []byte(name))}, Conflict: core.ConflictOverwrite})
		if err != nil {
			t.Fatal(err)
		}
	}
	upload("one.txt") // bypasses the UI, which would open the panel itself
	h.waitFor("panel opened by the new task", func() bool { return h.a.transfersOpen })
	h.mustHave("Active", "Completed")
	waitTasksDone(h)

	// A manual collapse sticks while tasks exist, even when more arrive.
	h.a.setTransfersOpen(false)
	h.tt.Frame()
	before := len(h.a.tasks)
	upload("two.txt")
	h.waitFor("second upload", func() bool { return len(h.a.tasks) > before })
	waitTasksDone(h)
	if h.a.transfersOpen {
		t.Error("a new task re-opened a panel the user collapsed")
	}
	h.mustHave("Transfers", "0 active", "0 failed") // tasks are on the list: the collapsed strip shows

	// Clearing the list collapses it; the next task opens it again.
	h.a.setTransfersOpen(true)
	h.tt.Frame()
	h.a.clearFinished()
	h.waitFor("tasks cleared", func() bool { return len(h.a.tasks) == 0 })
	h.tt.Frame()
	if h.a.transfersOpen {
		t.Error("the panel stayed open with no tasks")
	}
	h.mustNotHave("Transfers", "0 active") // and the strip goes with the last task
	upload("three.txt")
	h.waitFor("reopened", func() bool { return h.a.transfersOpen })
}

func TestSyncUnsavedEditsAskBeforeLeaving(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if _, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "Docs", LocalDir: t.TempDir(), Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website"}, Direction: "upload"}); err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	s := &h.a.tl.sync
	// No edits: New switches at once.
	h.mustClick("New")
	if s.dsc.open || !s.hasDraft {
		t.Fatalf("New with no edits asked: dsc=%v draft=%v", s.dsc.open, s.hasDraft)
	}
	h.a.syncSelect(0)
	h.settle()
	s.f.name = "Docs v2"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.tt.Frame()
	h.mustClick("New")
	h.mustHave("Discard changes to Docs v2?", "Cancel", "Discard", "Save")
	h.snap("sync-discard-light")
	if s.hasDraft {
		t.Fatal("switched before the user chose")
	}
	h.mustClick("Cancel")
	if s.dsc.open || s.f.name != "Docs v2" || s.hasDraft {
		t.Fatalf("Cancel must keep the edits: %+v", s.f)
	}
	h.mustClick("New")
	h.mustClick("Discard")
	if s.dsc.open || !s.hasDraft || s.f.name != "" {
		t.Fatalf("Discard must switch to the new draft: draft=%v name=%q", s.hasDraft, s.f.name)
	}
	if got := h.a.svc.SyncJobs()[0].Name; got != "Docs" {
		t.Fatalf("Discard saved the edit: %q", got)
	}
	// Back with edits asks too; Save stores them and then leaves.
	s.f.name, s.f.dir, s.f.acct, s.f.bucket = "Draft", t.TempDir(), h.env.Account.ID, "acme-website"
	s.syncSigs()
	h.a.syncOnFormEdit()
	h.tt.Frame()
	h.mustClick("Back")
	h.mustHave("Discard changes to Draft?")
	// The dialog's Save sits right of Discard (the editor behind has a Save too).
	r, ok := h.tt.Find("Discard")
	if !ok {
		t.Fatal("no Discard button")
	}
	h.tt.ClickAt(ui.Point{X: r.X + r.W + 50, Y: r.Y + r.H/2})
	h.settle()
	h.waitFor("saved and left", func() bool { return len(h.a.svc.SyncJobs()) == 2 && h.a.tool == "" })
}

func TestInvalidateOnlyForAWSAccounts(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	if err := h.tt.RightClick("manifest.json"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if slices.Contains(h.menu(), "Invalidate…") {
		t.Fatalf("Invalidate offered for a non-AWS account: %q", h.menu())
	}
	h.closeMenu()
	h.settle()
	h.a.accounts = []Account{{ID: h.a.accountID, Name: "Production AWS", Provider: core.ProviderAWS}}
	h.a.notifyNav()
	if err := h.tt.RightClick("manifest.json"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !slices.Contains(h.menu(), "Invalidate…") {
		t.Fatalf("Invalidate missing for an AWS account: %q", h.menu())
	}
	h.closeMenu()
	h.a.run("invalidate", "test")
	if h.a.tool != "cloudfront" {
		t.Fatalf("tool = %q", h.a.tool)
	}
	if p := h.a.tl.cf.pending; p == nil || *p != "/manifest.json" {
		t.Fatalf("prefill = %v", p)
	}
}

func TestRenameSelectsTheBaseName(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	h.a.run("rename", "test")
	h.tt.Frame()
	h.tt.Frame()
	h.snap("rename-selection-light")
	if got := renameStem(Entry{Name: "manifest.json"}); got != "manifest" {
		t.Errorf("stem = %q", got)
	}
	if got := renameStem(Entry{Name: "a.tar.gz"}); got != "a.tar" {
		t.Errorf("stem = %q", got)
	}
	if got := renameStem(Entry{Name: ".env"}); got != ".env" {
		t.Errorf("stem = %q", got)
	}
	if got := renameStem(Entry{Name: "v1.2", Folder: true}); got != "v1.2" {
		t.Errorf("stem = %q", got)
	}
}

// ---- empty states and footers ----------------------------------------------------------------

// A tool whose list is empty shows one empty state, centred over its whole
// body: no list pane with an empty state of its own, no header with a second way
// to create, and no detail pane with a third.
func TestListToolsShowOneEmptyStateOverTheBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, title, sub, action string
		gone                     []string
	}{
		{"sync", "No sync jobs", "Keep a local folder and a bucket in step.", "New job", []string{"Delete", "No job selected"}},
		{"rules", "No upload rules", "Rules set headers, storage class and compression on upload.", "Add rule", []string{"Duplicate rule", "Delete rule", "No rule selected", "Manage secrets…", "Save"}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			h := newHarness(t, "light")
			h.openToolView(tc.tool)
			h.mustHave(tc.title, tc.sub, tc.action)
			h.mustNotHave(tc.gone...)
			if h.hasExactText("New") {
				t.Error("the list header's New button is still shown")
			}
			title, _ := h.tt.Find(tc.title)
			sub, _ := h.tt.Find(tc.sub)
			btn, _ := h.tt.Find(tc.action)
			left, right := h.a.sidebarW+dividerW, float32(testW)
			mid := (left + right) / 2
			for name, r := range map[string]ui.Rect{"title": title, "subtitle": sub, "button": btn} {
				if got := r.X + r.W/2; math.Abs(float64(got-mid)) > 2 {
					t.Errorf("%s: the %s is centred at %.1f, the body at %.1f", tc.tool, name, got, mid)
				}
			}
			if !(title.Y < sub.Y && sub.Y < btn.Y) {
				t.Errorf("%s: title %v, subtitle %v and button %v are not stacked", tc.tool, title, sub, btn)
			}
			h.snap(tc.tool + "-empty-light")
			// The button creates the first item.
			h.mustClick(tc.action)
			h.mustNotHave(tc.title)
		})
	}
}

// With no rule chosen there is nothing to manage or save, so the footer under
// the editor is left out; it comes back for changes that still need saving.
func TestRulesFooterOnlyWhenThereIsSomethingToDo(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("rules")
	h.mustClick("Add rule")
	h.mustHave("Manage secrets…", "Save")
	// The last rule deleted and not yet saved: Save and Revert stay reachable,
	// Manage secrets does not.
	h.a.rulesSave()
	h.waitFor("saved", func() bool { return len(h.a.svc.UploadRules()) == 1 })
	h.settle()
	h.mustClick("Delete rule")
	h.settle()
	if n := len(h.a.tl.rules.draft); n != 0 {
		t.Fatalf("%d rules left", n)
	}
	h.mustHave("No upload rules", "Save", "Revert")
	h.mustNotHave("Manage secrets…")
	h.mustClick("Save")
	h.waitFor("deletion saved", func() bool { return len(h.a.svc.UploadRules()) == 0 })
	h.settle()
	h.mustNotHave("Save", "Revert", "Manage secrets…")
}

// The key of the rules' test strip takes the room the bucket leaves, to the
// content padding.
func TestRulesTestKeyFillsTheStrip(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("rules")
	bucket, ok1 := h.tt.Find(locales.RulesTestBucket())
	key, ok2 := h.tt.Find(locales.RulesTestKey())
	if !ok1 || !ok2 {
		t.Fatalf("no test inputs; have %q", h.tt.Texts())
	}
	if bucket.W < 100 || bucket.W > 200 {
		t.Errorf("the bucket input is %.1f wide, want it kept to a fixed width", bucket.W)
	}
	if end := key.X + key.W; end < float32(testW)-16-12 || end > float32(testW)-16 {
		t.Errorf("the key input ends at %.1f, want the content padding at %d", end, testW-16)
	}
	if key.W < 2*bucket.W {
		t.Errorf("the key input is %.1f wide next to a %.1f bucket", key.W, bucket.W)
	}
}

// Segmented controls are as high as the inputs and selects beside them, and a
// segment's corner is concentric with the track's: the control radius less the
// track's border and padding.
func TestSegmentedControlMatchesTheControlHeight(t *testing.T) {
	t.Parallel()
	if controlH != 28 {
		t.Errorf("controlH = %d, want 28 (controls are 28 high)", controlH)
	}
	if got := segmentH + 2*(segBorder+segPad); got != controlH {
		t.Errorf("a segmented track is %d high, controls %d", got, controlH)
	}
	if want := RadiusControl - segBorder - segPad; segmentRadii != want {
		t.Errorf("segment radius %d, want %d", segmentRadii, want)
	}
	if RadiusRow != RadiusPopover-popoverPad {
		t.Errorf("a popover row's radius is %d, want the panel's %d less its inset %d", RadiusRow, RadiusPopover, popoverPad)
	}
}

func TestCloudFrontDisableAsksFirst(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	fake := h.openCloudFront()
	h.mustClick("Disable")
	h.mustHave("Disable distribution", "Production AWS", "E1ABC", "d1.cloudfront.net")
	fake.mu.Lock()
	n := len(fake.toggled)
	fake.mu.Unlock()
	if n != 0 {
		t.Fatal("changed before the confirmation")
	}
	h.a.confirm.run()
	h.a.setConfirmOpen(false)
	h.waitToast("E1ABC is being disabled")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.toggled) != 1 || fake.toggled[0] != "E1ABC=false" {
		t.Fatalf("%v", fake.toggled)
	}
}

// Every tool's list header is the same strip: the create action is a labelled
// ghost button, the rest are 28px icon buttons.
func TestToolListHeadersShareOneShape(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if _, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "J", LocalDir: t.TempDir(), Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website"}, Direction: "upload"}); err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	create := h.rectOf(locales.SyncNew())
	del := h.rectOf(locales.CommonDelete())
	h.snap("sync-header-light")
	if create.W <= 28 {
		t.Errorf("the sync create button is %.1f wide: it has no visible label", create.W)
	}
	if math.Abs(float64(del.W-28)) > 0.5 || math.Abs(float64(del.H-28)) > 0.5 {
		t.Errorf("sync delete is %.1fx%.1f, want 28x28", del.W, del.H)
	}
	if math.Abs(float64(create.H-28)) > 0.5 {
		t.Errorf("sync create is %.1f high, want 28", create.H)
	}

	h.a.closeTool()
	h.openToolView("rules")
	h.a.rulesAdd()
	h.settle()
	rcreate := h.rectOf(locales.RulesAddRule())
	rdel := h.rectOf(locales.RulesDeleteRule())
	h.snap("rules-header-light")
	if rcreate.W <= 28 {
		t.Errorf("the rules create button is %.1f wide: it has no visible label", rcreate.W)
	}
	if math.Abs(float64(rdel.W-28)) > 0.5 || math.Abs(float64(rdel.H-28)) > 0.5 {
		t.Errorf("rules delete is %.1fx%.1f, want 28x28", rdel.W, rdel.H)
	}
	if math.Abs(float64(rcreate.H-create.H)) > 0.5 || math.Abs(float64(rcreate.Y-create.Y)) > 0.5 {
		t.Errorf("rules create at y=%.1f h=%.1f, sync create at y=%.1f h=%.1f: the headers differ", rcreate.Y, rcreate.H, create.Y, create.H)
	}
}

// ---- stale and slow results -----------------------------------------------------------------

type controlledCF struct {
	fakeCF
	fail   bool
	invErr error
}

func (f *controlledCF) Distributions(_ context.Context, acct string) ([]cloud.Distribution, error) {
	return []cloud.Distribution{{ID: "dist-" + acct}}, nil
}

func (f *controlledCF) Invalidations(_ context.Context, acct, dist string) ([]cloud.Invalidation, error) {
	if f.invErr != nil {
		return nil, f.invErr
	}
	return []cloud.Invalidation{{ID: "inv-" + acct, DistributionID: dist, Status: "Completed"}}, nil
}

func (f *controlledCF) Invalidate(ctx context.Context, acct, dist string, paths []string) (cloud.Invalidation, error) {
	if f.fail {
		return cloud.Invalidation{}, errors.New("submit denied")
	}
	return f.fakeCF.Invalidate(ctx, acct, dist, paths)
}

// The background poll of the invalidations showed the spinner and disabled
// Refresh every time it ran; only a refresh the user asks for shows loading.
func TestF13SilentPollShowsNoLoading(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.tool = "cloudfront"
	cf := &h.a.tl.cf
	*cf = cfState{api: &controlledCF{}, acct: "A", invFor: "dist-A", invs: []cloud.Invalidation{{ID: "inv-A", Status: "InProgress"}}}
	h.a.cfTick()
	if cf.invLoad {
		t.Fatal("a background poll shows loading and disables Refresh")
	}
	poll := nextCompletion(t, h.a)
	gen := cf.invGen
	// Still one poll at a time.
	h.a.cfTick()
	if cf.invGen != gen {
		t.Fatal("a second poll started while one was in flight")
	}
	// Refresh pressed meanwhile: the request in flight is now the user's, so
	// loading shows until it lands, without a second request.
	h.a.cfLoadInvs(false)
	if !cf.invLoad || cf.invGen != gen {
		t.Fatalf("user refresh during a poll: invLoad=%v gen=%d want %d", cf.invLoad, cf.invGen, gen)
	}
	poll()
	if cf.invLoad || cf.invs[0].Status != "Completed" {
		t.Fatalf("poll did not finish: invLoad=%v invs=%+v", cf.invLoad, cf.invs)
	}
	// A refresh the user asks for shows loading on its own as well.
	h.a.cfLoadInvs(false)
	if !cf.invLoad {
		t.Fatal("a user refresh shows no loading")
	}
	nextCompletion(t, h.a)()
	if cf.invLoad {
		t.Fatal("loading stayed after the refresh")
	}
}

// A failed background poll stays silent, but one the user joined reports.
func TestF13SilentPollErrorReportsOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.tool = "cloudfront"
	cf := &h.a.tl.cf
	*cf = cfState{api: &controlledCF{invErr: errors.New("poll denied")}, acct: "A", invFor: "dist-A", invs: []cloud.Invalidation{{ID: "inv-A", Status: "InProgress"}}}
	h.a.cfTick()
	nextCompletion(t, h.a)()
	if cf.invErr != "" || cf.invLoad {
		t.Fatalf("silent poll failure shown: err=%q load=%v", cf.invErr, cf.invLoad)
	}
	h.a.cfTick()
	poll := nextCompletion(t, h.a)
	h.a.cfLoadInvs(false)
	poll()
	if cf.invErr == "" || cf.invLoad {
		t.Fatalf("refresh the user asked for hid its failure: err=%q load=%v", cf.invErr, cf.invLoad)
	}
}

func TestMultipartReentryRejectsOldResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	startMultipart(t, h, "old.bin")
	h.a.mpEnter()
	old := nextCompletion(t, h.a)
	h.a.scope.Bucket = "acme-backups"
	h.a.mpEnter()
	nextCompletion(t, h.a)()
	old()
	if m := h.a.tl.mp; m.loc.Bucket != "acme-backups" || len(m.items) != 0 || m.loading {
		t.Fatalf("old multipart result crossed scope: loc=%+v items=%+v loading=%v", m.loc, m.items, m.loading)
	}
}

func TestCloudFrontReentryRejectsOldResults(t *testing.T) {
	t.Parallel()
	for _, request := range []string{"distributions", "invalidations"} {
		t.Run(request, func(t *testing.T) {
			h := newHarness(t, "light")
			h.a.accounts = []Account{{ID: "A", Provider: core.ProviderAWS}, {ID: "B", Provider: core.ProviderAWS}}
			h.a.accountID = "A"
			h.a.tl.cf.api = &controlledCF{}
			h.a.cfEnter()
			t.Cleanup(h.a.cfLeave)
			old := nextCompletion(t, h.a)
			if request == "invalidations" {
				old()
				old = nextCompletion(t, h.a)
			}
			h.a.cfLeave()
			h.a.accountID = "B"
			h.a.cfEnter()
			nextCompletion(t, h.a)()
			nextCompletion(t, h.a)()
			old()
			cf := &h.a.tl.cf
			if len(cf.dists) != 1 || cf.dists[0].ID != "dist-B" || cf.invFor != "dist-B" || len(cf.invs) != 1 || cf.invs[0].ID != "inv-B" {
				t.Fatalf("old CF %s crossed account: dists=%+v for=%q invs=%+v", request, cf.dists, cf.invFor, cf.invs)
			}
		})
	}
}

func TestCloudFrontCompletionPreservesReopenedDialog(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			h := newHarness(t, "light")
			api := &controlledCF{fail: fail}
			h.a.scope.Bucket = ""
			h.a.tl.cf = cfState{api: api, acct: "A", dists: []cloud.Distribution{{ID: "dist-A"}}, cursor: 0}
			h.a.cfOpenDialog("/old")
			h.a.cfSubmit()
			old := nextCompletion(t, h.a)
			h.a.tl.cf.dlg.open = false
			if h.a.tl.cf.dlgOpenSig != nil {
				h.a.tl.cf.dlgOpenSig.Set(false)
			}
			h.a.cfOpenDialog("/later-unsent")
			if h.a.uiCtx != nil {
				h.a.uiCtx.CloseToast("")
			}
			h.tt.Frame()
			old()
			h.tt.Frame()
			d := h.a.tl.cf.dlg
			if !d.open || d.paths != "/later-unsent" || d.busy || d.err != "" || d.result != nil {
				t.Fatalf("old invalidation changed new dialog: %+v", d)
			}
			if !fail && (len(api.paths) != 1 || api.paths[0][0] != "/old") {
				t.Fatalf("submitted paths=%v", api.paths)
			}
			wantToast := "Invalidation INEW1 · InProgress"
			if fail {
				wantToast = "submit denied"
			}
			if !h.tt.HasText(wantToast) {
				t.Errorf("stale operation outcome %q was not reported; texts=%q", wantToast, h.tt.Texts())
			}
		})
	}
}

func TestMIMESavePreservesLaterEdits(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.mimeEnter()
	h.a.tl.mime.rows = []mimeRow{{".audit", "text/plain"}}
	h.a.mimeSave()
	old := nextCompletion(t, h.a)
	h.a.tl.mime.rows[0].typ = "application/json"
	old()
	if m := &h.a.tl.mime; m.rows[0].typ != "application/json" || !m.dirty() || m.saving || m.saved[".audit"] != "text/plain" || h.a.svc.MIMETypes()[".audit"] != "text/plain" {
		t.Fatalf("MIME saved snapshot erased later draft: %+v", m)
	}
	h.a.mimeSave()
	nextCompletion(t, h.a)()
	if h.a.tl.mime.dirty() || h.a.svc.MIMETypes()[".audit"] != "application/json" {
		t.Fatal("later MIME edit could not be saved")
	}
}

func TestDraftSaveFailuresPreserveCurrentInput(t *testing.T) {
	t.Parallel()
	t.Run("mime", func(t *testing.T) {
		h := newHarness(t, "light")
		h.a.mimeEnter()
		m := &h.a.tl.mime
		m.rows = []mimeRow{{".audit", "invalid"}}
		h.a.mimeSave()
		old := nextCompletion(t, h.a)
		m.rows[0].typ = "application/json"
		old()
		if m.rows[0].typ != "application/json" || !m.dirty() || m.saving || m.err == "" || len(h.a.svc.MIMETypes()) != 0 {
			t.Fatalf("MIME failure lost draft/error: rows=%v dirty=%v saving=%v err=%q", m.rows, m.dirty(), m.saving, m.err)
		}
		h.a.mimeSave()
		nextCompletion(t, h.a)()
		if m.dirty() || m.err != "" {
			t.Fatal("corrected MIME save did not succeed")
		}
	})
	t.Run("sync", func(t *testing.T) {
		h := newHarness(t, "light")
		h.a.syncEnter()
		h.a.syncNew()
		s := &h.a.tl.sync
		s.f.name = "missing-folder"
		h.a.syncSave()
		old := nextCompletion(t, h.a)
		s.f.name, s.f.dir = "corrected", t.TempDir()
		old()
		if s.f.name != "corrected" || !s.dirty() || s.saving || s.err == "" || len(h.a.svc.SyncJobs()) != 0 {
			t.Fatalf("sync failure lost draft/error: f=%+v dirty=%v saving=%v err=%q", s.f, s.dirty(), s.saving, s.err)
		}
		h.a.syncSave()
		nextCompletion(t, h.a)()
		if s.dirty() || s.err != "" {
			t.Fatal("corrected sync save did not succeed")
		}
	})
}

func TestMultipartAbortPartialUsesActualResults(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	startMultipart(t, h, "abort-ok.bin")
	startMultipart(t, h, "abort-denied.bin")
	loc := h.a.scope
	ups, err := h.a.svc.MultipartUploads(context.Background(), loc)
	if err != nil || len(ups) != 2 {
		t.Fatalf("uploads=%v err=%v", ups, err)
	}
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/abort-denied.bin") {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "denied abort"}
		}
		return nil
	})
	id, err := h.a.svc.AbortMultipartUploads(loc, ups)
	if err != nil {
		t.Fatal(err)
	}
	h.waitTask("Abort 2 multipart upload(s)", core.StatusPartiallyFailed)
	h.settle()
	h.a.tl.mp = mpState{bucket: loc.Bucket, loc: loc}
	h.a.tool = "multipart"
	h.a.notifyTool()
	if h.a.uiCtx != nil {
		h.a.uiCtx.CloseToast("")
	}
	h.tt.Frame()
	h.a.follow(id, h.a.mpAborted(loc)) // the task has finished: reported at once
	h.tt.Frame()
	if !h.tt.HasText("Aborted 1 upload · Could not abort:") || !h.tt.HasText("AccessDenied") {
		t.Fatalf("partial abort toast missing; texts=%q", h.tt.Texts())
	}
	remaining, err := h.a.svc.MultipartUploads(context.Background(), loc)
	if err != nil || len(remaining) != 1 || remaining[0].Key != "abort-denied.bin" {
		t.Fatalf("server outcome=%v err=%v", remaining, err)
	}
	h.settle()
	if len(h.a.tl.mp.items) != 1 || h.a.tl.mp.items[0].Key != "abort-denied.bin" {
		t.Fatalf("list was not refreshed from actual abort results: %v", h.a.tl.mp.items)
	}
}

func TestSyncSavePreservesLaterEdits(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "existing"}[existing], func(t *testing.T) {
			h := newHarness(t, "light")
			h.a.syncEnter()
			h.a.syncNew()
			h.a.tl.sync.f.name, h.a.tl.sync.f.dir = "first-name", t.TempDir()
			if existing {
				h.a.syncSave()
				nextCompletion(t, h.a)()
				h.a.tl.sync.f.name = "submitted-name"
			}
			submitted := h.a.tl.sync.f.name
			left := false
			h.a.syncSave(func() { left = true })
			old := nextCompletion(t, h.a)
			h.a.tl.sync.f.name = "later-unsaved-name"
			old()
			s := &h.a.tl.sync
			if s.f.name != "later-unsaved-name" || !s.dirty() || s.saving || left || s.jobID() == "" || h.a.svc.SyncJobs()[0].Name != submitted {
				t.Fatalf("sync save erased later draft or left editor: f=%+v dirty=%v left=%v id=%q", s.f, s.dirty(), left, s.jobID())
			}
			h.a.syncSave(func() { left = true })
			nextCompletion(t, h.a)()
			if !left || s.dirty() || len(h.a.svc.SyncJobs()) != 1 || h.a.svc.SyncJobs()[0].Name != "later-unsaved-name" {
				t.Fatal("second save did not update the same job and continue")
			}
		})
	}
}

func TestMultipartAbortReportsTerminalOutcome(t *testing.T) {
	t.Parallel()
	for _, status := range []core.Status{core.StatusSucceeded, core.StatusFailed, core.StatusPartiallyFailed, core.StatusCanceled} {
		t.Run(status.String(), func(t *testing.T) {
			h := newHarness(t, "light")
			h.a.tasks = []Task{{ID: "abort", Status: status, Items: 2, ItemsDone: 2, ItemsFailed: 2, Err: "denied"}}
			if status == core.StatusSucceeded {
				h.a.tasks[0].ItemsFailed, h.a.tasks[0].Err = 0, ""
			}
			if status == core.StatusPartiallyFailed {
				h.a.tasks[0].ItemsFailed = 1
			}
			h.a.reindexTasks()
			if h.a.uiCtx != nil {
				h.a.uiCtx.CloseToast("")
			}
			h.tt.Frame()
			// The abort task is followed like any queued action's: its finish is
			// reported in the turn it arrives, tool open or not.
			h.a.follow("abort", h.a.mpAborted(Scope{}))
			h.tt.Frame()
			texts := h.tt.Texts()
			if status == core.StatusSucceeded {
				if !h.tt.HasText("Aborted 2 uploads") {
					t.Fatalf("success message missing; texts=%q", texts)
				}
			} else if status == core.StatusCanceled {
				found := false
				for _, s := range texts {
					if strings.Contains(strings.ToLower(s), "cancel") {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("cancellation reported as success; texts=%q", texts)
				}
			} else if status == core.StatusPartiallyFailed {
				if !h.tt.HasText("Aborted 1 upload · Could not abort: denied") {
					t.Fatalf("partial failure count/message missing; texts=%q", texts)
				}
			} else if !h.tt.HasText("denied") || h.tt.HasText("Aborted 2 uploads") {
				t.Fatalf("failure reported as success; texts=%q", texts)
			}
			if len(h.a.mg.follows) != 0 {
				t.Fatal("finished abort still followed")
			}
		})
	}
}

func TestCloudFrontSlowPollDoesNotStarve(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.tool = "cloudfront"
	h.a.tl.cf = cfState{api: &controlledCF{}, acct: "A", invFor: "dist-A", invs: []cloud.Invalidation{{ID: "inv-A", Status: "InProgress"}}}
	h.a.cfTick()
	old := nextCompletion(t, h.a)
	gen := h.a.tl.cf.invGen
	for i := 0; i < 3; i++ {
		h.a.cfTick()
	}
	if h.a.tl.cf.invGen != gen {
		t.Errorf("slow poll superseded by another tick: gen=%d want=%d", h.a.tl.cf.invGen, gen)
	}
	old()
	if cf := &h.a.tl.cf; cf.invLoad || cf.invs[0].Status != "Completed" {
		t.Fatalf("slow poll could not converge: invLoad=%v invs=%+v", cf.invLoad, cf.invs)
	}
}

func TestCloudFrontPollRecoversAndSelectionInvalidates(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	api := &controlledCF{invErr: errors.New("poll denied")}
	h.a.tool = "cloudfront"
	cf := &h.a.tl.cf
	*cf = cfState{api: api, acct: "A", invFor: "dist-A", dists: []cloud.Distribution{{ID: "dist-A"}, {ID: "dist-B"}}, invs: []cloud.Invalidation{{ID: "inv-A", Status: "InProgress"}}}
	h.a.cfTick()
	nextCompletion(t, h.a)()
	if cf.invLoad || cf.invErr != "" || cf.invs[0].Status != "InProgress" {
		t.Fatal("silent failure wedged poll or erased current status")
	}
	api.invErr = nil
	h.a.cfTick()
	old := nextCompletion(t, h.a)
	cf.cursor = 1
	h.a.cfSyncSelection()
	old()
	if !cf.invLoad || cf.invFor != "dist-B" {
		t.Fatal("old poll completed the new selection's request")
	}
	nextCompletion(t, h.a)()
	if cf.invLoad || len(cf.invs) != 1 || cf.invs[0].DistributionID != "dist-B" || cf.invs[0].Status != "Completed" {
		t.Fatalf("new selection did not load: %v", cf.invs)
	}
}

// Keys with %, ?, #, or * became wrong invalidation paths or were refused.
func TestInvalidationPathsNameTheKeys(t *testing.T) {
	keys := []string{"50%25 off.png", "a?b.txt", "a#b.txt", "x*.txt", "100%.png", "dir/a%b/", "plain.txt"}
	got, err := cloud.NormalizeInvalidationPaths(strings.Split(invalidationPaths(keys), "\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, k := range keys {
		want["/"+k] = true
	}
	for _, p := range got {
		folder := strings.HasSuffix(p, "*")
		raw, err := url.PathUnescape(strings.TrimSuffix(p, "*"))
		if err != nil || !want[raw] || folder != strings.HasSuffix(raw, "/") {
			t.Errorf("path %q names %q (%v)", p, raw, err)
		}
		delete(want, raw)
	}
	if len(want) > 0 {
		t.Errorf("no path for %v", want)
	}
}

// A new sync job being written was lost when the user left the tool by the
// sidebar and came back.
func TestSyncDraftSurvivesLeavingTheTool(t *testing.T) {
	h := newHarness(t, "light")
	h.openToolView("sync")
	h.a.syncNew()
	h.a.tl.sync.f.name = "my unsaved job"
	h.a.tl.sync.syncSigs()
	h.a.syncOnFormEdit()
	h.settle()
	h.mustClick("acme-backups")
	h.settle()
	h.openToolView("sync")
	if s := &h.a.tl.sync; s.f.name != "my unsaved job" || !s.edited() {
		t.Errorf("the draft is gone: name %q", s.f.name)
	}
}

// An upload rule being written was lost the same way.
func TestRulesDraftSurvivesLeavingTheTool(t *testing.T) {
	h := newHarness(t, "light")
	h.openToolView("rules")
	h.a.rulesAdd()
	h.settle()
	h.mustClick("acme-backups")
	h.settle()
	h.openToolView("rules")
	if rs := &h.a.tl.rules; !rs.dirty() || len(rs.draft) == 0 {
		t.Errorf("the draft is gone: %d rules, dirty %v", len(rs.draft), rs.dirty())
	}
}
