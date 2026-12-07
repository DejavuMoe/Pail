package main

import (
	"context"
	"errors"
	"runtime"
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

// pwDialog is the state shared by the password dialogs. Which fields a dialog
// uses depends on the dialog; err belongs to one field, fail to the footer.
type pwDialog struct {
	open, busy, tried bool
	openSig           *ui.Signal[bool]
	old, pw, pw2      string
	err, fail         string
	// existing: creating the vault found a vault file, so its password opens it.
	// needPW: moving back to the keychain needs the password because the vault is locked.
	existing, needPW bool
}

func (d *pwDialog) set(next pwDialog) {
	sig := ensureSig(&d.openSig, false)
	next.openSig = sig
	*d = next
	sig.Set(next.open)
}

// vaultUI is the vault part of the app state.
type vaultUI struct {
	backend string          // cached Service.SecretBackend
	state   core.VaultState // cached Service.VaultState
	polling bool            // a pollVault is in flight
	// readGen numbers the reads of the cache (refreshVault); applied is the
	// newest one applied, so an answer that a newer read overtook is dropped.
	readGen, applied int
	keyringDown      bool // a secret operation reported ErrKeyringUnavailable
	// tickStop ends the ticker of vaultPoll; nil while none runs. tickers
	// counts the tickers started (tests).
	tickStop context.CancelFunc
	tickers  int

	create, unlock, change, toKeychain pwDialog
	reset                              resetState

	// retries are the actions that failed with ErrLocked, run once the vault is open.
	retries  map[string]func()
	order    []string
	lastAuto map[string]time.Time // when a key was last retried without asking
	// lastReset is the outcome of the last ResetVault, shown under the section.
	lastReset *core.VaultReset
}

type resetState struct {
	open, busy bool
	openSig    *ui.Signal[bool]
	typed, err string
	accounts   []string // names that will need their secret again
	refs       []string
	proxy      bool // the proxy password is stored and will be lost
}

func (r *resetState) set(next resetState) {
	sig := ensureSig(&r.openSig, false)
	next.openSig = sig
	*r = next
	sig.Set(next.open)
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
	v.readGen++
	gen := v.readGen
	a.bg(func() func() {
		backend, state := a.svc.SecretBackend(), a.svc.VaultState()
		return func() {
			if gen > v.applied {
				v.applied = gen
				changed := v.backend != backend || v.state != state
				v.backend, v.state = backend, state
				a.syncVaultTicker()
				if changed {
					a.notifyTool()
					a.notifyDlg()
				}
			}
			if then != nil {
				then()
			}
		}
	})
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

func (a *app) vaultMode() bool   { return a.vu.backend == core.SecretBackendVault }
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
	want := v.backend == core.SecretBackendVault && v.state.Unlocked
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
		a.vu.keyringDown = true
		a.notifyTool()
		a.notifyDlg()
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
		u.unlock.set(pwDialog{open: true})
		a.notifyDlg()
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
	a.vu.unlock.set(pwDialog{})
	a.vu.retries, a.vu.order = nil, nil
	a.notifyDlg()
}

func (a *app) submitUnlock() {
	d := &a.vu.unlock
	if d.busy {
		return
	}
	if d.pw == "" {
		d.err = locales.VaultEnterMaster()
		a.notifyDlg()
		return
	}
	pw := d.pw
	d.busy, d.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		err := a.svc.UnlockVault(pw) // Argon2id: a few tenths of a second
		return func() {
			d.busy = false
			if err != nil {
				d.setErr(err)
				a.notifyDlg()
				return
			}
			a.vu.unlock.set(pwDialog{})
			a.refreshVault(nil)
			a.toast(locales.VaultUnlocked())
			a.runRetries()
		}
	})
}

// setErr files a service error under the password field (wrong password) or in
// the footer.
func (d *pwDialog) setErr(err error) {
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
			a.refreshVault(nil)
			a.toast(locales.VaultLocked())
		}
	})
}

// ---- switching the backend --------------------------------------------------------------------

