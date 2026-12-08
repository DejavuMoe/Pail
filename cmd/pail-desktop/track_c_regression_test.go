package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/selfupdate"
)

// Regressions of the dialogs, forms and settings: an answer or a submit that
// comes after the dialog's world changed (another account chosen, the dialog
// opened again, a newer edit made) must not touch what is on screen now.

// secondAccount adds an account on the same service as the demo account and
// returns its ID: a write meant for one of them would succeed on the other.
func (h *harness) secondAccount() string {
	h.t.Helper()
	second, err := h.env.Svc.SaveAccount(core.Account{Name: "Second", Provider: core.ProviderS3, Endpoint: h.env.Srv.URL, PathStyle: true,
		Credentials: core.CredStatic, AccessKeyID: "x"}, &core.Secrets{SecretAccessKey: "y"})
	if err != nil {
		h.t.Fatal(err)
	}
	h.a.refreshAccounts()
	return second.ID
}

func hasBucket(h *harness, name string) bool {
	return slices.Contains(h.env.Srv.Buckets(), name)
}

// #1: a dialog works on the account and bucket it opened on. A submit that
// reaches it after another account was chosen is dropped, not sent as the
// other account.
func TestStaleBucketSubmitsAfterAccountSwitchAreDropped(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	second := h.secondAccount()
	first := h.a.accountIDSig.Peek()

	t.Run("delete", func(t *testing.T) {
		h.a.openDeleteBucket("acme-logs")
		h.settle()
		h.a.mg.db.st().Update(func(f *deleteBucketState) { f.typed = "acme-logs" })
		if got := h.a.mg.db.st().Peek().target.acct; got != first {
			t.Fatalf("the dialog opened on %q, want %q", got, first)
		}
		h.a.selectAccount(second)
		h.settle()
		h.a.deleteBucket() // the Enter that was already on its way
		h.settle()
		if !hasBucket(h, "acme-logs") {
			t.Fatal("a stale submit deleted the bucket")
		}
		if h.a.mg.db.isOpen() {
			t.Error("the dialog of the other account stays open")
		}
		if got := h.a.mg.db.st().Peek().target.acct; got != first {
			t.Errorf("the dialog's account became %q", got)
		}
	})

	t.Run("create", func(t *testing.T) {
		h.a.selectAccount(first)
		h.settle()
		h.a.openNewBucket()
		h.a.mg.nb.st().Update(func(f *newBucketState) { f.name = "made-on-the-wrong-account" })
		h.a.selectAccount(second)
		h.settle()
		h.a.createBucket()
		h.settle()
		if hasBucket(h, "made-on-the-wrong-account") {
			t.Fatal("a stale submit created the bucket")
		}
	})

	t.Run("empty", func(t *testing.T) {
		h.a.selectAccount(first)
		h.settle()
		h.a.openEmptyBucket("acme-media-archive")
		h.waitFor("counted", func() bool { return h.a.mg.eb.st().Peek().state == countReady })
		h.a.selectAccount(second)
		h.settle()
		h.a.emptyBucket()
		h.settle()
		if n := h.countObjects("acme-media-archive"); n == 0 {
			t.Fatal("a stale submit emptied the bucket")
		}
	})

	t.Run("settings", func(t *testing.T) {
		h.a.selectAccount(first)
		h.settle()
		h.a.openBucketSettings("acme-logs")
		h.settle()
		h.a.selectAccount(second)
		h.settle()
		if h.a.mg.bs.isOpen() {
			t.Error("the settings of a bucket of the first account stay open on the second")
		}
		if got := h.a.mg.bs.st().Peek().target; got.acct != first || got.bucket != "acme-logs" {
			t.Errorf("the dialog's target is %+v", got)
		}
	})

	t.Run("alias", func(t *testing.T) {
		h.a.selectAccount(first)
		h.settle()
		h.a.openAliasDialog("acme-logs")
		h.a.alias.st().Update(func(f *aliasForm) { f.text = "Logs" })
		h.a.selectAccount(second)
		h.settle()
		h.a.saveAlias()
		h.settle()
		for _, ac := range h.env.Svc.Accounts() {
			if ac.BucketAliases["acme-logs"] != "" {
				t.Fatalf("account %q got the alias of a stale submit", ac.Name)
			}
		}
	})
}

// #3: the folder chooser of Settings belongs to the edit of the field it was
// opened over: a folder picked after the field was edited does not replace the
// newer text.
func TestSettingsFolderChooserDoesNotOverwriteANewerDraft(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("settings")
	h.showSetting("Default download folder")
	picked, typed := filepath.Join(t.TempDir(), "picked"), filepath.Join(t.TempDir(), "typed")
	gate := make(chan struct{})
	h.a.pick = func(bool) []string {
		<-gate
		return []string{picked}
	}
	h.a.chooseDownloadDir()
	h.fieldBefore("Choose…")
	h.replaceAndEnter(typed) // typed and entered while the chooser is up
	h.waitFor("the typed folder saved", func() bool { return h.env.Svc.Settings().DefaultDownloadDir == typed })
	close(gate)
	answer := nextCompletion(t, h.a)
	answer()
	h.settle()
	if got := h.a.sf.now().dir; got != typed {
		t.Errorf("the field shows %q after the chooser answered, want the draft %q", got, typed)
	}
	if got := h.env.Svc.Settings().DefaultDownloadDir; got != typed {
		t.Errorf("the saved folder is %q, want %q", got, typed)
	}
}

