package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
)

// Regressions from the Wave 2 review of tracks B, C and D (codex-review-bcd):
// an action that outlived the world it was asked in (another account, another
// bucket, another form, another view) must not act, or touch what is on screen
// now.

const taggingJSON = `{"TagSet":[{"Key":"k","Value":"v"}]}`

func (h *harness) putTagging(bucket string) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.env.Svc.PutBucketConfig(ctx, h.env.Account.ID, bucket, core.ConfigTagging, taggingJSON); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) hasTagging(bucket string) bool {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	js, err := h.env.Svc.GetBucketConfig(ctx, h.env.Account.ID, bucket, core.ConfigTagging)
	return err == nil && strings.Contains(js, `"Key"`)
}

// ---- BLOCKER 1: Bucket Copy/Move never leaves the account it opened on ---------------------------

func TestBucketCopyAndMoveNeverCrossAccounts(t *testing.T) {
	t.Parallel()
	for _, move := range []bool{false, true} {
		t.Run(map[bool]string{false: "copy", true: "move"}[move], func(t *testing.T) {
			h := newRawHarness(t, "light", true)
			second := h.secondAccount()
			first := h.a.accountIDSig.Peek()
			bc := &h.a.objOps.bc

			h.a.openBucketCopy("acme-logs", move)
			h.settle()
			f := bc.data()
			if f.acct != first || f.src.AccountID != first || f.dest == "" {
				t.Fatalf("the dialog opened on %q (source %q, target %q), want %q", f.acct, f.src.AccountID, f.dest, first)
			}
			if got := f.destScope(f.acct).AccountID; got != first {
				t.Fatalf("the target is on account %q, want %q", got, first)
			}

			// Another account is chosen: the dialog goes.
			h.a.selectAccount(second)
			h.settle()
			if bc.isOpen() {
				t.Error("the dialog of the first account stays open on the second")
			}

			// A submit that is already on its way (the form still holds the first
			// account's data, and the dialog is up) writes nothing.
			bc.open.Set(true)
			before := len(h.env.Svc.Tasks())
			h.a.submitBucketCopy()
			h.settle()
			if got := len(h.env.Svc.Tasks()); got != before {
				t.Fatalf("a stale submit queued %d task(s) as the other account", got-before)
			}
			if bc.isOpen() {
				t.Error("the stale dialog stays open after the refused submit")
			}
			if bc.data().acct != first {
				t.Errorf("the dialog's account became %q", bc.data().acct)
			}
		})
	}
}

// ---- BLOCKER 2: a Remove confirmation belongs to the opening that asked ------------------------

func TestBucketConfigRemoveConfirmationIsRetiredWithItsDialog(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	h.putTagging("acme-assets")
	h.putTagging("acme-logs")
	bs := &h.a.mg.bs
	idx := 0
	for i, s := range bsSections {
		if s.cfg == core.ConfigTagging {
			idx = i
		}
	}
	sec := bsSections[idx]

	// Remove is asked in acme-assets; acme-logs is opened before it is answered.
	h.a.openBucketSettings("acme-assets")
	h.settle()
	h.a.askRemoveCfg(sec, bs.sec(sec.cfg))
	stale := h.a.confirm.Peek().run
	if !h.a.confirmOpenSig.Peek() || stale == nil {
		t.Fatal("the confirmation did not open")
	}
	h.a.openBucketSettings("acme-logs")
	h.settle()
	if h.a.confirmOpenSig.Peek() {
		t.Error("the confirmation of the dialog that went stays open")
	}
	stale() // the answer that was already on its way
	h.settle()
	if !h.hasTagging("acme-logs") {
		t.Fatal("a stale confirmation removed the tags of the bucket opened next")
	}
	if !h.hasTagging("acme-assets") {
		t.Fatal("a confirmation of a dialog that went removed its bucket's tags")
	}

	// Closing the dialog retires it too.
	h.a.askRemoveCfg(sec, bs.sec(sec.cfg))
	closed := h.a.confirm.Peek().run
	bs.setOpen(false)
	h.settle()
	if h.a.confirmOpenSig.Peek() {
		t.Error("the confirmation stays open after its dialog closed")
	}
	closed()
	h.settle()
	if !h.hasTagging("acme-logs") {
		t.Fatal("a confirmation outlived the closing of its dialog")
	}

	// Even a confirmation that was not retired checks the opening, bucket and
	// section store it was asked in before it queues the write.
	bs.setOpen(true)
	h.a.openBucketSettings("acme-assets")
	h.settle()
	h.a.askRemoveCfg(sec, bs.sec(sec.cfg))
	live := h.a.confirm.Peek().run
	bs.st().Set(bsDialog{id: nextFormID(), target: h.a.targetOf("acme-logs")}) // changed behind its back
	live()
	h.settle()
	if !h.hasTagging("acme-logs") || !h.hasTagging("acme-assets") {
		t.Fatal("a confirmation wrote after the opening it was asked in changed")
	}
}

