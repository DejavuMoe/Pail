package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/egoist/mygo/ui"
)

// closedPortURL is an endpoint nothing listens on.
func closedPortURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

func (h *harness) fillAccount(name, endpoint, access, secret string) {
	h.a.af.update(func(f *acctState) {
		f.provider, f.name, f.endpoint, f.access, f.secret = 1, name, endpoint, access, secret
	})
	h.settle()
}

func TestWelcomeShownWithoutAccounts(t *testing.T) {
	t.Parallel()
	env, err := newDemoEnv(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	if err := env.Svc.DeleteAccount(env.Account.ID); err != nil {
		t.Fatal(err)
	}
	h := attach(t, env, "light")
	h.mustHave("Connect an S3 account", "Add account")
	h.mustNotHave("BUCKETS", "Name", "Transfers")
	h.snap("welcome-light")
	h.mustClick("Add account")
	if !h.a.afOpenSig.Peek() {
		t.Fatal("the welcome button did not open the account dialog")
	}
	h.mustHave("Add account", "Provider", "Test connection", "Save")
}

func TestAccountDialogValidation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(false)
	h.settle()
	h.mustHave("Add account", "Provider", "Name", "Region", "Credentials", "Access key ID", "Secret access key", "Session token (optional)", "Advanced", "Test connection", "Save")
	h.mustNotHave("Endpoint", "Path-style addressing") // AWS has a fixed endpoint
	h.mustClick("Save")
	h.mustHave("Enter a name", "Enter the access key ID", "Enter the secret access key")
	if len(h.env.Svc.Accounts()) != 1 {
		t.Fatal("an invalid form was saved")
	}
	// S3-compatible shows the endpoint and path-style, and checks the URL.
	h.a.af.update(func(f *acctState) { f.provider, f.endpoint = 1, "ftp://nope" })
	h.settle()
	h.mustHave("Endpoint", "Path-style addressing", "Use an http:// or https:// URL")
	// Credentials follow the select.
	h.a.af.update(func(f *acctState) { f.creds = core.CredProfile })
	h.settle()
	h.mustHave("Profile", "Enter a profile name")
	h.mustNotHave("Secret access key")
	h.a.af.update(func(f *acctState) { f.creds = core.CredAnonymous })
	h.settle()
	h.mustNotHave("Profile", "Access key ID")
	// Advanced opens on click.
	h.mustClick("Advanced")
	h.mustHave("Role ARN", "External ID", "Session name", "Checksum mode", "Skip TLS verification")
	h.mustClick("Cancel")
	if h.a.afOpenSig.Peek() {
		t.Fatal("Cancel left the dialog open")
	}
}

func TestAccountTestConnectionSuccessAndFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(false)
	h.fillAccount("Staging", h.env.Srv.URL, "demo", "demo-secret")
	h.mustClick("Test connection")
	h.waitFor("test result", func() bool { return h.a.af.now().test == testOK || h.a.af.now().test == testFailed })
	if h.a.af.now().test != testOK {
		t.Fatalf("test against s3test failed: %s", h.a.af.now().testMsg)
	}
	h.mustHave("Connected")
	h.snap("account-dialog-light")
	if len(h.env.Svc.Accounts()) != 1 {
		t.Fatal("testing must not save the account")
	}

	h.a.af.update(func(f *acctState) { f.endpoint = closedPortURL(t) })
	h.mustClick("Test connection")
	h.waitFor("failed test", func() bool { return h.a.af.now().test == testFailed })
	if !strings.Contains(h.a.af.now().testMsg, "Can't reach the server") {
		t.Errorf("failure text = %q", h.a.af.now().testMsg)
	}
	h.mustHave("Can't reach the server")
	if len(h.env.Svc.Accounts()) != 1 {
		t.Fatal("a failed test saved the account")
	}
}

