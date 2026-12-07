package main

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The encrypted vault in the UI: the Security section
// of Settings, the dialogs that create, unlock, change and reset the vault, the
// lock indicator in the status bar and the retry of an action that failed
// because the vault was locked. Every service call runs on a goroutine; the
// answer comes back through post, like the rest of the app.
//
// What the UI knows of the vault is one *ui.Store[vaultState]: the backend and
// the lock state a read left (refreshVault writes them in one Update), and the
// form of each dialog as a Field of it. A view reads the part it shows through
// a Select, so a read that changes nothing wakes nothing.

const (
	minPasswordRunes = 8
	maxPasswordBytes = 1024
	resetWord        = "RESET"
)

// goos is runtime.GOOS; tests change it to see the other platforms' wording.
var goos = runtime.GOOS

// keychainName is the system secret store of this platform.
func keychainName() string {
	switch goos {
	case "windows":
		return "Windows Credential Manager"
	case "darwin":
		return "macOS Keychain"
	}
	return "Secret Service"
}

// vaultState is everything the vault screens read.
type vaultState struct {
	backend     string          // Service.SecretBackend as of the last read
	state       core.VaultState // Service.VaultState as of the last read
	keyringDown bool            // a secret operation reported ErrKeyringUnavailable
	// lastReset is the outcome of the last ResetVault, shown under the section.
	lastReset *core.VaultReset

	create, unlock, change, toKeychain pwForm
	reset                              resetForm
}

// pwForm is the form shared by the password dialogs. Which fields a dialog
// uses depends on the dialog; err belongs to one field, fail to the footer.
type pwForm struct {
	busy, tried  bool
	old, pw, pw2 string
	err, fail    string
	// existing: creating the vault found a vault file, so its password opens it.
	// needPW: moving back to the keychain needs the password because the vault is locked.
	existing, needPW bool
}

// resetForm is the form of the reset dialog.
type resetForm struct {
	busy       bool
	typed, err string
	accounts   []string // names that will need their secret again
	refs       []string
	proxy      bool // the proxy password is stored and will be lost
}

// pwDialog is one password dialog: its open flag (which mgmt.go keeps in step
// with the signal) and its form, a Field of the vault store.
type pwDialog struct {
	openFlag
	form *ui.Store[pwForm]
}

// resetDialog is the reset dialog.
type resetDialog struct {
	openFlag
	form *ui.Store[resetForm]
}

func (d *pwDialog) st() *ui.Store[pwForm] { return d.form }

// busy reports whether the dialog waits on the service.
func (d *pwDialog) busy() bool { return d.form != nil && d.form.Peek().busy }

// show opens the dialog on a new form.
func (d *pwDialog) show(f pwForm) {
	d.form.Set(f)
	d.setOpen(true)
}

// close closes the dialog and forgets what was typed.
func (d *pwDialog) close() {
	d.form.Set(pwForm{})
	d.setOpen(false)
}

func (d *resetDialog) st() *ui.Store[resetForm] { return d.form }

func (d *resetDialog) busy() bool { return d.form != nil && d.form.Peek().busy }

func (d *resetDialog) close() {
	d.form.Set(resetForm{})
	d.setOpen(false)
}

// vaultUI is the vault part of the app state.
type vaultUI struct {
	vs *ui.Store[vaultState]
	// state is the lock state as of the last read, for the code that reads it
	// when it acts (a command's Enabled): refreshVault writes it with the store.
	state   core.VaultState
	polling bool // a pollVault is in flight
	// readGen numbers the reads of the cache (refreshVault); applied is the
	// newest one applied, so an answer that a newer read overtook is dropped.
	readGen, applied int
	// fence is the newest read that a lock or backend transition overtook: its
	// answer may show the state from before the transition, so it is dropped and
	// asked again (vaultChanged).
	fence int
	// tickStop ends the ticker of vaultPoll; nil while none runs. tickers
	// counts the tickers started (tests).
	tickStop context.CancelFunc
	tickers  int

	create, unlock, change, toKeychain pwDialog
	reset                              resetDialog

	// retries are the actions that failed with ErrLocked, run once the vault is open.
	retries  map[string]func()
	order    []string
	lastAuto map[string]time.Time // when a key was last retried without asking
	// lastReset is the outcome of the last ResetVault; the store shows it.
	lastReset *core.VaultReset
}

// init makes the store and its dialog forms (idempotent; UI thread).
func (v *vaultUI) init() {
	if v.vs != nil {
		return
	}
	v.vs = ui.NewStore(vaultState{})
	v.create.form = v.vs.Field(func(st *vaultState) *pwForm { return &st.create })
	v.unlock.form = v.vs.Field(func(st *vaultState) *pwForm { return &st.unlock })
	v.change.form = v.vs.Field(func(st *vaultState) *pwForm { return &st.change })
	v.toKeychain.form = v.vs.Field(func(st *vaultState) *pwForm { return &st.toKeychain })
	v.reset.form = v.vs.Field(func(st *vaultState) *resetForm { return &st.reset })
}