// ---- HIGH 5 (Show Deleted): a repeated continuation token stops the scan ------------------------

// tokenServer answers every ListObjectsV2 with a truncated page whose next token
// follows tokens, counting the requests.
func tokenServer(t *testing.T, tokens ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.Contains(r.URL.RawQuery, "list-type=2") {
			http.NotFound(w, r)
			return
		}
		i := int(n.Add(1)) - 1
		next := tokens[min(i, len(tokens)-1)]
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>bkt</Name><Prefix></Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken><CommonPrefixes><Prefix>dir%d/</Prefix></CommonPrefixes></ListBucketResult>`, next, i)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestShowDeletedStopsOnARepeatedToken(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		tokens []string
		max    int32 // requests before the repeat is seen
	}{
		"X then X":        {[]string{"X"}, 2},
		"X then Y then X": {[]string{"X", "Y", "X"}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRawHarness(t, "light", true)
			srv, n := tokenServer(t, tc.tokens...)
			ac, err := h.env.Svc.SaveAccount(core.Account{Name: "Loop", Provider: core.ProviderS3, Endpoint: srv.URL, PathStyle: true,
				Credentials: core.CredStatic, AccessKeyID: "x"}, &core.Secrets{SecretAccessKey: "y"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			entries, err := h.a.collectDeleted(ctx, Scope{AccountID: ac.ID, Bucket: "bkt"})
			if !errors.Is(err, errListingLoop) {
				t.Fatalf("err = %v, want the repeated token error", err)
			}
			if entries != nil {
				t.Errorf("the scan published %d entries with its error", len(entries))
			}
			if got := n.Load(); got != tc.max {
				t.Errorf("%d list requests, want %d (none after the repeat)", got, tc.max)
			}
		})
	}
}

// ---- NIT 16: the cap numbers are in the error --------------------------------------------------

func TestVersionCapErrorsNameTheirLimit(t *testing.T) {
	t.Parallel()
	endless := func(km, vm string) (core.VersionPage, error) {
		return core.VersionPage{NextKeyMarker: km + "k", NextVersionMarker: vm + "v"}, nil
	}
	for limit, want := range map[int]string{versionPageCap: "200", deletedPageCap: "1,000"} {
		err := walkVersions(endless, "", "", limit, func(core.VersionPage) bool { return false })
		if !errors.Is(err, errVersionsCap) || !strings.Contains(err.Error(), want+" pages") {
			t.Errorf("limit %d: err = %v, want the cap error naming %q pages", limit, err, want)
		}
	}
}

// ---- MEDIUM 7: pickers go with the view that asked ----------------------------------------------

func TestSettingsFolderChooserIsRetiredByLeavingAndByANewerRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("settings")
	rig := newPickRig(h)
	older, newer := filepath.Join(t.TempDir(), "older"), filepath.Join(t.TempDir(), "newer")

	// The first answer must not win over a newer request.
	h.a.chooseDownloadDir()
	first := rig.next(t)
	h.a.chooseDownloadDir()
	second := rig.next(t)
	answerPick(t, h, rig, first, older)
	if got := h.env.Svc.Settings().DefaultDownloadDir; got != "" || h.a.sf.now().dir != "" {
		t.Fatalf("a superseded chooser answered: saved %q, field %q", got, h.a.sf.now().dir)
	}
	answerPick(t, h, rig, second, newer)
	h.waitFor("the newer folder saved", func() bool { return h.env.Svc.Settings().DefaultDownloadDir == newer })

	// A chooser still up when the page is left answers nobody.
	h.a.chooseDownloadDir()
	stale := rig.next(t)
	h.a.closeTool()
	h.settle()
	answerPick(t, h, rig, stale, older)
	h.settle()
	if got := h.env.Svc.Settings().DefaultDownloadDir; got != newer {
		t.Fatalf("a chooser answered after the Settings page was left: saved %q, want %q", got, newer)
	}
}

func TestSyncFolderChooserIsRetiredByLeavingEvenWithAKeptDraft(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("sync")
	rig := newPickRig(h)
	s := &h.a.tl.sync
	h.a.syncNew()
	s.f.name.Set("unsaved draft") // an edited draft is kept for the next visit
	h.a.syncOnFormEdit()
	if !s.edited() {
		t.Fatal("the draft is not edited")
	}
	h.a.syncChoose()
	stale := rig.next(t)
	kept := s.st
	h.a.closeTool()
	h.settle()
	h.openToolView("sync")
	if s.st != kept {
		t.Fatal("the unsaved draft was not kept: the case under test is gone")
	}
	before := s.f.dir.Peek()
	answerPick(t, h, rig, stale, "/after/leaving")
	if got := s.f.dir.Peek(); got != before {
		t.Fatalf("an old picker replaced the kept draft: dir %q, was %q", got, before)
	}
}

// ---- MEDIUM 8: a vault retry belongs to the form that asked; snapshots are fenced ----------------

func TestVaultRetryIsTiedToItsAccountForm(t *testing.T) {
	h := newHarness(t, "light")
	h.toVault()
	h.lockNow()
	accounts := len(h.env.Svc.Accounts())

	// Save of form A with the vault locked asks for the password.
	h.a.openAccountForm(false)
	h.fillAccount("Alpha", h.env.Srv.URL, "ak", "sk")
	h.a.saveAccount()
	h.waitFor("the unlock dialog", func() bool { return h.a.vu.unlock.isOpen() })
	if got := len(h.env.Svc.Accounts()); got != accounts {
		t.Fatalf("a locked save stored an account (%d)", got)
	}

	// A is closed, B is opened and edited, and the vault is unlocked.
	h.a.setAfOpen(false)
	h.a.openAccountForm(false)
	h.fillAccount("Beta", h.env.Srv.URL, "ak2", "sk2")
	h.a.vu.unlock.st().Update(func(f *pwForm) { f.pw = vaultPW })
	h.a.submitUnlock()
	h.waitFor("unlocked", func() bool { return !h.a.vu.unlock.isOpen() && h.vaultState().Unlocked })
	h.settle()
	if got := len(h.env.Svc.Accounts()); got != accounts {
		t.Fatalf("unlocking submitted the other form: %d accounts, want %d", got, accounts)
	}
	if !h.a.afOpenSig.Peek() || h.a.af.now().name != "Beta" || h.a.af.now().saving {
		t.Fatalf("form B was changed by the retry of form A: %+v", h.a.af.now())
	}
}

func TestVaultSnapshotOlderThanATransitionIsNotApplied(t *testing.T) {
	h := newHarness(t, "light")
	h.toVault()
	h.lockNow()
	if h.a.vu.st().Peek().state.Unlocked {
		t.Fatal("the vault is not locked")
	}

	// A read that sees the vault open is on its way ...
	if err := h.a.svc.UnlockVault(vaultPW); err != nil {
		t.Fatal(err)
	}
	h.a.refreshVault(nil)
	old := nextCompletion(t, h.a)
	// ... and the vault is locked again before it lands.
	h.a.svc.LockVault()
	h.a.vaultChanged(nil)
	newer := nextCompletion(t, h.a)

	old()
	if h.a.vu.st().Peek().state.Unlocked {
		t.Fatal("a snapshot from before the lock was applied: the cache says unlocked")
	}
	newer()
	h.settle()
	if h.a.vu.st().Peek().state.Unlocked {
		t.Fatal("the cache says unlocked after the newer read")
	}
}

// ---- MEDIUM 10: Multipart Abort acts only on the list it was asked of ------------------------

func TestMultipartAbortIsGatedOnTargetAndStore(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	startMultipart(t, h, "one.bin")
	startMultipart(t, h, "two.bin")
	h.openToolView("multipart")
	m := &h.a.tl.mp
	h.waitFor("the list", func() bool { return len(m.st.Peek().items) == 2 })
	h.settle()
	for _, u := range m.st.Peek().items {
		m.sel.Add(u.UploadID)
	}

	// A new prefix is asked for: until its list lands, the old rows are not
	// what Abort is for.
	m.st.Update(func(t *mpTool) { t.at.prefix = "other/"; t.reload++ })
	h.a.mpAskAbort()
	if h.a.confirmOpenSig.Peek() {
		t.Fatal("Abort was offered over the rows of the previous prefix")
	}
	m.st.Update(func(t *mpTool) { t.at.prefix = ""; t.reload++ }) // back
	h.settle()
	h.waitFor("the list again", func() bool { return m.st.Peek().shows(h.a.accountIDSig.Peek()) })

	// The confirmation is answered after the tool was opened again: the new
	// tool's choice stays.
	for _, u := range m.st.Peek().items {
		m.sel.Add(u.UploadID)
	}
	h.a.mpAskAbort()
	if !h.a.confirmOpenSig.Peek() {
		t.Fatal("Abort was not offered over the list it was asked of")
	}
	run := h.a.confirm.Peek().run
	oldSel := m.sel
	h.a.closeTool()
	h.settle()
	h.openToolView("multipart")
	h.waitFor("the new tool's list", func() bool { return len(m.st.Peek().items) == 2 })
	if m.sel == oldSel {
		t.Fatal("the tool kept its choice across the visit: the case under test is gone")
	}
	keep := m.st.Peek().items[0].UploadID
	m.sel.Add(keep)
	run()
	nextCompletion(t, h.a)()
	if !m.sel.PeekHas(keep) {
		t.Fatal("an abort of the old tool cleared the new tool's choice")
	}
}

// ---- MEDIUM 11: an accepted Sync run does not clear a newer preview -----------------------------

func TestSyncRunKeepsANewerPreview(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	job, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "J", LocalDir: dir, Direction: "upload", Mode: "new", Compare: "size_time",
		Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website", Prefix: "keep/"}})
	if err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	s := &h.a.tl.sync
	h.a.syncSelect(job.ID)
	h.settle()
	h.a.syncPreview()
	h.waitFor("the preview", func() bool { return s.pv.Peek() != nil })
	h.settle()

	h.a.syncAskRun() // accepted: the run is queued, its callback not yet run
	done := nextCompletion(t, h.a)
	newer := &core.SyncPreview{}
	s.pv.Set(newer) // meanwhile another draft's preview landed
	done()
	if s.pv.Peek() != newer {
		t.Fatal("the earlier run cleared the newer draft's preview")
	}

	// Its own preview is still dropped once the run is queued. (Another job, so
	// that what the first run uploads does not empty this one's plan.)
	h.settle()
	job2, err := h.a.svc.SaveSyncJob(core.SyncJob{Name: "J2", LocalDir: dir, Direction: "upload", Mode: "new", Compare: "size_time",
		Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website", Prefix: "keep2/"}})
	if err != nil {
		t.Fatal(err)
	}
	jobs := h.a.svc.SyncJobs()
	s.st.Update(func(t *syncTool) { t.jobs = jobs })
	h.a.syncSelect(job2.ID)
	h.settle()
	h.a.syncPreview()
	h.waitFor("the preview again", func() bool { return s.pv.Peek() != nil })
	h.settle()
	h.a.syncAskRun()
	h.settle()
	if s.pv.Peek() != nil {
		t.Fatal("the accepted run left its own preview on screen")
	}
}

// Double-clicking Run while RunSync is still starting in the background must
// not queue the same sync plan twice.
func TestSyncAskRunIgnoresDuplicateSubmitWhileInFlight(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	job, err := h.a.svc.SaveSyncJob(core.SyncJob{
		Name: "Dup", LocalDir: dir, Direction: "upload", Mode: "new", Compare: "size_time",
		Remote: Scope{AccountID: h.env.Account.ID, Bucket: "acme-website", Prefix: "dup/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.openToolView("sync")
	s := &h.a.tl.sync
	h.a.syncSelect(job.ID)
	h.settle()
	h.a.syncPreview()
	h.waitFor("preview ready", func() bool { return s.pv.Peek() != nil })
	h.settle()

	// Trigger Run twice before the background RunSync callback lands.
	h.a.syncAskRun()
	h.a.syncAskRun()
	h.settle()
	h.waitFor("sync finished", func() bool {
		ts := h.a.svc.Tasks()
		if len(ts) == 0 {
			return false
		}
		for _, task := range ts {
			if task.Status != core.StatusSucceeded {
				return false
			}
		}
		return true
	})

	groups := map[string]struct{}{}
	for _, task := range h.a.svc.Tasks() {
		groups[task.GroupID] = struct{}{}
	}
	if len(groups) != 1 {
		t.Fatalf("duplicate sync groups queued: got %d groups (%d tasks), want 1", len(groups), len(h.a.svc.Tasks()))
	}
}

// ---- MEDIUM 12: the HEAD fallback is the UI's, and admission checks the context -----------------

func TestHeadFallbackIsSetOnlyByAnAcceptedLanding(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.chooseForHeaders("README.txt")
	hd := &h.a.mg.head
	if hd.last == nil || hd.last.key != "README.txt" {
		t.Fatalf("the accepted landing is not kept as the fallback: %+v", hd.last)
	}
	kept := hd.last
	scope := kept.scope

	// An answer for another object (a superseded read) is neither accepted nor
	// kept.
	h.a.headLanded(objDetails{scope: scope, key: "other.txt"}, nil)
	if hd.last != kept {
		t.Fatalf("a superseded answer became the fallback: %+v", hd.last)
	}
	// A failed read of the same object keeps what is on show.
	h.a.headLanded(objDetails{}, errors.New("boom"))
	if got := hd.s().Peek(); got.d.key != "README.txt" {
		t.Fatalf("a failed refresh dropped the details: %+v", got)
	}
	// A failed read of an object with no accepted details is a failure.
	hd.last = nil
	h.a.headLanded(objDetails{}, errors.New("boom"))
	if got := hd.s().Peek(); !got.failed {
		t.Fatalf("a failure with no details on show was hidden: %+v", got)
	}
}

func TestMultiHeadStartsNothingWithAnEndedContext(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	var heads atomic.Int32
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.Method == http.MethodHead {
			heads.Add(1)
		}
		return nil
	})
	keys := make([]string, 40)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%02d", i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	infos, ok := h.a.headAll(ctx, h.a.scopeSig.Peek(), keys)
	if ok || infos != nil {
		t.Fatalf("headAll under an ended context reported success: %v", ok)
	}
	if n := heads.Load(); n != 0 {
		t.Fatalf("%d HEAD requests started under an ended context", n)
	}
}

// ---- MEDIUM 13: a restore does not clear a choice made again -----------------------------------

func TestRestoreChoiceTellsAReselectedItemFromTheOriginal(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	if len(h.a.rowsSig.Peek()) < 2 {
		t.Fatal("need two rows")
	}
	x, y := h.a.rowsSig.Peek()[0].Key, h.a.rowsSig.Peek()[1].Key
	h.a.selSet.Replace(x)
	c := h.a.choice()
	if !c.held(h.a) {
		t.Fatal("a fresh choice is not held")
	}
	sig := h.a.selectionSig()
	h.a.selSet.Replace(y)
	if c.held(h.a) {
		t.Fatal("another selection counted as the same choice")
	}
	h.a.selSet.Replace(x) // X -> Y -> X
	if h.a.selectionSig() != sig {
		t.Fatal("the reselected X is not the same rows: the case under test is gone")
	}
	if c.held(h.a) {
		t.Fatal("an X -> Y -> X reselection was taken for the original choice")
	}
}

// ---- MEDIUM 14: Settings reopened during a save shows the accepted value -----------------------

func TestSettingsReopenedDuringASaveShowsTheAcceptedValue(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("settings")
	ns := numSettings[7] // recent operations
	old := h.a.sf.now().recentOps

	h.a.settingsMu.Lock() // the writer is held
	released := false
	release := func() {
		if !released {
			released = true
			h.a.settingsMu.Unlock()
		}
	}
	defer release()
	h.a.sf.update(func(s *settingsState) { *ns.text(s) = "77" })
	h.a.commitNumber(ns)
	if got := h.env.Svc.Settings().RecentOps; fmt.Sprint(got) != old {
		t.Fatalf("the write was not held: %d", got)
	}

	// Leave Settings and come back while the save is pending.
	h.a.closeTool()
	h.turn()
	h.tt.Frame()
	h.a.run("tool.settings", "test")
	h.turn()
	if got := h.a.sf.now().recentOps; got != "77" {
		t.Fatalf("the reopened page shows %q, not the accepted 77 (saved is still %q)", got, old)
	}

	release()
	h.waitFor("the save to land", func() bool { return h.env.Svc.Settings().RecentOps == 77 })
	h.settle()
	if got := h.a.sf.now().recentOps; got != "77" {
		t.Fatalf("the value was rolled back to %q on landing", got)
	}
	if h.a.sf.now().saved[ns.key].IsZero() {
		t.Error("the landed save is not marked saved on the reopened page")
	}
}

func TestSettingsWriteErrorsAreRetainedForTheDrain(t *testing.T) {
	// Not parallel: it switches the language, which tests share (testLocale).
	h := newHarness(t, "light")
	if err := h.a.flushWrites(time.Second); err != nil {
		t.Fatalf("an idle writer did not drain: %v", err)
	}
	// A settings write and a language write fail: the drain reports both.
	h.a.applySetting("conflict", func(st *core.Settings) { st.Conflict = "no-such-policy" }, nil)
	h.a.langSave = func(string) error { return errors.New("disk full") }
	h.a.setLanguage("zh-Hans")
	err := h.a.flushWrites(5 * time.Second)
	if err == nil || !strings.Contains(err.Error(), "saving conflict") || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("the drain reported %v, want the settings and the language failures", err)
	}
	h.settle()
	// Later writes that work make both good.
	h.a.applySetting("conflict", func(st *core.Settings) { st.Conflict = core.ConflictSkip }, nil)
	h.a.langSave = func(string) error { return nil }
	h.a.setLanguage("")
	if err := h.a.flushWrites(5 * time.Second); err != nil {
		t.Fatalf("good writes after the failed ones are still reported failed: %v", err)
	}
	h.settle()
}

// answerPick is pickRig.answer for a test that must know the answer itself was
// queued: the rig counts every post of the app, so the ones still counted from
// earlier work are dropped first, and the app is settled before the answer.
func answerPick(t *testing.T, h *harness, r *pickRig, to chan []string, dirs ...string) {
	t.Helper()
	h.settle()
	for drained := false; !drained; {
		select {
		case <-r.posted:
		default:
			drained = true
		}
	}
	r.answer(t, h, to, dirs...)
}

// With a slot free and the context done, select may pick either: admit must
// refuse every time, and give the slot back.
func TestAdmitRefusesAnEndedContextEvenWithAFreeSlot(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sem := make(chan struct{}, 8)
	for i := 0; i < 400; i++ {
		if admit(ctx, sem) {
			t.Fatalf("attempt %d admitted a request under an ended context", i)
		}
		if len(sem) != 0 {
			t.Fatalf("attempt %d kept a slot", i)
		}
	}
	live := make(chan struct{}, 1)
	if !admit(context.Background(), live) || len(live) != 1 {
		t.Fatal("a live context was not admitted")
	}
}