func TestAccountSaveAddsAndSwitches(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(false)
	h.fillAccount("Staging", h.env.Srv.URL, "demo", "demo-secret")
	h.a.af.update(func(f *acctState) { f.path = true })
	h.mustClick("Save")
	h.waitFor("account saved", func() bool { return len(h.env.Svc.Accounts()) == 2 && !h.a.afOpenSig.Peek() })
	accts := h.env.Svc.Accounts()
	got := accts[1]
	if got.Name != "Staging" || got.Provider != core.ProviderS3 || got.Endpoint != h.env.Srv.URL || !got.PathStyle || got.AccessKeyID != "demo" {
		t.Fatalf("saved account = %+v", got)
	}
	if h.a.accountIDSig.Peek() != got.ID {
		t.Fatalf("the new account is not selected: %q", h.a.accountIDSig.Peek())
	}
	h.waitFor("buckets of the new account", func() bool { return len(h.a.bucketsSig.Peek()) == len(demoBuckets) })
	h.mustHave("Staging")
	h.snap("accounts-switched-light")
}

func TestAccountSwitcherMenuListsAccounts(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick(demoAccountName)
	menu := h.menu()
	for _, want := range []string{demoAccountName, "Add account…", "Add account from link…", "Edit account…", "Share setup link…", "Remove account from Pail…"} {
		if !slices.Contains(menu, want) {
			t.Errorf("account menu %q missing %q", menu, want)
		}
	}
	if err := h.chooseMenu("Add account…"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.a.afOpenSig.Peek() || h.a.af.now().editing != "" {
		t.Fatalf("Add account… did not open an empty form: %+v", h.a.af)
	}
}

func TestEditAccountKeepsSecretWhenLeftEmpty(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.openAccountForm(true)
	h.settle()
	if h.a.af.now().name != demoAccountName || h.a.af.now().secret != "" || !h.a.af.now().hasSec {
		t.Fatalf("form not filled from the account: %+v", h.a.af)
	}
	h.mustHave("Edit account")
	h.a.af.update(func(f *acctState) { f.name = "Demo renamed" })
	h.mustClick("Save")
	h.waitFor("renamed", func() bool { return h.env.Svc.Accounts()[0].Name == "Demo renamed" && !h.a.afOpenSig.Peek() })
	// The old secret still works: the buckets load again.
	h.waitFor("buckets reloaded", func() bool { return len(h.a.bucketsSig.Peek()) == len(demoBuckets) && h.a.bucketsErrSig.Peek() == "" })
	h.mustHave("Demo renamed")
}

func TestRemoveAccountConfirmsAndExplains(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	second, err := h.env.Svc.SaveAccount(core.Account{Name: "Second", Provider: core.ProviderS3, Endpoint: h.env.Srv.URL, PathStyle: true,
		Credentials: core.CredStatic, AccessKeyID: "x"}, &core.Secrets{SecretAccessKey: "y"})
	if err != nil {
		t.Fatal(err)
	}
	h.a.refreshAccounts()
	h.a.selectAccount(second.ID)
	h.settle()
	h.a.askRemoveAccount()
	h.settle()
	h.mustHave("Remove account?", "Second", "not affected", "Cancel", "Remove")
	h.snap("remove-account-light")
	h.mustClick("Cancel")
	if len(h.env.Svc.Accounts()) != 2 {
		t.Fatal("cancel removed the account")
	}
	h.a.askRemoveAccount()
	h.settle()
	h.mustClick("Remove")
	h.waitFor("account removed", func() bool { return len(h.env.Svc.Accounts()) == 1 })
	h.waitFor("fell back to the other account", func() bool { return h.a.accountIDSig.Peek() == h.env.Account.ID })
	// Buckets of the cloud are untouched.
	if got := h.env.Srv.Buckets(); len(got) != len(demoBuckets) {
		t.Errorf("server buckets changed: %v", got)
	}
}

// ---- settings --------------------------------------------------------------------------------------------

// showSetting scrolls the Settings page until the row with this text is in the
// visible part of the page: the sections below the first screen start out of
// reach.
func (h *harness) showSetting(label string) {
	h.t.Helper()
	// A row clipped out of the page reports an empty box at the page's edge,
	// so a far row takes more than one scroll.
	for range 8 {
		h.tt.Frame()
		r, ok := h.tt.Find(label)
		if !ok {
			h.t.Fatalf("no settings row %q; have %q", label, h.tt.Texts())
		}
		mid := r.Y + r.H/2
		if r.H > 0 && mid >= 120 && mid <= testH-300 {
			return
		}
		h.tt.Scroll(ui.Point{X: 700, Y: 300}, 0, mid-300)
		h.settle()
	}
}

// settingRowEnd is where the controls of a Settings row end, at the height of
// its label: the right edge of the card less the inset of a row. The card is
// settingsColW wide, or what the page leaves it.
func (h *harness) settingRowEnd(label string) (x, y float32) {
	h.t.Helper()
	h.showSetting(label)
	h.tt.Frame()
	r, ok := h.tt.Find(label)
	if !ok {
		h.t.Fatalf("no settings row %q; have %q", label, h.tt.Texts())
	}
	left := r.X - settingsRowPad - 1 // the card's outline, then the inset
	right := min(left+settingsColW, h.a.lay.sidebarW+dividerW+h.a.lay.barW-settingsPad)
	return right - 1 - settingsRowPad, r.Y + r.H/2
}

// settingField clicks into the number field of a Settings row: it is
// settingsNumW wide and ends where the controls of the row end.
func (h *harness) settingField(label string) {
	h.t.Helper()
	x, y := h.settingRowEnd(label)
	h.tt.ClickAt(ui.Point{X: x - settingsNumW + 16, Y: y})
	h.settle()
}

// fieldBefore clicks into the text field that ends 8px left of the button
// showing text (a path and its "Choose…").
func (h *harness) fieldBefore(text string) {
	h.t.Helper()
	h.tt.Frame()
	r, ok := h.tt.Find(text)
	if !ok {
		h.t.Fatalf("no element shows %q; have %q", text, h.tt.Texts())
	}
	h.tt.ClickAt(ui.Point{X: r.X - 8 - 40, Y: r.Y + r.H/2})
	h.settle()
}

// editSetting focuses a field, replaces its text and presses Enter.
func (h *harness) editSetting(label, text string) {
	h.t.Helper()
	h.settingField(label)
	h.replaceAndEnter(text)
}

func TestSettingsApplyAsTheyChange(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("Settings")
	h.mustHave("Appearance", "Transfers", "Downloads", "Theme", "System", "Light", "Dark", "Concurrent uploads", "Concurrent downloads", "Bulk workers per task",
		"Part size", "MiB", "Default download folder", "Choose…")
	h.mustNotHave("Save", "Saved") // nothing to press, nothing saved yet
	h.snap("settings-light")

	// A segmented control applies on the click.
	h.mustClick("Dark")
	if h.a.opts.theme != "dark" {
		t.Fatalf("theme = %q, the switch must apply at once", h.a.opts.theme)
	}
	h.waitFor("theme saved", func() bool { return h.env.Svc.Settings().Theme == "dark" })
	h.mustHave("Saved")
	h.snap("settings-dark")

	// A number is checked when Enter is pressed: an invalid one is explained,
	// the field goes back to the saved value and nothing is written.
	h.editSetting("Part size", "1")
	h.mustHave("Enter a whole number from 5 to 5120 MiB")
	if h.a.sf.now().part != "16" || h.env.Svc.Settings().PartSizeMiB != 16 {
		t.Fatalf("an invalid part size stuck: field %q, saved %d", h.a.sf.now().part, h.env.Svc.Settings().PartSizeMiB)
	}
	h.editSetting("Concurrent uploads", "abc")
	h.mustHave("Enter a whole number from 1 to 64")
	if h.a.sf.now().upload != "8" || h.env.Svc.Settings().Limits.Upload != 8 {
		t.Fatalf("an invalid upload limit stuck: field %q", h.a.sf.now().upload)
	}

	// A valid one saves on Enter...
	h.editSetting("Part size", "32")
	h.waitFor("part size saved", func() bool { return h.env.Svc.Settings().PartSizeMiB == 32 })
	h.mustNotHave("Enter a whole number from 5 to 5120 MiB")
	// ...and on losing the focus: click the next field instead of pressing Enter.
	h.settingField("Concurrent uploads")
	h.replaceAndEnter("12") // Enter commits
	h.settingField("Concurrent downloads")
	h.tt.Key(ui.Cmd, ui.KeyA)
	h.tt.Type("6")
	h.settingField("Concurrent other tasks") // blur commits the downloads field
	h.waitFor("blur saved", func() bool { return h.env.Svc.Settings().Limits.Download == 6 })

	// A drop-down and the download folder apply too.
	h.mustClick("Keep both (rename)")
	h.mustClick("Overwrite")
	h.waitFor("policy saved", func() bool { return h.env.Svc.Settings().Conflict == core.ConflictOverwrite })

	picked := t.TempDir()
	h.a.pick = func(bool) []string { return []string{picked} }
	h.mustClick("Choose…")
	h.waitFor("folder saved", func() bool { return h.env.Svc.Settings().DefaultDownloadDir == picked })
	h.showSetting("Default download folder")
	h.fieldBefore("Choose…")
	h.replaceAndEnter("relative/path")
	h.mustHave("Use a full folder path")
	if h.a.sf.now().dir != picked || h.env.Svc.Settings().DefaultDownloadDir != picked {
		t.Fatalf("a relative folder stuck: %q", h.a.sf.now().dir)
	}
	h.mustClick("Clear download folder")
	h.waitFor("folder cleared", func() bool { return h.env.Svc.Settings().DefaultDownloadDir == "" })

	st := h.env.Svc.Settings()
	if st.PartSizeMiB != 32 || st.Limits.Upload != 12 || st.Limits.Download != 6 || st.Limits.Other != 8 || st.Theme != "dark" || st.Conflict != core.ConflictOverwrite {
		t.Fatalf("saved settings = %+v", st)
	}
	h.mustClick("Back")
	h.mustHave("Name", "Modified")
}

// A failing save is explained under its control and the control goes back.
func TestSettingsSaveFailureIsShownInline(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("Settings")
	cfg := filepath.Join(h.env.Dir, "settings.json")
	if err := os.Remove(cfg); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg, 0o700); err != nil { // a folder where the file goes: the write fails
		t.Fatal(err)
	}
	h.editSetting("Part size", "64")
	h.waitFor("failure", func() bool { return strings.Contains(strings.Join(h.tt.Texts(), "\n"), "Could not save") })
	if h.a.sf.now().part != "16" {
		t.Errorf("the field kept %q after the save failed", h.a.sf.now().part)
	}
}