// st is the vault store.
func (v *vaultUI) st() *ui.Store[vaultState] {
	v.init()
	return v.vs
}

func (v *vaultUI) modal() bool {
	return dlgIsOpen(v.create.open, v.create.openSig) ||
		dlgIsOpen(v.unlock.open, v.unlock.openSig) ||
		dlgIsOpen(v.change.open, v.change.openSig) ||
		dlgIsOpen(v.toKeychain.open, v.toKeychain.openSig) ||
		dlgIsOpen(v.reset.open, v.reset.openSig)
}

// ---- state --------------------------------------------------------------------------------

// refreshVault reads the backend and the lock state again, off the UI thread:
// VaultState stats vault.json and takes the vault's lock, which a password
// change holds across Argon2id and fsync. then (may be nil) runs on the UI
// thread once the answer is in, with the cache at least as new as that read.
// Of answers that cross, the newest read's wins.
func (a *app) refreshVault(then func()) {
	v := &a.vu
	st := v.st()
	v.readGen++
	gen := v.readGen
	a.bg(func() func() {
		backend, state := a.svc.SecretBackend(), a.svc.VaultState()
		if again := a.svc.SecretBackend(); again != backend { // the backend moved between the two reads
			backend, state = again, a.svc.VaultState()
		}
		return func() {
			if gen <= v.fence {
				// A transition finished after this read began: what it saw may be from
				// before it. Read again; the continuation waits for that answer.
				a.refreshVault(then)
				return
			}
			if gen > v.applied {
				v.applied = gen
				before := st.Peek()
				v.state = state
				last := v.lastReset
				st.Update(func(vs *vaultState) {
					vs.backend, vs.state, vs.lastReset = backend, state, last
				})
				a.syncVaultTicker()
				if before.backend != backend || before.state != state {
					a.notifyCmd() // "Lock vault" is enabled by the lock state
				}
			}
			if then != nil {
				then()
			}
		}
	})
}

// vaultChanged is refreshVault for after a lock, unlock, password change,
// backend move or reset has finished: reads that began before it are not
// applied (an older read landing first would roll the cache back), and then
// runs on a read that began after it.
func (a *app) vaultChanged(then func()) {
	a.vu.fence = a.vu.readGen
	a.refreshVault(then)
}

// pollVault is refreshVault for the reads nobody waits for (the look now and
// then at an idle auto-lock). One is in flight at a time, so a slow one is not
// stacked on.
func (a *app) pollVault() {
	v := &a.vu
	if v.polling {
		return
	}
	// A tick posted before syncVaultTicker stopped the ticker finds nothing to poll.
	if v.tickStop == nil {
		return
	}
	v.polling = true
	a.refreshVault(func() { v.polling = false })
}

func (a *app) vaultMode() bool   { return a.vu.st().Peek().backend == core.SecretBackendVault }
func (a *app) vaultLocked() bool { return a.vaultMode() && !a.vu.state.Unlocked }

// vaultPollEvery is how often vaultPoll looks at the lock without a frame.
const vaultPollEvery = 5 * time.Second

// vaultPoll refreshes the lock indicator now and then, so an idle auto-lock
// shows without a click, also while no frame is drawn (the window in the
// tray). It runs only while the vault is the backend and open, as only an
// open vault can lock by itself (syncVaultTicker); ctx ends it, and the app's.
func (a *app) vaultPoll(ctx context.Context) {
	t := time.NewTicker(vaultPollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if a.postQuiet != nil {
				a.postQuiet(a.pollVault)
			} else {
				a.post(a.pollVault)
			}
		}
	}
}

// syncVaultTicker starts vaultPoll when the vault is the backend and open,
// and stops it otherwise. With the keychain, or a vault that is locked, the
// app has no timer of its own. UI thread.
func (a *app) syncVaultTicker() {
	v := &a.vu
	cur := v.st().Peek()
	want := cur.backend == core.SecretBackendVault && cur.state.Unlocked
	switch {
	case want && v.tickStop == nil && a.ctx != nil:
		ctx, cancel := context.WithCancel(a.ctx)
		v.tickStop = cancel
		v.tickers++
		go a.vaultPoll(ctx)
	case !want && v.tickStop != nil:
		v.tickStop()
		v.tickStop = nil
	}
}

// vaultAtStart asks for the master password when the vault is the backend, is
// locked and an account needs a secret from it.
func (a *app) vaultAtStart() {
	a.refreshVault(func() {
		if !a.vaultLocked() {
			return
		}
		for _, ac := range a.accounts {
			if ac.Credentials == core.CredStatic && !ac.SecretMissing {
				a.askUnlockNow("start", nil)
				return
			}
		}
	})
}