// A chooser nobody edited over still lands.
func TestSettingsFolderChooserAnswersAnUntouchedField(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.openToolView("settings")
	picked := filepath.Join(t.TempDir(), "picked")
	h.a.pick = func(bool) []string { return []string{picked} }
	h.a.chooseDownloadDir()
	nextCompletion(t, h.a)()
	h.waitFor("the picked folder saved", func() bool { return h.env.Svc.Settings().DefaultDownloadDir == picked })
	if got := h.a.sf.now().dir; got != picked {
		t.Errorf("the field shows %q, want %q", got, picked)
	}
}

// #6: the vault is read, and unlocked, off the UI thread: neither call returns
// with the answer, and the unlock dialog is the user's meanwhile.
func TestVaultReadsAndUnlockAreOffTheUIThread(t *testing.T) {
	h := newHarness(t, "light")
	h.toVault()
	h.lockNow()

	ran := false
	h.a.refreshVault(func() { ran = true })
	if ran {
		t.Fatal("refreshVault answered on the calling thread")
	}
	old := nextCompletion(t, h.a)
	if ran {
		t.Fatal("the answer ran before it was taken from the queue")
	}
	old()
	if !ran {
		t.Fatal("the answer did not run")
	}

	h.a.askUnlock("test", nil)
	if h.a.vu.unlock.isOpen() {
		t.Fatal("askUnlock opened the dialog before the lock state was read")
	}
	nextCompletion(t, h.a)()
	if !h.a.vu.unlock.isOpen() {
		t.Fatal("the dialog did not open once the lock was read")
	}

	// While the Argon2id derivation runs, the dialog is still the user's.
	h.a.vu.unlock.st().Update(func(f *pwForm) { f.pw = vaultPW })
	h.a.submitUnlock()
	if f := h.a.vu.unlock.st().Peek(); !f.busy || !h.a.vu.unlock.isOpen() {
		t.Fatalf("submitUnlock did not return with the work under way: %+v", f)
	}
	h.a.vu.unlock.st().Update(func(f *pwForm) { f.err = "" }) // the form can be written while it runs
	h.waitFor("unlocked", func() bool { return !h.a.vu.unlock.isOpen() && h.a.vu.st().Peek().state.Unlocked })
}

// #8: the answer of a dialog's write is for the form that asked. A dialog
// closed and opened again is a new form, and the old answer leaves it as it is.
func TestLateAnswersLeaveAReopenedDialogAlone(t *testing.T) {
	t.Parallel()

	t.Run("alias", func(t *testing.T) {
		h := newHarness(t, "light")
		h.a.openAliasDialog("acme-logs")
		h.a.alias.st().Update(func(f *aliasForm) { f.text = "Logs" })
		h.a.saveAlias()
		old := nextCompletion(t, h.a)
		h.a.setAliasOpen(false)
		h.a.openAliasDialog("acme-assets")
		h.a.alias.st().Update(func(f *aliasForm) { f.text = "draft" })
		old()
		h.settle()
		if f := h.a.alias.st().Peek(); !h.a.aliasOpenSig.Peek() || f.bucket != "acme-assets" || f.text != "draft" || f.busy || f.err != "" {
			t.Errorf("the old save changed the new form: open=%v %+v", h.a.aliasOpenSig.Peek(), f)
		}
		if got := h.env.Svc.Accounts()[0].BucketAliases["acme-logs"]; got != "Logs" {
			t.Errorf("the old save was lost: alias %q", got)
		}
	})

	t.Run("secrets", func(t *testing.T) {
		h := newHarness(t, "light")
		h.openToolView("rules")
		h.a.openSecrets()
		h.a.tl.secrets.st().Update(func(f *secretsForm) { f.name, f.value = "first-ref", "v1" })
		h.a.secretAdd()
		old := nextCompletion(t, h.a)
		h.a.tl.secrets.setOpen(false)
		h.a.openSecrets()
		h.a.tl.secrets.st().Update(func(f *secretsForm) { f.name = "second-ref" })
		old()
		h.settle()
		if f := h.a.tl.secrets.st().Peek(); f.name != "second-ref" || f.busy || f.err != "" {
			t.Errorf("the old add changed the new form: %+v", f)
		}
		if !slices.Contains(h.a.svc.SecretRefs(), "first-ref") {
			t.Error("the old add was lost")
		}
		if !slices.Contains(h.a.tl.secrets.st().Peek().refs, "first-ref") {
			t.Error("the list of the open dialog was not read again")
		}
	})

	t.Run("delete bucket", func(t *testing.T) {
		h := newRawHarness(t, "light", true)
		for _, name := range []string{"to-delete", "to-keep"} { // empty, so the service lets them go
			if err := h.a.svc.CreateBucket(context.Background(), h.a.accountIDSig.Peek(), name, "us-east-1", false); err != nil {
				t.Fatal(err)
			}
		}
		h.a.openDeleteBucket("to-delete")
		h.settle()
		h.a.mg.db.st().Update(func(f *deleteBucketState) { f.typed = "to-delete" })
		h.a.deleteBucket()
		old := nextCompletion(t, h.a)
		h.a.mg.db.setOpen(false)
		h.a.openDeleteBucket("to-keep")
		h.a.mg.db.st().Update(func(f *deleteBucketState) { f.typed = "to" })
		old()
		h.settle()
		if f := h.a.mg.db.st().Peek(); !h.a.mg.db.isOpen() || f.target.bucket != "to-keep" || f.typed != "to" || f.busy || f.err != "" {
			t.Errorf("the old delete changed the new form: open=%v %+v", h.a.mg.db.isOpen(), f)
		}
		if hasBucket(h, "to-delete") || !hasBucket(h, "to-keep") {
			t.Error("the old delete was lost")
		}
	})

	t.Run("empty bucket", func(t *testing.T) {
		h := newRawHarness(t, "light", true)
		h.a.openEmptyBucket("acme-media-archive")
		h.waitFor("counted", func() bool { return h.a.mg.eb.st().Peek().state == countReady })
		h.a.emptyBucket()
		old := nextCompletion(t, h.a)
		h.a.mg.eb.setOpen(false)
		h.a.openEmptyBucket("acme-backups")
		old()
		if f := h.a.mg.eb.st().Peek(); !h.a.mg.eb.isOpen() || f.target.bucket != "acme-backups" || f.state.busy() || f.err != "" {
			t.Errorf("the old empty changed the new form: open=%v %+v", h.a.mg.eb.isOpen(), f)
		}
	})
}