// ---- settings saved in order -----------------------------------------------------------------------------

func refuseConfigWrite(t *testing.T, h *harness, name string) {
	t.Helper()
	p := filepath.Join(h.env.Dir, name)
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsLatestIntentSurvivesPendingSave(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.loadSettingsForm()
	initial := h.a.svc.Settings()
	h.a.settingsMu.Lock()
	h.a.sf.update(func(f *settingsState) { f.conflict = string(core.ConflictOverwrite) })
	h.a.commitConflict()
	h.a.sf.update(func(f *settingsState) { f.conflict = string(initial.Conflict) })
	h.a.commitConflict()
	h.a.sf.update(func(f *settingsState) { f.part = "32" })
	h.a.commitNumber(numSettings[4])
	h.a.sf.update(func(f *settingsState) { f.part = "16" })
	h.a.commitNumber(numSettings[4])
	h.a.sf.update(func(f *settingsState) { f.dir = t.TempDir() })
	h.a.commitDir()
	h.a.sf.update(func(f *settingsState) { f.dir = initial.DefaultDownloadDir })
	h.a.commitDir()
	h.a.setKeepRecentOps(true)
	h.a.settingsMu.Unlock()
	h.settle()
	got := h.a.svc.Settings()
	if got.Conflict != initial.Conflict || got.PartSizeMiB != initial.PartSizeMiB || got.DefaultDownloadDir != initial.DefaultDownloadDir || !got.KeepRecentOps {
		t.Fatalf("latest settings intent lost: initial=%+v saved=%+v", initial, got)
	}
	reopened, err := core.New(core.Options{ConfigDir: h.env.Dir, Keyring: core.NewMemoryKeyring()})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Shutdown(context.Background())
	if st := reopened.Settings(); st.Conflict != got.Conflict || st.PartSizeMiB != got.PartSizeMiB || st.DefaultDownloadDir != got.DefaultDownloadDir || !st.KeepRecentOps {
		t.Fatalf("disk differs from saved settings: %+v", st)
	}
}

func TestSettingsStaleFailureDoesNotRevertLaterIntent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.loadSettingsForm()
	refuseConfigWrite(t, h, "settings.json")
	h.a.sf.update(func(f *settingsState) { f.conflict = string(core.ConflictOverwrite) })
	h.a.commitConflict()
	old := nextCompletion(t, h.a)
	if err := os.Remove(filepath.Join(h.env.Dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	h.a.sf.update(func(f *settingsState) { f.conflict = string(core.ConflictSkip) })
	h.a.commitConflict()
	nextCompletion(t, h.a)()
	old()
	if h.a.sf.now().conflict != string(core.ConflictSkip) || h.a.sf.now().errs["conflict"] != "" || h.a.svc.Settings().Conflict != core.ConflictSkip {
		t.Fatalf("stale failure reverted a later save: form=%q err=%q saved=%q", h.a.sf.now().conflict, h.a.sf.now().errs["conflict"], h.a.svc.Settings().Conflict)
	}
}

func TestSettingsImmediateChoicesKeepLatestIntent(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.a.loadSettingsForm()
	h.a.settingsMu.Lock()
	for _, on := range []bool{true, false, true, false} {
		h.a.setTheme(map[bool]string{true: "dark", false: "light"}[on])
		h.a.setLogToFile(on)
		h.a.setKeepRecentOps(on)
		h.a.setTrayShown(on)
		h.a.setQuitWhenIdle(on)
		h.a.setCollapseTools(on)
	}
	h.a.setAutoLock(30)
	h.a.setAutoLock(0)
	h.a.settingsMu.Unlock()
	h.settle()
	st := h.a.svc.Settings()
	if st.Theme != "light" || st.LogToFile || st.KeepRecentOps || !st.HideTrayIcon || st.QuitWhenIdle || st.CollapseTools || st.VaultAutoLockMinutes != 0 {
		t.Fatalf("quick choices were saved out of order: %+v", st)
	}
}

// ---- account dialog results ------------------------------------------------------------------------------

func TestAccountCompletionPreservesReopenedDialog(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			h := newHarness(t, "light")
			h.a.openAccountForm(false)
			h.a.af.update(func(f *acctState) { f.name, f.creds = "first-account", core.CredAnonymous })
			h.a.af.update(func(f *acctState) { f.provider, f.endpoint = 1, h.env.Srv.URL })
			if fail {
				refuseConfigWrite(t, h, "accounts.json")
			}
			h.a.saveAccount()
			old := nextCompletion(t, h.a)
			h.a.setAfOpen(false)
			h.a.openAccountForm(false)
			h.a.af.update(func(f *acctState) { f.name = "later-unsent-account" })
			old()
			if open, s := h.a.afOpenSig.Peek(), h.a.af.now(); !open || s.name != "later-unsent-account" || s.saving || s.saveErr != "" || h.a.accountIDSig.Peek() != h.env.Account.ID {
				t.Fatalf("old account save changed new dialog/selection: open=%v name=%q saving=%v err=%q account=%q", open, s.name, s.saving, s.saveErr, h.a.accountIDSig.Peek())
			}
			added := slices.ContainsFunc(h.a.accountsSig.Peek(), func(a Account) bool { return a.Name == "first-account" })
			if added == fail {
				t.Fatalf("saved account missing/wrong: added=%v fail=%v", added, fail)
			}
		})
	}
}