func kindOf(err error) (core.ErrKind, bool) {
	var oe *core.OpError
	if errors.As(err, &oe) {
		return oe.Kind, true
	}
	return 0, false
}

func isLocked(err error) bool {
	k, ok := kindOf(err)
	return err != nil && (errors.Is(err, core.ErrVaultLocked) || ok && k == core.ErrLocked)
}

func isDenied(err error) bool {
	k, ok := kindOf(err)
	return ok && k == core.ErrAccessDenied
}

// noteKeyring remembers that the system keychain is missing.
func (a *app) noteKeyring(err error) {
	if err != nil && errors.Is(err, core.ErrKeyringUnavailable) {
		a.vu.st().Update(func(vs *vaultState) { vs.keyringDown = true })
	}
}

// noteErr words err for the screen and reacts to the two vault failures: a
// locked vault opens the unlock dialog and, once unlocked, runs retry (under
// key, so one action is not retried twice); a missing keychain is remembered
// for Settings and the account dialog.
func (a *app) noteErr(err error, key string, retry func()) string {
	a.noteKeyring(err)
	if isLocked(err) {
		a.askUnlock(key, retry)
	}
	return humanError(err)
}

// ---- unlock -----------------------------------------------------------------------------------

// askUnlock opens the unlock dialog. retry (may be nil) runs on the UI thread
// after a successful unlock.
func (a *app) askUnlock(key string, retry func()) {
	a.refreshVault(func() { a.askUnlockNow(key, retry) })
}

// askUnlockNow is askUnlock with the lock state just read.
func (a *app) askUnlockNow(key string, retry func()) {
	u := &a.vu
	u.init()
	if !a.vaultLocked() { // a stale answer: the vault was opened meanwhile
		if retry != nil && time.Since(u.lastAuto[key]) > 2*time.Second {
			if u.lastAuto == nil {
				u.lastAuto = map[string]time.Time{}
			}
			u.lastAuto[key] = time.Now()
			a.post(retry)
			return
		}
		if retry == nil || !a.vaultMode() {
			return
		}
	}
	if retry != nil {
		if u.retries == nil {
			u.retries = map[string]func(){}
		}
		if _, ok := u.retries[key]; !ok {
			u.order = append(u.order, key)
		}
		u.retries[key] = retry
	}
	if !u.unlock.open {
		u.unlock.show(pwForm{})
	}
}

func (a *app) runRetries() {
	u := &a.vu
	order, rs := u.order, u.retries
	u.order, u.retries = nil, nil
	for _, k := range order {
		rs[k]()
	}
}

func (a *app) closeUnlock() {
	a.vu.init()
	a.vu.unlock.close()
	a.vu.retries, a.vu.order = nil, nil
}

func (a *app) submitUnlock() {
	d := &a.vu.unlock
	st := d.st()
	f := st.Peek()
	if f.busy {
		return
	}
	if f.pw == "" {
		st.Update(func(f *pwForm) { f.err = locales.VaultEnterMaster() })
		return
	}
	pw := f.pw
	st.Update(func(f *pwForm) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		err := a.svc.UnlockVault(pw) // Argon2id: a few tenths of a second
		return func() {
			if err != nil {
				st.Update(func(f *pwForm) {
					f.busy = false
					f.setErr(err)
				})
				return
			}
			d.close()
			a.vaultChanged(nil)
			a.toast(locales.VaultUnlocked())
			a.runRetries()
		}
	})
}

// setErr files a service error under the password field (wrong password) or in
// the footer.
func (d *pwForm) setErr(err error) {
	if isDenied(err) {
		d.err = locales.VaultWrongPassword()
		return
	}
	d.fail = humanError(err)
}

func (a *app) lockVault() {
	if !a.vaultMode() {
		return
	}
	a.bg(func() func() {
		a.svc.LockVault()
		return func() {
			a.vaultChanged(nil)
			a.toast(locales.VaultLocked())
		}
	})
}

// ---- switching the backend --------------------------------------------------------------------

func (a *app) askBackend(choice int) {
	a.refreshVault(func() {
		u := &a.vu
		u.init()
		if choice == 1 {
			u.create.show(pwForm{existing: u.state.Exists})
		} else {
			u.toKeychain.show(pwForm{needPW: !u.state.Unlocked})
		}
	})
}

func pwProblem(pw string) string {
	switch {
	case utf8.RuneCountInString(pw) < minPasswordRunes:
		return locales.VaultMinChars(strconv.Itoa(minPasswordRunes))
	case len(pw) > maxPasswordBytes:
		return locales.VaultMaxBytes(strconv.Itoa(maxPasswordBytes))
	}
	return ""
}

// newPasswordProblems checks a new password and its confirmation.
func newPasswordProblems(pw, again string, tried bool) (pwErr, againErr string) {
	if tried || again != "" {
		pwErr = pwProblem(pw)
		switch {
		case again == "" && tried:
			againErr = locales.VaultEnterAgain()
		case again != "" && again != pw:
			againErr = locales.VaultMismatch()
		}
	}
	return
}