func (a *app) askBackend(choice int) {
	a.refreshVault(func() {
		if choice == 1 {
			a.vu.create.set(pwDialog{open: true, existing: a.vu.state.Exists})
		} else {
			a.vu.toKeychain.set(pwDialog{open: true, needPW: !a.vu.state.Unlocked})
		}
		a.notifyDlg()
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

func (d *pwDialog) createProblems() (pwErr, againErr string) {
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
	if d.busy {
		return
	}
	d.tried, d.err, d.fail = true, "", ""
	if p, q := d.createProblems(); p != "" || q != "" {
		a.notifyDlg()
		return
	}
	a.moveSecrets(d, core.SecretBackendVault, locales.VaultNowInVault, func(clean bool) {
		if clean {
			a.vu.keyringDown = false
		}
	})
}

func (a *app) submitToKeychain() {
	d := &a.vu.toKeychain
	if d.busy {
		return
	}
	d.tried, d.err, d.fail = true, "", ""
	if d.needPW && d.pw == "" {
		d.err = locales.VaultEnterMaster()
		a.notifyDlg()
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
	pw := d.pw
	d.busy = true
	a.notifyDlg()
	ctx, cancel := a.timeout(2 * time.Minute)
	a.bg(func() func() {
		defer cancel()
		err := a.svc.SetSecretBackend(ctx, backend, pw)
		return func() {
			a.noteKeyring(err)
			a.refreshVault(func() {
				d.busy = false
				// A cleanup failure after the switch still leaves the new backend in use.
				if err != nil && a.vaultMode() != (backend == core.SecretBackendVault) {
					d.setErr(err)
					a.notifyDlg()
					return
				}
				d.set(pwDialog{})
				moved(err == nil)
				a.notifyTool()
				a.notifyDlg()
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
	if d.busy {
		return
	}
	d.tried, d.err, d.fail = true, "", ""
	_, againErr := newPasswordProblems(d.pw, d.pw2, true)
	if d.old == "" || pwProblem(d.pw) != "" || againErr != "" {
		a.notifyDlg()
		return
	}
	old, pw := d.old, d.pw
	d.busy = true
	a.notifyDlg()
	a.bg(func() func() {
		err := a.svc.ChangeVaultPassword(old, pw)
		return func() {
			d.busy = false
			if err != nil {
				d.setErr(err)
				a.notifyDlg()
				return
			}
			a.vu.change.set(pwDialog{})
			a.refreshVault(nil)
			a.toast(locales.VaultPasswordChanged())
		}
	})
}

func (a *app) setAutoLock(minutes int) {
	a.vu.state.AutoLockMinutes = minutes
	a.notifyTool()
	a.applySetting("autolock", func(st *core.Settings) { st.VaultAutoLockMinutes = minutes }, func() { a.refreshVault(nil) })
}

// openReset lists what a reset loses before asking for the word RESET.
func (a *app) openReset() {
	a.refreshVault(nil)
	r := resetState{open: true}
	for _, ac := range a.accounts {
		if ac.Credentials == core.CredStatic && !ac.SecretMissing {
			r.accounts = append(r.accounts, ac.Name)
		}
	}
	r.refs = a.svc.SecretRefs()
	r.proxy = a.svc.Settings().Proxy.HasPassword
	a.vu.reset.set(r)
	a.notifyDlg()
}

func (a *app) submitReset() {
	r := &a.vu.reset
	if r.busy || r.typed != resetWord {
		return
	}
	r.busy, r.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		res, err := a.svc.ResetVault()
		return func() {
			r.busy = false
			if err != nil {
				r.err = humanError(err)
				a.notifyDlg()
				return
			}
			a.vu.reset.set(resetState{})
			a.closeUnlock()
			a.vu.lastReset = &res
			a.refreshVault(nil)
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
func warnNotice(msg string) {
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

func (a *app) securitySection() {
	u := &a.vu
	a.settingsGroup("security", func() {
		ui.Dynamic(func() {
			a.toolRev.Get()
			a.navRev.Get()
			a.langRev.Get()
			if u.keyringDown && !a.vaultMode() {
				warnNotice(locales.VaultNoKeychain())
			}
			if r := u.lastReset; r != nil {
				a.resetNotice(r)
			}
			a.settingsCard(func() { a.securityRows() })
		})
	})
}

// securityRows are the rows of the Security card.
func (a *app) securityRows() {
	u := &a.vu
	// The note under the label says where the secrets are now. The vault's has
	// two lines, so the algorithm names never break at their hyphens.
	notes := []string{locales.VaultStoredIn(keychainName())}
	if a.vaultMode() {
		notes = []string{locales.VaultEncryptedWith(), "(Argon2id, XChaCha20-Poly1305)"}
	}
	a.settingsRowHelp(locales.VaultStorage(), locales.VaultStorageHelp(keychainName()), "", func() {
		// The control shows the real backend; activating the other segment
		// only opens the dialog that does the move (segmentedAction: nothing
		// but a click, Enter or Space on it does).
		segmentedAction(func() int {
			a.toolRev.Get()
			if a.vaultMode() {
				return 1
			}
			return 0
		}, locales.VaultStorage(), func(sel int) {
			a.askBackend(sel)
		}, locales.VaultSystemKeychain(), locales.VaultEncryptedVault())
	}, notes...)
	if !a.vaultMode() {
		return
	}
	a.settingsRow(locales.VaultRowVault(), "", func() {
		unlocked := u.state.Unlocked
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
	a.settingsRow(locales.VaultMasterPassword(), "", func() {
		secondaryButton(locales.VaultChangePasswordEllipsis(), false).OnClick(func() {
			a.vu.change.set(pwDialog{open: true})
			a.notifyDlg()
		})
		dangerOutlineButton(locales.VaultResetEllipsis(), false).OnClick(func() {
			a.openReset()
		})
	})
	a.settingsRowHelp(locales.VaultAutoLock(), locales.VaultAutoLockHelp(), "", func() {
		a.savedMark("autolock")
		valSig := ui.NewSignal(strconv.Itoa(u.state.AutoLockMinutes))
		selectBox(locales.VaultAutoLock(), valSig, autoLockChoices(u.state.AutoLockMinutes), settingsSelW).OnChange(func() {
			n, _ := strconv.Atoi(valSig.Peek())
			a.setAutoLock(n)
		})
	})
}

// resetNotice names what the last reset left to enter again.
func (a *app) resetNotice(r *core.VaultReset) {
	var names []string
	for _, id := range r.Accounts {
		for _, ac := range a.accounts {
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
	ui.Show(func() bool {
		a.toolRev.Get()
		return a.vaultMode()
	}, func() {
		ui.Dynamic(func() {
			a.toolRev.Get()
			a.langRev.Get()
			unlocked := a.vu.state.Unlocked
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
				ui.Text(text).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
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

// pwFooter is the footer of the password dialogs: failure line, busy line,
// buttons. KeepFocus prevents clicking the submit button from stealing keyboard
// focus away from the password field when a wrong password is rejected.
func (a *app) pwFooter(d *pwDialog, busyText, action func() string, cancel, submit func()) {
	ui.Column().Style(s.Gap(8)).KeepFocus().Children(func() {
		ui.Show(func() bool {
			a.dlgRev.Get()
			return d.fail != ""
		}, func() {
			ui.Dynamic(func() {
				a.dlgRev.Get()
				if d.fail != "" {
					resultLine("circle-alert", s.Palette.Danger, d.fail)
				}
			})
		})
		ui.Show(func() bool {
			a.dlgRev.Get()
			return d.busy
		}, func() {
			loadingLine(func() string {
				a.langRev.Get()
				return busyText()
			})
		})
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			busy := func() bool {
				a.dlgRev.Get()
				return d.busy
			}
			buttonRow(func() {
				secondaryButton(locales.CommonCancel(), false).Disabled(busy).OnClick(func() {
					cancel()
				})
				primaryButton(action(), false).Disabled(busy).OnClick(func() {
					submit()
				})
			})
		})
	})
}

func (a *app) createVaultDialog() {
	d := &a.vu.create
	openSig := dlgOpenSig(d.open, &d.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if d.busy {
				d.open = true
				openSig.Set(true) // the move cannot be interrupted
				return
			}
			d.set(pwDialog{})
			a.notifyDlg()
			return
		}
		d.open = on
	})
	dialog(openSig, func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		if d.existing {
			return locales.VaultExistingTitle()
		}
		return locales.VaultCreateTitle()
	}, func() {
		pwSig := ui.NewSignal(d.pw)
		pw2Sig := ui.NewSignal(d.pw2)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			pwSig.Set(d.pw)
			pw2Sig.Set(d.pw2)
		})
		pe := func() string {
			a.dlgRev.Get()
			a.langRev.Get()
			p, _ := d.createProblems()
			return p
		}
		ce := func() string {
			a.dlgRev.Get()
			a.langRev.Get()
			_, c := d.createProblems()
			return c
		}
		if d.existing {
			mutedText(locales.VaultExistingNote())
			pwField(locales.VaultMasterPassword(), pwSig, pe, true, func() {
				d.pw = pwSig.Peek()
				d.err, d.fail = "", ""
				a.notifyDlg()
			}, a.submitCreate)
			return
		}
		mutedText(locales.VaultCreateNote())
		warnNotice(locales.VaultForgotten())
		pwField(locales.VaultMasterPassword(), pwSig, pe, true, func() {
			d.pw = pwSig.Peek()
			d.err, d.fail = "", ""
			a.notifyDlg()
		}, a.submitCreate)
		pwField(locales.VaultConfirmPassword(), pw2Sig, ce, false, func() {
			d.pw2 = pw2Sig.Peek()
			d.err, d.fail = "", ""
			a.notifyDlg()
		}, a.submitCreate)
	}, func() {
		a.pwFooter(d, locales.VaultEncrypting, func() string {
			if d.existing {
				return locales.VaultUseAction()
			}
			return locales.VaultCreateAction()
		}, func() {
			d.set(pwDialog{})
			a.notifyDlg()
		}, a.submitCreate)
	})
}

func (a *app) toKeychainDialog() {
	d := &a.vu.toKeychain
	openSig := dlgOpenSig(d.open, &d.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if d.busy {
				d.open = true
				openSig.Set(true)
				return
			}
			d.set(pwDialog{})
			a.notifyDlg()
			return
		}
		d.open = on
	})
	dialog(openSig, func() string {
		a.langRev.Get()
		return locales.VaultToKeychainTitle()
	}, func() {
		pwSig := ui.NewSignal(d.pw)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			pwSig.Set(d.pw)
		})
		mutedText(locales.VaultToKeychainNote(keychainName()))
		if d.needPW {
			pwField(locales.VaultMasterPassword(), pwSig, func() string {
				a.dlgRev.Get()
				return d.err
			}, true, func() {
				d.pw = pwSig.Peek()
				d.err, d.fail = "", ""
				a.notifyDlg()
			}, a.submitToKeychain)
		}
	}, func() {
		a.pwFooter(d, locales.VaultMoving, locales.VaultMoveAction, func() {
			d.set(pwDialog{})
			a.notifyDlg()
		}, a.submitToKeychain)
	})
}

func (a *app) changePasswordDialog() {
	d := &a.vu.change
	openSig := dlgOpenSig(d.open, &d.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if d.busy {
				d.open = true
				openSig.Set(true)
				return
			}
			d.set(pwDialog{})
			a.notifyDlg()
			return
		}
		d.open = on
	})
	dialog(openSig, func() string {
		a.langRev.Get()
		return locales.VaultChangeTitle()
	}, func() {
		oldSig := ui.NewSignal(d.old)
		pwSig := ui.NewSignal(d.pw)
		pw2Sig := ui.NewSignal(d.pw2)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			oldSig.Set(d.old)
			pwSig.Set(d.pw)
			pw2Sig.Set(d.pw2)
		})
		oldErr := func() string {
			a.dlgRev.Get()
			a.langRev.Get()
			if d.err != "" {
				return d.err
			}
			if d.tried && d.old == "" {
				return locales.VaultEnterCurrent()
			}
			return ""
		}
		pe := func() string {
			a.dlgRev.Get()
			a.langRev.Get()
			p, _ := newPasswordProblems(d.pw, d.pw2, d.tried)
			return p
		}
		ce := func() string {
			a.dlgRev.Get()
			a.langRev.Get()
			_, c := newPasswordProblems(d.pw, d.pw2, d.tried)
			return c
		}
		warnNotice(locales.VaultForgotten())
		pwField(locales.VaultCurrentPassword(), oldSig, oldErr, true, func() {
			d.old = oldSig.Peek()
			d.err, d.fail = "", ""
			a.notifyDlg()
		}, a.submitChange)
		pwField(locales.VaultNewPassword(), pwSig, pe, false, func() {
			d.pw = pwSig.Peek()
			d.err, d.fail = "", ""
			a.notifyDlg()
		}, a.submitChange)
		pwField(locales.VaultConfirmNewPassword(), pw2Sig, ce, false, func() {
			d.pw2 = pw2Sig.Peek()
			d.err, d.fail = "", ""
			a.notifyDlg()
		}, a.submitChange)
	}, func() {
		a.pwFooter(d, locales.VaultReencrypting, locales.VaultChangeAction, func() {
			d.set(pwDialog{})
			a.notifyDlg()
		}, a.submitChange)
	})
}

func (a *app) unlockDialog() {
	d := &a.vu.unlock
	openSig := dlgOpenSig(d.open, &d.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if d.busy {
				d.open = true
				openSig.Set(true)
				return
			}
			a.closeUnlock()
			return
		}
		d.open = on
	})
	dialog(openSig, func() string {
		a.langRev.Get()
		return locales.VaultUnlockTitle()
	}, func() {
		pwSig := ui.NewSignal(d.pw)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			pwSig.Set(d.pw)
		})
		mutedText(locales.VaultUnlockNote())
		pwIn := pwField(locales.VaultMasterPassword(), pwSig, func() string {
			a.dlgRev.Get()
			return d.err
		}, true, func() {
			d.pw = pwSig.Peek()
			d.err = ""
			a.notifyDlg()
		}, a.submitUnlock)
		ui.Watch(func() string {
			a.dlgRev.Get()
			if d.busy {
				return ""
			}
			return d.err
		}, func(errText, prev string) {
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
				ui.Text(locales.VaultAndMore(groupInt(len(names)-5))).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted))
				break
			}
			ui.Text(n).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true))
		}
	})
}

