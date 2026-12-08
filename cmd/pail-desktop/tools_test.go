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
	if h.a.toolSig.Peek() != id {
		h.t.Fatalf("tool %q did not open (tool=%q)", id, h.a.toolSig.Peek())
	}
}

// openCloudFront opens the CloudFront tool for an AWS account whose API is
// the returned fake, and waits for its distributions.
func (h *harness) openCloudFront() *fakeCF {
	h.t.Helper()
	fake := &fakeCF{}
	h.a.tl.cf.api = fake
	h.openCloudFrontWith(fake)
	return fake
}

// openCloudFrontWith is openCloudFront for the API api.
func (h *harness) openCloudFrontWith(api cfAPI) {
	h.t.Helper()
	h.a.tl.cf.api = api
	h.a.setAccounts([]Account{{ID: "aws1", Name: "Production AWS", Provider: core.ProviderAWS}})
	h.a.setAccountID("aws1")
	h.a.setScope(Scope{AccountID: "aws1", Bucket: "acme-assets"})
	h.openToolView("cloudfront")
	h.waitFor("distributions", func() bool { return len(h.a.tl.cf.st.Peek().invs) == 1 })
}

// toolFill gives the box labeled label the keyboard, replaces its text with
// text and lets the app settle, as the user would type it.
func (h *harness) toolFill(label, text string) {
	h.t.Helper()
	h.tt.Frame()
	if err := h.tt.Focus(label); err != nil {
		h.t.Fatalf("%v; have %q", err, h.tt.Texts())
	}
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Type(text)
	h.settle()
}

// editRule changes the form of the chosen rule as the editor would, and shows
// the editor over it again so that its boxes say the same.
func (h *harness) editRule(mut func(*ruleForm)) {
	h.t.Helper()
	st := h.a.tl.rules.st
	id := st.Peek().sel
	st.Update(func(t *rulesTool) {
		if i := t.index(id); i >= 0 {
			mut(&t.items[i].form)
		}
	})
	st.Update(func(t *rulesTool) { t.sel = 0 })
	h.settle()
	st.Update(func(t *rulesTool) { t.sel = id })
	h.settle()
}

// openAdvancedAccountForm opens the add-account dialog for an S3-compatible
// service with its advanced fields shown.
func (h *harness) openAdvancedAccountForm() {
	h.t.Helper()
	h.a.openAccountForm(false)
	h.a.af.update(func(f *acctState) { f.provider = 1 })
	h.a.af.update(func(f *acctState) { f.advanced = true })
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
	if h.a.toolSig.Peek() != "rules" {
		t.Fatalf("clicking Upload rules opened %q", h.a.toolSig.Peek())
	}
	// No rule yet: one empty state, and no editor footer to manage secrets or save.
	h.mustHave("No upload rules", "Add rule", "Test")
	h.mustNotHave("Manage secrets…", "Save", "No rule selected")
	h.mustClick("Back")
	if h.a.toolSig.Peek() != "" {
		t.Fatal("Back did not close the tool")
	}
}

// ---- upload rules ---------------------------------------------------------------------------