func (d pwForm) createProblems() (pwErr, againErr string) {
	if d.existing {
		if d.tried && d.pw == "" {
			pwErr = locales.VaultEnterMaster()
		}
	} else {
		pwErr, againErr = newPasswordProblems(d.pw, d.pw2, d.tried)
	}
	if pwErr == "" {
		pwErr = d.err
	}
	return
}

func (a *app) submitCreate() {
	d := &a.vu.create
	st := d.st()
	if st.Peek().busy {
		return
	}
	st.Update(func(f *pwForm) { f.tried, f.err, f.fail = true, "", "" })
	if p, q := st.Peek().createProblems(); p != "" || q != "" {
		return
	}
	a.moveSecrets(d, core.SecretBackendVault, locales.VaultNowInVault, func(clean bool) {
		if clean {
			a.vu.st().Update(func(vs *vaultState) { vs.keyringDown = false })
		}
	})
}

func (a *app) submitToKeychain() {
	d := &a.vu.toKeychain
	st := d.st()
	if st.Peek().busy {
		return
	}
	st.Update(func(f *pwForm) { f.tried, f.err, f.fail = true, "", "" })
	if f := st.Peek(); f.needPW && f.pw == "" {
		st.Update(func(f *pwForm) { f.err = locales.VaultEnterMaster() })
		return
	}
	a.moveSecrets(d, core.SecretBackendKeyring, func() string { return locales.VaultMovedTo(keychainName()) }, func(bool) {
		a.vu.retries, a.vu.order = nil, nil
	})
}

// moveSecrets moves the secrets to backend with the password in d, which the
// caller has checked. When the move does not happen the dialog shows why. Once
// it has, the dialog closes and moved runs; clean is false when a cleanup step
// after the move failed, which the toast then reports instead of ok().
func (a *app) moveSecrets(d *pwDialog, backend string, ok func() string, moved func(clean bool)) {
	st := d.st()
	pw := st.Peek().pw
	st.Update(func(f *pwForm) { f.busy = true })
	ctx, cancel := a.timeout(2 * time.Minute)
	a.bg(func() func() {
		defer cancel()
		err := a.svc.SetSecretBackend(ctx, backend, pw)
		return func() {
			a.noteKeyring(err)
			a.vaultChanged(func() {
				// A cleanup failure after the switch still leaves the new backend in use.
				if err != nil && a.vaultMode() != (backend == core.SecretBackendVault) {
					st.Update(func(f *pwForm) {
						f.busy = false
						f.setErr(err)
					})
					return
				}
				d.close()
				moved(err == nil)
				if err != nil {
					a.toast(humanError(err))
					return
				}
				a.toast(ok())
			})
		}
	})
}

func (a *app) submitChange() {
	d := &a.vu.change
	st := d.st()
	if st.Peek().busy {
		return
	}
	st.Update(func(f *pwForm) { f.tried, f.err, f.fail = true, "", "" })
	f := st.Peek()
	_, againErr := newPasswordProblems(f.pw, f.pw2, true)
	if f.old == "" || pwProblem(f.pw) != "" || againErr != "" {
		return
	}
	old, pw := f.old, f.pw
	st.Update(func(f *pwForm) { f.busy = true })
	a.bg(func() func() {
		err := a.svc.ChangeVaultPassword(old, pw)
		return func() {
			if err != nil {
				st.Update(func(f *pwForm) {
					f.busy = false
					f.setErr(err)
				})
				return
			}
			d.close()
			a.vaultChanged(nil)
			a.toast(locales.VaultPasswordChanged())
		}
	})
}

func (a *app) setAutoLock(minutes int) {
	v := &a.vu
	v.state.AutoLockMinutes = minutes
	v.st().Update(func(vs *vaultState) { vs.state.AutoLockMinutes = minutes })
	a.applySetting("autolock", func(st *core.Settings) { st.VaultAutoLockMinutes = minutes }, func() { a.refreshVault(nil) })
}

// openReset lists what a reset loses before asking for the word RESET.
func (a *app) openReset() {
	u := &a.vu
	u.init()
	a.refreshVault(nil)
	var r resetForm
	for _, ac := range a.accounts {
		if ac.Credentials == core.CredStatic && !ac.SecretMissing {
			r.accounts = append(r.accounts, ac.Name)
		}
	}
	r.refs = a.svc.SecretRefs()
	r.proxy = a.svc.Settings().Proxy.HasPassword
	u.reset.form.Set(r)
	u.reset.setOpen(true)
}