func (a *app) resetDialog() {
	r := &a.vu.reset
	openSig := dlgOpenSig(r.open, &r.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev {
			if r.busy {
				r.open = true
				openSig.Set(true)
				return
			}
			r.set(resetState{})
			a.notifyDlg()
			return
		}
		r.open = on
	})
	dialog(openSig, func() string {
		a.langRev.Get()
		return locales.VaultResetTitle()
	}, func() {
		typedSig := ui.NewSignal(r.typed)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			typedSig.Set(r.typed)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(locales.VaultResetLine1()).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text))
				mutedText(locales.VaultResetLine2())
			})
			if len(r.accounts) > 0 {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetAccounts())
					nameList(r.accounts)
				})
			}
			if len(r.refs) > 0 {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetRefs())
					nameList(r.refs)
				})
			}
			if r.proxy {
				ui.Column().Style(s.Gap(6)).Children(func() {
					fieldLabel(locales.VaultResetSettings())
					nameList([]string{locales.SettingsProxyPasswordName()})
				})
			}
		})
		formField(locales.VaultTypeToConfirm(resetWord), "", func() {
			in := inputBox(typedSig, locales.VaultConfirmation(), resetWord, inputOpts{mono: true, focus: true})
			in.OnChange(func() {
				r.typed = typedSig.Peek()
				r.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.submitReset()
			})
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if r.err != "" {
				resultLine("circle-alert", s.Palette.Danger, r.err)
			}
			buttonRow(func() {
				secondaryButton(locales.CommonCancel(), r.busy).OnClick(func() {
					r.set(resetState{})
					a.notifyDlg()
				})
				dangerButton(locales.VaultResetAction(), r.busy || r.typed != resetWord).OnClick(func() {
					a.submitReset()
				})
			})
		})
	})
}