// #14: each download is an attempt: what an earlier one reports late, its
// progress, does not change the one that runs now.
func TestUpdateProgressOfAnEarlierAttemptIsDropped(t *testing.T) {
	h := newHarness(t, "light")
	u := &h.a.upd
	up := &selfupdate.Update{Version: "9.9.9", Size: 1000}
	var early func(done, total int64)
	attempts := 0
	release := make(chan struct{})
	u.install = func(ctx context.Context, _ *selfupdate.Update, progress func(done, total int64)) error {
		attempts++
		if attempts == 1 {
			early = progress
			return context.DeadlineExceeded // the first attempt fails
		}
		<-release
		return nil
	}
	u.update(func(s *updState) { s.phase, s.up = updFound, up })

	h.a.installUpdate()
	h.waitFor("the first attempt failed", func() bool { return u.now().phase == updFailed })
	first := u.now().attempt

	h.a.installUpdate()
	if s := u.now(); s.phase != updDownloading || s.attempt != first+1 || s.done != 0 {
		t.Fatalf("the second attempt did not start: %+v (first %d)", s, first)
	}
	early(900, 1000) // the first attempt's reader reports after it ended
	nextCompletion(t, h.a)()
	if s := u.now(); s.done != 0 || s.phase != updDownloading {
		t.Fatalf("the late progress of attempt %d changed attempt %d: %+v", first, first+1, s)
	}
	close(release)
	h.waitFor("the second attempt installed", func() bool { return u.now().phase == updReady })
}

// #14: a cancelled attempt does not undo the next one when its end arrives late.
func TestUpdateCancelledAttemptEndsOnlyItself(t *testing.T) {
	h := newHarness(t, "light")
	u := &h.a.upd
	up := &selfupdate.Update{Version: "9.9.9", Size: 1000}
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	u.install = func(ctx context.Context, _ *selfupdate.Update, _ func(done, total int64)) error {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	u.update(func(s *updState) { s.phase, s.up = updFound, up })
	h.a.installUpdate()
	<-started
	h.a.cancelUpdate()
	end := nextCompletion(t, h.a) // the cancelled attempt's end, held back
	end()
	if s := u.now(); s.phase != updFound {
		t.Fatalf("a cancelled download leaves %v, want found", s.phase)
	}
	h.a.installUpdate()
	<-started
	if s := u.now(); s.phase != updDownloading || s.attempt != 2 {
		t.Fatalf("the next attempt: %+v", s)
	}
	close(release)
	h.waitFor("installed", func() bool { return u.now().phase == updReady })
}

// #14: the settings saved just before the app closes are written: flushWrites
// waits for the last of the saves that were asked for, which follow one another.
func TestSettingsSavesDrainOnQuit(t *testing.T) {
	h := newHarness(t, "light")
	h.a.setLogToFile(true)
	h.a.setKeepRecentOps(true)
	if err := h.a.flushWrites(5 * time.Second); err != nil {
		t.Fatalf("the saves did not finish: %v", err)
	}
	st := h.env.Svc.Settings()
	if !st.LogToFile || !st.KeepRecentOps {
		t.Fatalf("a save asked for before quitting was not written: %+v", st)
	}
	if err := h.a.flushWrites(time.Millisecond); err != nil {
		t.Errorf("nothing is pending, yet the drain says %v", err)
	}
}