func (a *app) submitReset() {
	r := &a.vu.reset
	st := r.st()
	if f := st.Peek(); f.busy || f.typed != resetWord {
		return
	}
	st.Update(func(f *resetForm) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		res, err := a.svc.ResetVault()
		return func() {
			if err != nil {
				msg := humanError(err)
				st.Update(func(f *resetForm) { f.busy, f.err = false, msg })
				return
			}
			r.close()
			a.syncSavedProxy()
			a.closeUnlock()
			a.vu.lastReset = &res
			a.vu.st().Update(func(vs *vaultState) { vs.lastReset = &res })
			a.vaultChanged(nil)
			a.accounts = a.svc.Accounts()
			a.notifyNav()
			a.toast(locales.VaultResetDone())
			if a.account().SecretMissing {
				a.loadBuckets(true)
			}
		}
	})
}

// ---- Settings: Security -------------------------------------------------------------------------

// warnNotice is a Warning-tinted line with a triangle icon; the text keeps the
// Text color so it reads at full contrast.
func warnNotice[V ui.StringValue](msg V) {
	ui.Row().Style(
		s.Gap(8), s.Padding(8, 10), s.Radius(RadiusControl), s.Align(s.Start),
		s.Background(s.Palette.Warning.Alpha(0.10)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Warning.Alpha(0.40)),
	).Children(func() {
		ui.Icon(icons.Get("triangle-alert")).Style(s.FontSize(14), s.TextColor(s.Palette.Warning), s.NoShrink(true), s.Margin(1, 0, 1, 0))
		ui.Text(msg).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
	})
}

func autoLockChoices(cur int) []choice {
	mins := []int{0, 5, 15, 30, 60}
	found := false
	for _, m := range mins {
		found = found || m == cur
	}
	if !found {
		mins = append(mins, cur)
	}
	out := make([]choice, 0, len(mins))
	for _, m := range mins {
		label := locales.VaultNever()
		if m >= 1 {
			label = locales.VaultMinutes(m)
		}
		out = append(out, choice{strconv.Itoa(m), label})
	}
	return out
}

// vaultSelects are the parts of the vault store the screens read.
type vaultSelects struct {
	mode      *ui.Memo[bool] // the vault is the backend
	unlocked  *ui.Memo[bool]
	autoLock  *ui.Memo[int]
	noKeyring *ui.Memo[bool] // the keychain is missing and the vault is not in use
	last      *ui.Memo[*core.VaultReset]
}

func (a *app) vaultSelects() vaultSelects {
	st := a.vu.st()
	return vaultSelects{
		mode:     st.Select(func(v *vaultState) bool { return v.backend == core.SecretBackendVault }),
		unlocked: st.Select(func(v *vaultState) bool { return v.state.Unlocked }),
		autoLock: st.Select(func(v *vaultState) int { return v.state.AutoLockMinutes }),
		noKeyring: st.Select(func(v *vaultState) bool {
			return v.keyringDown && v.backend != core.SecretBackendVault
		}),
		last: st.Select(func(v *vaultState) *core.VaultReset { return v.lastReset }),
	}
}

func (a *app) securitySection() {
	vs := a.vaultSelects()
	a.settingsGroup("security", func() {
		ui.Show(vs.noKeyring.Get, func() {
			warnNotice(locales.VaultNoKeychain())
		})
		ui.Dynamic(func() {
			if r := vs.last.Get(); r != nil {
				a.resetNotice(r)
			}
		})
		ui.Dynamic(func() {
			vs.mode.Get()
			a.settingsCard(func() { a.securityRows(vs) })
		})
	})
}

// securityRows are the rows of the Security card; the card is made again when
// the backend changes.
func (a *app) securityRows(vs vaultSelects) {
	vault := ui.Untrack(vs.mode.Get)
	// The note under the label says where the secrets are now. The vault's has
	// two lines, so the algorithm names never break at their hyphens.
	notes := []string{locales.VaultStoredIn(keychainName())}
	if vault {
		notes = []string{locales.VaultEncryptedWith(), "(Argon2id, XChaCha20-Poly1305)"}
	}
	a.settingsRowHelp(locales.VaultStorage(), locales.VaultStorageHelp(keychainName()), "", func() {
		// The control shows the real backend; activating the other segment
		// only opens the dialog that does the move (segmentedAction: nothing
		// but a click, Enter or Space on it does).
		segmentedAction(func() int {
			if vs.mode.Get() {
				return 1
			}
			return 0
		}, locales.VaultStorage(), func(sel int) {
			a.askBackend(sel)
		}, locales.VaultSystemKeychain(), locales.VaultEncryptedVault())
	}, notes...)
	if !vault {
		return
	}
	a.settingsRow(locales.VaultRowVault(), "", func() {
		ui.Dynamic(func() {
			unlocked := vs.unlocked.Get()
			icon, text := "lock", locales.VaultStateLocked()
			if unlocked {
				icon, text = "lock-open", locales.VaultStateUnlocked()
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(88)).Children(func() {
				ui.Icon(icons.Get(icon)).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(text).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text))
			})
			if unlocked {
				secondaryButton(locales.VaultLockNow(), false).OnClick(func() {
					a.lockVault()
				})
			} else {
				secondaryButton(locales.VaultUnlockEllipsis(), false).OnClick(func() {
					a.askUnlock("settings", nil)
				})
			}
		})
	})
	a.settingsRow(locales.VaultMasterPassword(), "", func() {
		secondaryButton(locales.VaultChangePasswordEllipsis(), false).OnClick(func() {
			a.vu.change.show(pwForm{})
		})
		dangerOutlineButton(locales.VaultResetEllipsis(), false).OnClick(func() {
			a.openReset()
		})
	})
	a.settingsRowHelp(locales.VaultAutoLock(), locales.VaultAutoLockHelp(), "", func() {
		a.savedMark("autolock")
		ui.Dynamic(func() {
			cur := vs.autoLock.Get()
			valSig := ui.NewSignal(strconv.Itoa(cur))
			selectBox(locales.VaultAutoLock(), valSig, autoLockChoices(cur), settingsSelW).OnChange(func() {
				n, _ := strconv.Atoi(valSig.Peek())
				a.setAutoLock(n)
			})
		})
	})
}