func TestRulesEditReorderSaveAndDraftResult(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("rules")
	rs := &h.a.tl.rules
	draft := func() rulesTool { return rs.st.Peek() }
	chosen := func() ruleForm {
		d := draft()
		return d.items[d.index(d.sel)].form
	}

	h.a.rulesAdd()
	h.settle()
	h.editRule(func(f *ruleForm) {
		f.name, f.key = "Images", "*.png"
		f.headers = []ruleKV{{"Cache-Control", "max-age=60"}}
		f.meta = []ruleKV{{"owner", "web"}}
		f.class = "STANDARD_IA"
	})
	h.a.rulesAdd()
	h.settle()
	h.editRule(func(f *ruleForm) {
		f.name, f.key = "Logs", "logs/*"
		f.comp, f.level = "gzip", "6"
	})
	h.a.rulesMove(-1) // Logs first
	h.settle()
	if d := draft(); !d.dirty() || len(d.items) != 2 || d.items[0].form.name != "Logs" || d.items[1].form.name != "Images" {
		t.Fatalf("draft after reorder: %+v dirty=%v", d.items, d.dirty())
	}
	h.mustHave("Logs", "Images", "*.png", "Headers · STANDARD_IA", "GZIP 6")
	if len(h.a.svc.UploadRules()) != 0 {
		t.Fatal("editing must not save")
	}

	// The draft result evaluates the unsaved list.
	rs.testBucket.Set("acme-assets")
	rs.testKey.Set("hero.png")
	h.tt.Frame()
	want, ok := draft().draftResult("acme-assets", "hero.png")
	if !ok || !strings.Contains(want, "Cache-Control: max-age=60") || !strings.Contains(want, "STANDARD_IA") || !strings.Contains(want, "meta owner=web") {
		t.Fatalf("draft result = %q", want)
	}
	h.mustHave("Draft result", want)
	if got, _ := draft().draftResult("acme-assets", "logs/a.txt"); !strings.Contains(got, "GZIP level 6") {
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
	if draft().dirty() {
		t.Error("still dirty after saving")
	}

	// Typing in a box of the chosen rule is the draft's edit; Revert drops it.
	h.mustClick(locales.RulesAddHeader())
	h.toolFill(locales.RulesHeaderValue("1"), "no-store")
	if hs := chosen().headers; !draft().dirty() || len(hs) != 1 || hs[0].v != "no-store" {
		t.Fatalf("typing did not edit the draft: headers %+v dirty=%v", hs, draft().dirty())
	}
	h.mustClick("Revert")
	if len(chosen().headers) != 0 || chosen().name != "Logs" || draft().dirty() {
		t.Errorf("revert left %+v dirty=%v", chosen(), draft().dirty())
	}

	// A rule the service rejects shows its error and saves nothing.
	h.editRule(func(f *ruleForm) { f.headers = []ruleKV{{"Expires", "tomorrow"}} })
	problem := draft().problem()
	if problem == "" {
		t.Fatal("bad Expires was not flagged")
	}
	h.mustHave(problem)
	h.mustClick("Save")
	h.waitFor("save error", func() bool { return draft().err != "" })
	if got := h.a.svc.UploadRules()[0]; got.Headers != nil {
		t.Errorf("invalid rule saved: %+v", got)
	}

	// Duplicate and delete.
	h.a.rulesRevert()
	h.a.rulesDuplicate()
	if d := draft(); len(d.items) != 3 || d.items[1].form.name != "Logs copy" || d.index(d.sel) != 1 {
		t.Fatalf("duplicate: sel=%d %+v", d.index(d.sel), d.items)
	}
	h.a.rulesDelete()
	if d := draft(); len(d.items) != 2 || d.index(d.sel) != 1 {
		t.Fatalf("delete: sel=%d len=%d", d.index(d.sel), len(d.items))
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
	h.toolFill(locales.SecretsNameLabel(), "backup-zip")
	h.toolFill(locales.SecretsValueLabel(), "p4ss")
	h.snap("secrets-dialog-light")
	h.mustClick("Add")
	h.waitFor("secret saved", func() bool { return slices.Contains(h.a.svc.SecretRefs(), "backup-zip") })
	h.settle()
	h.mustHave("backup-zip")
	// The fields are cleared after adding: a name alone is refused before the
	// service is asked.
	h.toolFill(locales.SecretsNameLabel(), "x")
	h.mustClick("Add")
	h.mustHave("Enter a value")
	if len(h.a.svc.SecretRefs()) != 1 {
		t.Errorf("a secret without a value was stored: %v", h.a.svc.SecretRefs())
	}
	// The reference is offered to rules.
	if got := h.a.refChoices("Choose…", ""); len(got) != 2 || got[1].Value != "backup-zip" {
		t.Errorf("ref choices = %+v", got)
	}

	h.mustClick("Delete backup-zip")
	if !h.a.confirmOpenSig.Peek() || h.a.confirm.Peek().title != "Delete secret?" {
		t.Fatalf("confirm = %+v", h.a.confirm)
	}
	h.mustHave("Delete secret?", "backup-zip")
	if len(h.a.svc.SecretRefs()) != 1 {
		t.Fatal("asking must not delete")
	}
	h.a.confirm.Peek().run()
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
	h.settle()
	draft := func() rulesTool { return h.a.tl.rules.st.Peek() }
	h.editRule(func(f *ruleForm) {
		f.enc, f.keyRef = "SSE-C", "ssec-key"
		f.comp, f.level, f.pwRef = "zipaes", "-1", ""
	})
	if draft().problem() != "Choose a password reference for AES-256 ZIP" {
		t.Errorf("problem = %q", draft().problem())
	}
	h.editRule(func(f *ruleForm) { f.pwRef = "ssec-key" })
	if draft().problem() != "" {
		t.Errorf("problem = %q", draft().problem())
	}
	r := draft().draftRules()[0]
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
	tool := func() mimeTool { return m.st.Peek() }
	h.mustHave("No custom types", "Extension", "Content type")

	m.addExt.Set("XYZ")
	m.addType.Set("bad")
	h.tt.Frame()
	h.mustClick("Add")
	if tool().addErr == "" {
		t.Fatal("a type without a slash was accepted")
	}
	m.addType.Set("application/x-xyz")
	h.mustClick("Add")
	if rows := tool().rows; len(rows) != 1 || rows[0].ext != ".xyz" || rows[0].typ != "application/x-xyz" {
		t.Fatalf("rows = %+v", rows)
	}
	m.addExt.Set("xyz")
	m.addType.Set("text/plain")
	h.mustClick("Add")
	if tool().addErr == "" {
		t.Error("a duplicate extension was accepted")
	}
	m.addExt.Set("")
	m.addType.Set("")
	m.st.Update(func(t *mimeTool) { t.addErr = "" })

	// Typing in the row's box is the draft's edit.
	h.toolFill(locales.MimeContentTypeN("1"), "application/x-xyz2")
	if got := tool().rows[0].typ; got != "application/x-xyz2" {
		t.Fatalf("the row says %q", got)
	}
	m.testName.Set("movie.XYZ")
	h.settle()
	if got := tool().draftType("movie.XYZ"); got != "application/x-xyz2" {
		t.Errorf("draft type = %q", got)
	}
	h.mustHave("Draft result", "application/x-xyz2")
	if got := tool().draftType("x.nosuchext"); got != "application/octet-stream" {
		t.Errorf("fallback = %q", got)
	}
	m.testName.Set("a.xyz")
	h.tt.Frame()
	h.snap("mime-light")
	if len(h.a.svc.MIMETypes()) != 0 {
		t.Fatal("editing must not save")
	}
	h.mustClick("Save")
	h.waitFor("saved", func() bool { return h.a.svc.MIMETypes()[".xyz"] == "application/x-xyz2" })
	h.settle()
	if got := h.a.svc.ContentTypeFor("a.xyz"); got != "application/x-xyz2" || tool().dirty() {
		t.Errorf("service type %q, dirty %v", got, tool().dirty())
	}

	h.mustClick("Delete .xyz")
	if len(tool().rows) != 0 || !tool().dirty() {
		t.Fatalf("rows after delete = %+v", tool().rows)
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
	items := func() []core.MultipartUpload { return m.st.Peek().items }
	h.mustHave("No incomplete uploads", "Abort…")

	startMultipart(t, h, "big/one.bin")
	startMultipart(t, h, "big/two.bin")
	h.mustClick("Refresh")
	h.waitFor("uploads listed", func() bool { return len(items()) == 2 })
	h.settle()
	h.mustHave("big/one.bin", "big/two.bin", "Initiated", "Upload ID")
	h.snap("multipart-light")

	for _, u := range items() {
		m.sel.Add(u.UploadID)
	}
	h.tt.Frame()
	h.mustHave("2 selected")
	h.mustClick("Abort…")
	if !h.a.confirmOpenSig.Peek() || h.a.confirm.Peek().title != "Abort 2 uploads?" {
		t.Fatalf("confirm = %+v", h.a.confirm)
	}
	h.mustHave("Abort 2 uploads?", bkt)
	h.a.confirm.Peek().run()
	h.a.setConfirmOpen(false)
	h.waitFor("list emptied after the abort", func() bool { return m.st.Peek().loaded && len(items()) == 0 })
	h.settle()
	h.mustHave("No incomplete uploads")
	if !h.a.transfersOpenSig.Peek() {
		t.Error("the transfers panel did not open for the abort task")
	}
}

func TestMultipartNeedsABucketSelection(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	h.a.setScope(Scope{AccountID: h.a.accountIDSig.Peek()})
	h.a.openTool("multipart")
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
	tool := func() cfTool { return cf.st.Peek() }
	h.mustHave("E1ABC", "d1.cloudfront.net", "cdn.acme.test", "E2DEF", "Disabled", "IOLD1", "Completed", "New invalidation…")
	h.snap("cloudfront-light")

	h.mustClick("New invalidation…")
	h.waitFor("whole-bucket helper", func() bool { return tool().dlg.forBucket["E1ABC"] })
	h.mustHave("New invalidation", "Invalidate whole bucket", "Production AWS")
	h.mustClick("Invalidate whole bucket")
	if p := cf.paths.Peek(); p != "/*" {
		t.Fatalf("paths = %q", p)
	}
	h.mustClick("Invalidate")
	h.waitFor("result", func() bool { return tool().dlg.result != nil })
	h.settle()
	h.mustHave("Invalidation INEW1 · InProgress")
	if len(fake.paths) != 1 || fake.paths[0][0] != "/*" {
		t.Fatalf("paths sent = %v", fake.paths)
	}
	h.waitFor("new row", func() bool { return len(tool().invs) == 2 })

	// Polling: the status turns Completed on the next tick.
	fake.set("Completed")
	h.a.cfTick()
	h.waitFor("status polled", func() bool {
		return tool().dlg.result.Status == "Completed" && tool().invs[0].Status == "Completed"
	})
	h.mustClick("Close")
	if cf.open.Peek() {
		t.Error("dialog still open")
	}

	// The helper only appears for distributions of the bucket.
	cf.sel.Set("E2DEF")
	h.settle()
	h.a.cfOpenDialog("")
	h.waitFor("dialog", func() bool { return cf.open.Peek() && tool().dlg.forBucket != nil })
	h.settle()
	h.mustNotHave("Invalidate whole bucket")
	cf.open.Set(false)
	h.settle()

	// Opened with a browser selection.
	h.a.openInvalidation(invalidationPaths([]string{"a.txt", "dir/"}))
	h.settle()
	if p := cf.paths.Peek(); p != "/a.txt\n/dir/*" {
		t.Errorf("prefill = %q", p)
	}
}

// ---- sync jobs ---------------------------------------------------------------------------------------------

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

// syncPlan is the preview on screen, nil for none.
func syncPlan(h *harness) *core.SyncPreview { return h.a.tl.sync.pv.Peek() }

// syncEdited tells the app that the boxes of the sync form changed, as their
// OnChange does when the user types.
func syncEdited(h *harness) {
	h.a.syncOnFormEdit()
	h.tt.Frame()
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
	s.f.name.Set("Site")
	s.f.dir.Set(dir)
	s.f.acct.Set(h.env.Account.ID)
	s.f.bucket.Set("acme-website")
	s.f.prefix.Set("sync-it/")
	s.f.excludes.Set("*.tmp")
	syncEdited(h)
	h.snap("sync-editor-light")
	h.mustClick("Save")
	h.waitFor("job saved", func() bool { return len(h.a.svc.SyncJobs()) == 1 && !s.st.Peek().hasDraft })
	h.settle()
	saved := h.a.svc.SyncJobs()[0]
	if saved.Name != "Site" || saved.Direction != "upload" || saved.Remote.Bucket != "acme-website" || len(saved.Excludes) != 1 {
		t.Fatalf("saved job = %+v", saved)
	}
	h.mustHave("Site")
	if st := s.st.Peek(); st.dirty(s.f.form()) {
		t.Error("dirty right after saving")
	}

	// Preview lists the three files; the excluded one is skipped.
	h.mustClick("Preview")
	h.waitFor("preview", func() bool { return syncPlan(h) != nil })
	h.settle()
	pv := syncPlan(h)
	if pv.Uploads != 3 || pv.Deletes != 0 {
		t.Fatalf("preview = uploads %d deletes %d: %+v", pv.Uploads, pv.Deletes, pv.Actions)
	}
	h.mustHave("3 uploads", "0 deletes", "a.txt", "sub/c.txt", "All", "Changes", "Deletes", "Skipped")
	h.snap("sync-preview-light")

	// Filters.
	h.mustClick("Skipped")
	if shown := shownActions(pv, s.filter.Peek()); len(shown) != pv.Skips || (pv.Skips > 0 && shown[0].Op != "skip") {
		t.Errorf("skipped filter shows %+v", shown)
	}
	h.mustClick("All")

	// Editing the job makes the preview stale.
	s.f.prefix.Set("other/")
	syncEdited(h)
	if syncPlan(h) != nil {
		t.Fatal("the preview survived an edit")
	}
	h.mustHave("Save")
	s.f.prefix.Set("sync-it/")
	syncEdited(h)
	h.mustClick("Preview")
	h.waitFor("preview again", func() bool { return syncPlan(h) != nil })

	// A plan that deletes nothing runs from its button: the preview beside it
	// already said what it does.
	h.mustClick("Run sync")
	if h.a.confirmOpenSig.Peek() {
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
	if !h.a.transfersOpenSig.Peek() {
		t.Error("the transfers panel did not open")
	}

	// A second preview has nothing to do.
	h.mustClick("Preview")
	h.waitFor("clean preview", func() bool { return syncPlan(h) != nil })
	h.settle()
	if pv := syncPlan(h); pv.Uploads+pv.Downloads+pv.Deletes != 0 {
		t.Fatalf("second preview is not clean: %+v", pv.Actions)
	}

	// Mirror mode: the extra object is deleted, and the dialog says so.
	h.env.Srv.PutObject("acme-website", "sync-it/extra.txt", []byte("stale"), "text/plain", nil)
	s.f.mode.Set("mirror")
	syncEdited(h)
	h.mustHave("Deletes extra files at the destination")
	h.mustClick("Preview")
	h.waitFor("mirror preview", func() bool { return syncPlan(h) != nil })
	h.settle()
	pv = syncPlan(h)
	if pv.Deletes != 1 {
		t.Fatalf("mirror preview deletes = %d: %+v", pv.Deletes, pv.Actions)
	}
	h.mustHave("1 delete")
	h.mustClick("Deletes")
	if shown := shownActions(pv, s.filter.Peek()); len(shown) != 1 || shown[0].Path != "extra.txt" {
		t.Fatalf("deletes filter shows %+v", shown)
	}
	h.mustClick("Run sync")
	if !h.a.confirm.Peek().danger {
		t.Error("a sync with deletes must use the danger button")
	}
	h.mustHave("1 file will be deleted at the destination")
	h.snap("sync-confirm-deletes-light")
	h.a.confirm.Peek().run()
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
	dir := t.TempDir()
	s.f.dir.Set(dir)
	s.f.up.Set(1)
	s.f.mode.Set("mirror")
	s.f.acct.Set(h.env.Account.ID)
	s.f.bucket.Set("acme-website")
	os.WriteFile(filepath.Join(dir, "local-only.txt"), []byte("x"), 0o600)
	syncEdited(h)
	h.settle()
	h.mustClick("Preview")
	h.waitFor("preview", func() bool { return syncPlan(h) != nil })
	h.settle()
	if pv := syncPlan(h); pv.Deletes != 1 || pv.Downloads == 0 {
		t.Fatalf("preview = %+v", pv)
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
	if !h.a.confirmOpenSig.Peek() || len(h.a.svc.SyncJobs()) != 1 {
		t.Fatal("delete must ask first")
	}
	h.a.confirm.Peek().run()
	h.a.setConfirmOpen(false)
	h.waitFor("job deleted", func() bool { return len(h.a.svc.SyncJobs()) == 0 })
}

// ---- transfers panel ---------------------------------------------------------------------------------------

// ---- transfers panel ---------------------------------------------------------------------------------------

func TestTransfersCollapseWithoutTasksAndExpandOnANewTask(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if h.a.transfersOpenSig.Peek() {
		t.Fatal("the panel is open with no tasks")
	}
	// Nothing to show: no strip, so the table keeps the room.
	h.mustNotHave("Transfers", "0 active", "0 completed", "0 failed")
	h.snap("transfers-hidden-light")

	upload := func(name string) {
		_, err := h.a.svc.Upload(core.UploadRequest{Dest: h.a.scopeSig.Peek(), Paths: []string{writeTemp(t, name, []byte(name))}, Conflict: core.ConflictOverwrite})
		if err != nil {
			t.Fatal(err)
		}
	}
	upload("one.txt") // bypasses the UI, which would open the panel itself
	h.waitFor("panel opened by the new task", func() bool { return h.a.transfersOpenSig.Peek() })
	h.mustHave("Active", "Completed")
	waitTasksDone(h)

	// A manual collapse sticks while tasks exist, even when more arrive.
	h.a.setTransfersOpen(false)
	h.tt.Frame()
	before := len(h.a.tasks)
	upload("two.txt")
	h.waitFor("second upload", func() bool { return len(h.a.tasks) > before })
	waitTasksDone(h)
	if h.a.transfersOpenSig.Peek() {
		t.Error("a new task re-opened a panel the user collapsed")
	}
	h.mustHave("Transfers", "0 active", "0 failed") // tasks are on the list: the collapsed strip shows

	// Clearing the list collapses it; the next task opens it again.
	h.a.setTransfersOpen(true)
	h.tt.Frame()
	h.a.clearFinished()
	h.waitFor("tasks cleared", func() bool { return len(h.a.tasks) == 0 })
	h.tt.Frame()
	if h.a.transfersOpenSig.Peek() {
		t.Error("the panel stayed open with no tasks")
	}
	h.mustNotHave("Transfers", "0 active") // and the strip goes with the last task
	upload("three.txt")
	h.waitFor("reopened", func() bool { return h.a.transfersOpenSig.Peek() })
}

func TestSyncUnsavedEditsAskBeforeLeaving(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if _, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "Docs", LocalDir: t.TempDir(), Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website"}, Direction: "upload"}); err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	s := &h.a.tl.sync
	tool := func() syncTool { return s.st.Peek() }
	// No edits: New switches at once.
	h.mustClick("New")
	if h.a.syncDiscOpenSig.Peek() || !tool().hasDraft {
		t.Fatalf("New with no edits asked: dsc=%v draft=%v", h.a.syncDiscOpenSig.Peek(), tool().hasDraft)
	}
	h.a.syncSelect(h.a.svc.SyncJobs()[0].ID)
	h.settle()
	s.f.name.Set("Docs v2")
	syncEdited(h)
	h.mustClick("New")
	h.mustHave("Discard changes to Docs v2?", "Cancel", "Discard", "Save")
	h.snap("sync-discard-light")
	if tool().hasDraft {
		t.Fatal("switched before the user chose")
	}
	h.mustClick("Cancel")
	if h.a.syncDiscOpenSig.Peek() || s.f.name.Peek() != "Docs v2" || tool().hasDraft {
		t.Fatalf("Cancel must keep the edits: %+v", s.f.form())
	}
	h.mustClick("New")
	h.mustClick("Discard")
	if h.a.syncDiscOpenSig.Peek() || !tool().hasDraft || s.f.name.Peek() != "" {
		t.Fatalf("Discard must switch to the new draft: draft=%v name=%q", tool().hasDraft, s.f.name.Peek())
	}
	if got := h.a.svc.SyncJobs()[0].Name; got != "Docs" {
		t.Fatalf("Discard saved the edit: %q", got)
	}
	// Back with edits asks too; Save stores them and then leaves.
	s.f.name.Set("Draft")
	s.f.dir.Set(t.TempDir())
	s.f.acct.Set(h.env.Account.ID)
	s.f.bucket.Set("acme-website")
	syncEdited(h)
	h.mustClick("Back")
	h.mustHave("Discard changes to Draft?")
	// The dialog's Save sits right of Discard (the editor behind has a Save too).
	r, ok := h.tt.Find("Discard")
	if !ok {
		t.Fatal("no Discard button")
	}
	h.tt.ClickAt(ui.Point{X: r.X + r.W + 50, Y: r.Y + r.H/2})
	h.settle()
	h.waitFor("saved and left", func() bool { return len(h.a.svc.SyncJobs()) == 2 && h.a.toolSig.Peek() == "" })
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
	h.a.setAccounts([]Account{{ID: h.a.accountIDSig.Peek(), Name: "Production AWS", Provider: core.ProviderAWS}})
	if err := h.tt.RightClick("manifest.json"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !slices.Contains(h.menu(), "Invalidate…") {
		t.Fatalf("Invalidate missing for an AWS account: %q", h.menu())
	}
	h.closeMenu()
	h.a.run("invalidate", "test")
	if h.a.toolSig.Peek() != "cloudfront" {
		t.Fatalf("tool = %q", h.a.toolSig.Peek())
	}
	if p := h.a.tl.cf.st.Peek().pendingPaths; p != "/manifest.json" {
		t.Fatalf("prefill = %q", p)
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
			left, right := h.a.sidebarWSig.Peek()+dividerW, float32(testW)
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
	if n := len(h.a.tl.rules.st.Peek().items); n != 0 {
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
	h.a.confirm.Peek().run()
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

// ---- stale and slow results -----------------------------------------------------------------

func TestCloudFrontCompletionPreservesReopenedDialog(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			h := newHarness(t, "light")
			api := &controlledCF{fail: fail}
			h.a.setScope(Scope{AccountID: h.a.scopeSig.Peek().AccountID})
			h.a.tl.cf = cfState{
				api: api, st: newForm(cfTool{acct: "A", dists: []cloud.Distribution{{ID: "dist-A"}}}),
				sel: sigOf("dist-A"), open: sigOf(false), paths: sigOf(""),
			}
			cf := &h.a.tl.cf
			h.a.cfOpenDialog("/old")
			h.a.cfSubmit()
			old := nextCompletion(t, h.a)
			cf.open.Set(false)
			h.a.cfOpenDialog("/later-unsent")
			if h.a.uiCtx != nil {
				h.a.uiCtx.CloseToast("")
			}
			h.tt.Frame()
			old()
			h.tt.Frame()
			d := cf.st.Peek().dlg
			if !cf.open.Peek() || cf.paths.Peek() != "/later-unsent" || d.busy || d.err != "" || d.result != nil {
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
	st := h.a.tl.mime.st
	st.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".audit", "text/plain"}} })
	h.a.mimeSave()
	old := nextCompletion(t, h.a)
	st.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".audit", "application/json"}} })
	old()
	if m := st.Peek(); m.rows[0].typ != "application/json" || !m.dirty() || m.saving || m.saved[".audit"] != "text/plain" || h.a.svc.MIMETypes()[".audit"] != "text/plain" {
		t.Fatalf("MIME saved snapshot erased later draft: %+v", m)
	}
	h.a.mimeSave()
	nextCompletion(t, h.a)()
	if st.Peek().dirty() || h.a.svc.MIMETypes()[".audit"] != "application/json" {
		t.Fatal("later MIME edit could not be saved")
	}
}

func TestDraftSaveFailuresPreserveCurrentInput(t *testing.T) {
	t.Parallel()
	t.Run("mime", func(t *testing.T) {
		h := newHarness(t, "light")
		h.a.mimeEnter()
		st := h.a.tl.mime.st
		st.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".audit", "invalid"}} })
		h.a.mimeSave()
		old := nextCompletion(t, h.a)
		st.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".audit", "application/json"}} })
		old()
		if m := st.Peek(); m.rows[0].typ != "application/json" || !m.dirty() || m.saving || m.err == "" || len(h.a.svc.MIMETypes()) != 0 {
			t.Fatalf("MIME failure lost draft/error: rows=%v dirty=%v saving=%v err=%q", m.rows, m.dirty(), m.saving, m.err)
		}
		h.a.mimeSave()
		nextCompletion(t, h.a)()
		if m := st.Peek(); m.dirty() || m.err != "" {
			t.Fatal("corrected MIME save did not succeed")
		}
	})
	t.Run("sync", func(t *testing.T) {
		h := newHarness(t, "light")
		h.a.syncEnter()
		h.a.syncNew()
		s := &h.a.tl.sync
		s.f.name.Set("missing-folder")
		h.a.syncSave()
		old := nextCompletion(t, h.a)
		s.f.name.Set("corrected")
		s.f.dir.Set(t.TempDir())
		old()
		if st := s.st.Peek(); s.f.name.Peek() != "corrected" || !st.dirty(s.f.form()) || st.saving || st.err == "" || len(h.a.svc.SyncJobs()) != 0 {
			t.Fatalf("sync failure lost draft/error: f=%+v dirty=%v saving=%v err=%q", s.f.form(), st.dirty(s.f.form()), st.saving, st.err)
		}
		h.a.syncSave()
		nextCompletion(t, h.a)()
		if st := s.st.Peek(); st.dirty(s.f.form()) || st.err != "" {
			t.Fatal("corrected sync save did not succeed")
		}
	})
}