// Closing the account dialog (Cancel) while saving edits to the currently
// selected account must still reload the sidebar buckets and listing once the
// save finishes and rebuilds the service client.
func TestAccountSaveReloadsCurrentAccountAfterCancel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	srv2 := s3test.New()
	t.Cleanup(srv2.Close)
	srv2.CreateBucket("reloaded-endpoint-bucket", false)

	h.a.openAccountForm(true)
	h.a.af.update(func(f *acctState) {
		f.provider = 1
		f.endpoint = srv2.URL
		f.path = true
	})
	h.a.saveAccount()
	done := nextCompletion(t, h.a)
	// User clicks Cancel while SaveAccount is still running.
	h.a.setAfOpen(false)
	done()
	h.settle()

	got := h.a.bucketsSig.Peek()
	if !slices.ContainsFunc(got, func(b Bucket) bool { return b.Name == "reloaded-endpoint-bucket" }) {
		t.Fatalf("current account was not reloaded after save with closed dialog; buckets=%+v", got)
	}
}

// An account that lost its secret kept showing its bucket list beside the
// "enter the secret" message.
func TestMissingSecretClearsTheBucketList(t *testing.T) {
	h := newHarness(t, "light")
	if len(h.a.bucketsSig.Peek()) == 0 {
		t.Fatal("no buckets to begin with")
	}
	for i := range h.a.accountsSig.Peek() {
		if h.a.accountsSig.Peek()[i].ID == h.a.accountIDSig.Peek() {
			h.a.accountsSig.Peek()[i].SecretMissing = true
		}
	}
	h.a.loadBuckets(false)
	h.settle()
	if h.a.bucketsFix != fixSecret || len(h.a.bucketsSig.Peek()) != 0 {
		t.Errorf("fix %d, %d buckets still listed", h.a.bucketsFix, len(h.a.bucketsSig.Peek()))
	}
}