// resetNotice names what the last reset left to enter again.
func (a *app) resetNotice(r *core.VaultReset) {
	var names []string
	for _, id := range r.Accounts {
		for _, ac := range a.accountsSig.Get() {
			if ac.ID == id && ac.SecretMissing {
				names = append(names, ac.Name)
			}
		}
	}
	if len(names) > 0 {
		warnNotice(locales.VaultSecretMissingFor(strings.Join(names, ", ")))
	}
	if len(r.Refs) > 0 {
		warnNotice(locales.VaultRefsLost(strings.Join(r.Refs, ", ")))
	}
	if r.Proxy {
		warnNotice(locales.VaultProxyPasswordLost())
	}
}

// ---- status bar -----------------------------------------------------------------------------------

// lockIndicator is the lock in the status bar: shown only with the vault
// backend, an icon and a word (the shape changes, not only the color); a click
// locks, or opens the unlock dialog.
func (a *app) lockIndicator() {
	vs := a.vaultSelects()
	ui.Show(vs.mode.Get, func() {
		ui.Dynamic(func() {
			unlocked := vs.unlocked.Get()
			icon, text, tip := "lock", locales.VaultLocked(), locales.VaultLockedTip()
			if unlocked {
				icon, text, tip = "lock-open", locales.VaultUnlocked(), locales.VaultUnlockedTip()
			}
			b := ui.ButtonBase().Key("vaultlock").Label(text).Tooltip(tip).Style(
				s.Height(20), s.Padding(0, 6), s.Gap(5), s.Radius(RadiusSmall), s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			b.Children(func() {
				col := s.Palette.TextMuted
				if unlocked {
					col = s.Palette.Text
				}
				ui.Icon(icons.Get(icon)).Style(s.FontSize(12), s.TextColor(col))
				ui.Text(text).Style(secondaryText, s.SingleLine(true))
			})
			b.OnClick(func() {
				if unlocked {
					a.lockVault()
				} else {
					a.askUnlock("indicator", nil)
				}
			})
		})
	})
}

// ---- dialogs ------------------------------------------------------------------------------------------

func (a *app) vaultDialogs() {
	a.vu.init()
	a.createVaultDialog()
	a.toKeychainDialog()
	a.changePasswordDialog()
	a.resetDialog()
	a.unlockDialog() // on top: any dialog can need it
}

// pwField is a password input with its label and error line; Enter submits.
func pwField[E ui.StringValue](label string, value *ui.Signal[string], err E, focus bool, onChange, submit func()) *ui.TextInputElement {
	var in *ui.TextInputElement
	formField(label, err, func() {
		in = inputBox(value, label, "", inputOpts{
			password:  true,
			invalidFn: func() bool { return readStringValue(err) != "" },
			focus:     focus,
		})
		in.OnChange(func() {
			if onChange != nil {
				onChange()
			}
		})
		in.OnSubmit(func() {
			submit()
		})
	})
	return in
}

// pwOpenWatch ties a password dialog to its open signal: closing the dialog
// forgets the form (onClose, if given, does it instead), and a dialog whose
// move is under way cannot be closed.
func pwOpenWatch(d *pwDialog, onClose func()) *ui.Signal[bool] {
	openSig := d.sig()
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if d.busy() {
				d.setOpen(true) // the move cannot be interrupted
				return
			}
			d.open = false
			if onClose != nil {
				onClose()
			} else {
				d.form.Set(pwForm{})
			}
			return
		}
		d.open = on
	})
	return openSig
}