func TestMultipartAbortPartialUsesActualResults(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	startMultipart(t, h, "abort-ok.bin")
	startMultipart(t, h, "abort-denied.bin")
	loc := h.a.scopeSig.Peek()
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
	h.openToolView("multipart")
	m := &h.a.tl.mp
	h.waitFor("the list is shown", func() bool { return m.st.Peek().loaded })
	if h.a.uiCtx != nil {
		h.a.uiCtx.CloseToast("")
	}
	h.tt.Frame()
	h.a.follow(id, h.a.mpAborted(m.st.Peek().loc)) // the task has finished: reported at once
	h.tt.Frame()
	if !h.tt.HasText("Aborted 1 upload · Could not abort:") || !h.tt.HasText("AccessDenied") {
		t.Fatalf("partial abort toast missing; texts=%q", h.tt.Texts())
	}
	remaining, err := h.a.svc.MultipartUploads(context.Background(), loc)
	if err != nil || len(remaining) != 1 || remaining[0].Key != "abort-denied.bin" {
		t.Fatalf("server outcome=%v err=%v", remaining, err)
	}
	h.waitFor("the list is read again", func() bool {
		items := m.st.Peek().items
		return len(items) == 1 && items[0].Key == "abort-denied.bin"
	})
}

func TestSyncSavePreservesLaterEdits(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "existing"}[existing], func(t *testing.T) {
			h := newHarness(t, "light")
			h.a.syncEnter()
			h.a.syncNew()
			s := &h.a.tl.sync
			s.f.name.Set("first-name")
			s.f.dir.Set(t.TempDir())
			if existing {
				h.a.syncSave()
				nextCompletion(t, h.a)()
				s.f.name.Set("submitted-name")
			}
			submitted := s.f.name.Peek()
			left := false
			h.a.syncSave(func() { left = true })
			old := nextCompletion(t, h.a)
			s.f.name.Set("later-unsaved-name")
			old()
			st := s.st.Peek()
			if s.f.name.Peek() != "later-unsaved-name" || !st.dirty(s.f.form()) || st.saving || left || st.selID == "" || h.a.svc.SyncJobs()[0].Name != submitted {
				t.Fatalf("sync save erased later draft or left editor: f=%+v dirty=%v left=%v id=%q", s.f.form(), st.dirty(s.f.form()), left, st.selID)
			}
			h.a.syncSave(func() { left = true })
			nextCompletion(t, h.a)()
			if st := s.st.Peek(); !left || st.dirty(s.f.form()) || len(h.a.svc.SyncJobs()) != 1 || h.a.svc.SyncJobs()[0].Name != "later-unsaved-name" {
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
	h.a.tl.sync.f.name.Set("my unsaved job")
	syncEdited(h)
	h.settle()
	h.mustClick("acme-backups")
	h.settle()
	h.openToolView("sync")
	if s := &h.a.tl.sync; s.f.name.Peek() != "my unsaved job" || !s.edited() {
		t.Errorf("the draft is gone: name %q", s.f.name.Peek())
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
	if d := h.a.tl.rules.st.Peek(); !d.dirty() || len(d.items) == 0 {
		t.Errorf("the draft is gone: %d rules, dirty %v", len(d.items), d.dirty())
	}
}

// The answer of a MIME save is taken only by the tool it was made in, the
// save numbered saveGen: entered again meanwhile, the tool keeps what it
// loaded and the answer only toasts.
func TestMIMESaveAnswerGoesToItsOwnTool(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.mimeEnter()
	old := h.a.tl.mime.st
	old.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".audit", "text/plain"}} })
	h.a.mimeSave()
	if h.a.tl.mime.saveGen == 0 || !old.Peek().saving {
		t.Fatalf("the save is not numbered: gen %d, saving %v", h.a.tl.mime.saveGen, old.Peek().saving)
	}
	land := nextCompletion(t, h.a)
	h.a.mimeEnter() // the tool again, before the answer
	cur := h.a.tl.mime.st
	cur.Update(func(t *mimeTool) { t.rows = []mimeRow{{1, ".draft", "text/csv"}} })
	land()
	if m := cur.Peek(); m.saving || len(m.rows) != 1 || m.rows[0].ext != ".draft" {
		t.Fatalf("an answer for the last tool reached the new one: %+v", m)
	}
	if h.a.svc.MIMETypes()[".audit"] != "text/plain" {
		t.Fatal("the save itself was lost")
	}
}