// After a failed save, Test connection's progress and result never showed,
// and a result stayed on screen after the fields it tested were changed.
func TestAccountTestResultFollowsTheForm(t *testing.T) {
	h := newHarness(t, "light")
	h.a.openAccountForm(true)
	h.settle()
	h.a.af.update(func(f *acctState) { f.saveErr = "the keychain refused" }) // as a failed save leaves it
	h.a.testAccount()
	h.waitFor("test done", func() bool { return h.a.af.now().test == testOK })
	h.settle()
	h.mustHave("Connected")
	h.a.af.update(func(f *acctState) { f.endpoint = "http://elsewhere.invalid:9000" })
	h.settle()
	h.mustNotHave("Connected")
}

// The bucket list request on its way ends with what asked for it: the account
// opened anew or left, and the app's context as the app closes. None of them
// waits out the request's timeout.
func TestBucketListRequestEndsWithItsAccount(t *testing.T) {
	t.Parallel()
	h := newRawHarness(t, "light", true)
	h.settle()
	started, ended := make(chan struct{}, 4), make(chan struct{}, 4)
	h.env.Srv.Inject(func(r *http.Request) *s3test.Fault {
		if !isListBuckets(r) {
			return nil
		}
		started <- struct{}{}
		<-r.Context().Done() // answers only once the app gives up on it
		ended <- struct{}{}
		return nil
	})
	wait := func(ch chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("the bucket list request was not %s", what)
		}
	}
	id := h.a.accountIDSig.Peek()
	h.a.loadBuckets(false)
	wait(started, "sent")
	h.a.reloadAccount() // its settings changed: it is opened anew
	wait(ended, "canceled as the account was opened anew")
	wait(started, "sent again")
	h.a.selectAccount("")
	wait(ended, "canceled as the account was left")
	h.a.selectAccount(id)
	wait(started, "sent for the account chosen again")
	h.a.stop() // what close does first
	wait(ended, "canceled as the app closed")
	h.env.Srv.Inject(nil)
}