// pwFieldSig is the signal and the OnChange of one text field of a password
// form; typing clears the error of the form (and the footer's failure, unless
// keepFail).
func pwFieldSig(d *pwDialog, field func(*pwForm) *string, keepFail bool) (*ui.Signal[string], func()) {
	st := d.st()
	sig := storeSig(st, field)
	return sig, storeSet(st, sig, field, func(f *pwForm) {
		f.err = ""
		if !keepFail {
			f.fail = ""
		}
	})
}

// pwFooter is the footer of the password dialogs: failure line, busy line,
// buttons. KeepFocus prevents clicking the submit button from stealing keyboard
// focus away from the password field when a wrong password is rejected.
func (a *app) pwFooter(d *pwDialog, busyText, action func() string, cancel, submit func()) {
	st := d.st()
	fail := st.Select(func(f *pwForm) string { return f.fail })
	busy := st.Select(func(f *pwForm) bool { return f.busy })
	ui.Column().Style(s.Gap(8)).KeepFocus().Children(func() {
		ui.Show(func() bool { return fail.Get() != "" }, func() {
			resultLineBound("circle-alert", s.Palette.Danger, fail.Get)
		})
		ui.Show(busy.Get, func() {
			loadingLine(busyText)
		})
		buttonRow(func() {
			secondaryButton(locales.CommonCancel(), false).Disabled(busy.Get).OnClick(func() {
				cancel()
			})
			primaryButton(action(), false).Disabled(busy.Get).OnClick(func() {
				submit()
			})
		})
	})
}

func (a *app) createVaultDialog() {
	d := &a.vu.create
	st := d.st()
	openSig := pwOpenWatch(d, nil)
	existing := st.Select(func(f *pwForm) bool { return f.existing })
	dialog(openSig, func() string {
		if existing.Get() {
			return locales.VaultExistingTitle()
		}
		return locales.VaultCreateTitle()
	}, func() {
		pwSig, pwChange := pwFieldSig(d, func(f *pwForm) *string { return &f.pw }, false)
		pw2Sig, pw2Change := pwFieldSig(d, func(f *pwForm) *string { return &f.pw2 }, false)
		pe := st.Select(func(f *pwForm) string { p, _ := f.createProblems(); return p })
		ce := st.Select(func(f *pwForm) string { _, c := f.createProblems(); return c })
		ui.Dynamic(func() {
			if existing.Get() {
				mutedText(locales.VaultExistingNote())
				pwField(locales.VaultMasterPassword(), pwSig, pe.Get, true, pwChange, a.submitCreate)
				return
			}
			mutedText(locales.VaultCreateNote())
			warnNotice(locales.VaultForgotten())
			pwField(locales.VaultMasterPassword(), pwSig, pe.Get, true, pwChange, a.submitCreate)
			pwField(locales.VaultConfirmPassword(), pw2Sig, ce.Get, false, pw2Change, a.submitCreate)
		})
	}, func() {
		a.pwFooter(d, locales.VaultEncrypting, func() string {
			if st.Peek().existing {
				return locales.VaultUseAction()
			}
			return locales.VaultCreateAction()
		}, func() {
			d.close()
		}, a.submitCreate)
	})
}

func (a *app) toKeychainDialog() {
	d := &a.vu.toKeychain
	st := d.st()
	openSig := pwOpenWatch(d, nil)
	dialog(openSig, func() string {
		return locales.VaultToKeychainTitle()
	}, func() {
		pwSig, pwChange := pwFieldSig(d, func(f *pwForm) *string { return &f.pw }, false)
		errMsg := st.Select(func(f *pwForm) string { return f.err })
		needPW := st.Select(func(f *pwForm) bool { return f.needPW })
		mutedText(locales.VaultToKeychainNote(keychainName()))
		ui.Show(needPW.Get, func() {
			pwField(locales.VaultMasterPassword(), pwSig, errMsg.Get, true, pwChange, a.submitToKeychain)
		})
	}, func() {
		a.pwFooter(d, locales.VaultMoving, locales.VaultMoveAction, func() {
			d.close()
		}, a.submitToKeychain)
	})
}

func (a *app) changePasswordDialog() {
	d := &a.vu.change
	st := d.st()
	openSig := pwOpenWatch(d, nil)
	dialog(openSig, func() string {
		return locales.VaultChangeTitle()
	}, func() {
		oldSig, oldChange := pwFieldSig(d, func(f *pwForm) *string { return &f.old }, false)
		pwSig, pwChange := pwFieldSig(d, func(f *pwForm) *string { return &f.pw }, false)
		pw2Sig, pw2Change := pwFieldSig(d, func(f *pwForm) *string { return &f.pw2 }, false)
		oldErr := st.Select(func(f *pwForm) string {
			if f.err != "" {
				return f.err
			}
			if f.tried && f.old == "" {
				return locales.VaultEnterCurrent()
			}
			return ""
		})
		pe := st.Select(func(f *pwForm) string { p, _ := newPasswordProblems(f.pw, f.pw2, f.tried); return p })
		ce := st.Select(func(f *pwForm) string { _, c := newPasswordProblems(f.pw, f.pw2, f.tried); return c })
		warnNotice(locales.VaultForgotten())
		pwField(locales.VaultCurrentPassword(), oldSig, oldErr.Get, true, oldChange, a.submitChange)
		pwField(locales.VaultNewPassword(), pwSig, pe.Get, false, pwChange, a.submitChange)
		pwField(locales.VaultConfirmNewPassword(), pw2Sig, ce.Get, false, pw2Change, a.submitChange)
	}, func() {
		a.pwFooter(d, locales.VaultReencrypting, locales.VaultChangeAction, func() {
			d.close()
		}, a.submitChange)
	})
}

func (a *app) unlockDialog() {
	d := &a.vu.unlock
	st := d.st()
	openSig := pwOpenWatch(d, a.closeUnlock)
	dialog(openSig, func() string {
		return locales.VaultUnlockTitle()
	}, func() {
		// Typing clears the wrong-password line, and nothing else.
		pwSig, pwChange := pwFieldSig(d, func(f *pwForm) *string { return &f.pw }, true)
		errMsg := st.Select(func(f *pwForm) string { return f.err })
		mutedText(locales.VaultUnlockNote())
		pwIn := pwField(locales.VaultMasterPassword(), pwSig, errMsg.Get, true, pwChange, a.submitUnlock)
		shown := st.Select(func(f *pwForm) string {
			if f.busy {
				return ""
			}
			return f.err
		})
		ui.Watch(shown.Get, func(errText, prev string) {
			if errText != "" && prev == "" && pwIn != nil {
				pwIn.Focus()
			}
		})
	}, func() {
		a.pwFooter(d, locales.VaultUnlocking, locales.VaultUnlockAction, a.closeUnlock, a.submitUnlock)
	})
}

// nameList is the Sidebar-tinted list block of the dialogs: up to 5 names, then
// "and N more".
func nameList(names []string) {
	well(ui.Column().Style(s.Gap(2), s.Padding(8, 10))).Children(func() {
		for i, n := range names {
			if i == 5 {
				ui.Text(locales.VaultAndMore(groupInt(len(names) - 5))).Style(secondaryText)
				break
			}
			ui.Text(n).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true))
		}
	})
}

// resetLost is what the reset dialog lists.
type resetLost struct {
	accounts, refs []string
	proxy          bool
}

func (a *app) resetDialog() {
	r := &a.vu.reset
	st := r.st()
	openSig := r.sig()
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if r.busy() {
				r.setOpen(true)
				return
			}
			r.open = false
			st.Set(resetForm{})
			return
		}
		r.open = on
	})
	dialog(openSig, func() string {
		return locales.VaultResetTitle()
	}, func() {
		typedSig, typedChange := func() (*ui.Signal[string], func()) {
			field := func(f *resetForm) *string { return &f.typed }
			sig := storeSig(st, field)
			return sig, storeSet(st, sig, field, func(f *resetForm) { f.err = "" })
		}()
		lost := st.SelectFunc(func(f *resetForm) resetLost {
			return resetLost{f.accounts, f.refs, f.proxy}
		}, func(x, y resetLost) bool {
			return x.proxy == y.proxy && slices.Equal(x.accounts, y.accounts) && slices.Equal(x.refs, y.refs)
		})
		ui.Dynamic(func() {
			l := lost.Get()
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(locales.VaultResetLine1()).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text))
				mutedText(locales.VaultResetLine2())
			})
			if len(l.accounts) > 0 {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetAccounts())
					nameList(l.accounts)
				})
			}
			if len(l.refs) > 0 {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetRefs())
					nameList(l.refs)
				})
			}
			if l.proxy {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetSettings())
					nameList([]string{locales.SettingsProxyPasswordName()})
				})
			}
		})
		formField(locales.VaultTypeToConfirm(resetWord), "", func() {
			in := inputBox(typedSig, locales.VaultConfirmation(), resetWord, inputOpts{mono: true, focus: true})
			in.OnChange(typedChange)
			in.OnSubmit(func() {
				a.submitReset()
			})
		})
	}, func() {
		errMsg := st.Select(func(f *resetForm) string { return f.err })
		busy := st.Select(func(f *resetForm) bool { return f.busy })
		off := st.Select(func(f *resetForm) bool { return f.busy || f.typed != resetWord })
		ui.Show(func() bool { return errMsg.Get() != "" }, func() {
			resultLineBound("circle-alert", s.Palette.Danger, errMsg.Get)
		})
		buttonRow(func() {
			secondaryButton(locales.CommonCancel(), false).Disabled(busy.Get).OnClick(func() {
				r.close()
			})
			dangerButton(locales.VaultResetAction(), false).Disabled(off.Get).OnClick(func() {
				a.submitReset()
			})
		})
	})
}
