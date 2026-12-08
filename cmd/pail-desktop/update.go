package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/selfupdate"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Updates (internal/selfupdate): the Updates section of Settings checks for a
// newer release, downloads and installs it, and restarts Pail into it. The
// update replaces the command line `pail` too. With a policy other than
// Manually, Pail checks once when it starts on a new day or week and only
// says what it found; downloading and restarting wait for a click.

// updPhase is where an update stands.
type updPhase int

const (
	updIdle        updPhase = iota
	updChecking             // a check runs
	updLatest               // the last check found nothing newer
	updFound                // up is newer than the running version
	updDownloading          // up is being downloaded and installed
	updReady                // up is installed; a restart runs it
	updFailed               // the last check or install failed: err
)

// updState is what the Updates section shows: where the update stands, which one
// it is, how far its download has come. attempt numbers the downloads: what a
// download reports (progress, its end) carries the number it began with and
// counts only while the section is still at that attempt, so a cancelled
// download that finishes late cannot undo the one begun after it.
type updState struct {
	phase       updPhase
	up          *selfupdate.Update
	err         string
	done, total int64 // bytes downloaded of the update
	attempt     int
}

// updateUI is the Updates part of the app state.
type updateUI struct {
	form   *formStore[updState]
	cancel context.CancelFunc // stops the download of the attempt that is running
	// fence holds the quit back while an install replaces the files of the
	// installation, and refuses the installs that have not begun to (main).
	fence selfupdate.Fence
	// unsupported is why this installation cannot update itself, or nil.
	unsupported error

	// Hooks: the real ones are set by newApp; tests replace them.
	check    func(ctx context.Context) (*selfupdate.Update, error)
	install  func(ctx context.Context, up *selfupdate.Update, progress func(done, total int64)) error
	relaunch func()
}

// st is the section's store (made on first use).
func (u *updateUI) st() *formStore[updState] {
	if u.form == nil {
		u.form = newForm(updState{})
	}
	return u.form
}

// updater is the selfupdate.Updater for the saved source and proxy.
func (a *app) updater(ctx context.Context) (*selfupdate.Updater, error) {
	proxy, err := a.svc.ProxyURL(ctx)
	if err != nil {
		return nil, err
	}
	return &selfupdate.Updater{Current: version, Source: a.svc.Settings().Updates.Source, Proxy: proxy, Fence: &a.upd.fence}, nil
}

// initUpdates sets the real hooks; the relaunch is set by main.
func (a *app) initUpdates() {
	u := &a.upd
	u.unsupported = selfupdate.Supported(version)
	u.check = func(ctx context.Context) (*selfupdate.Update, error) {
		up, err := a.updater(ctx)
		if err != nil {
			return nil, err
		}
		return up.Check(ctx)
	}
	u.install = func(ctx context.Context, up *selfupdate.Update, progress func(done, total int64)) error {
		return up.Install(ctx, progress)
	}
	u.relaunch = func() {}
}

// checkUpdatesAtStart checks once when the policy says this start is the
// first of its day or week. It says what it found in a toast, and nothing when
// the check fails: the next start tries again.
func (a *app) checkUpdatesAtStart() {
	st := a.svc.Settings().Updates
	if a.upd.unsupported != nil || !selfupdate.Due(st.Policy, st.LastCheck, time.Now()) {
		return
	}
	a.checkUpdates(true)
}

// checkUpdates looks for a newer release; quiet is the check at start, which
// reports a failure in the log only and an update in a toast.
func (a *app) checkUpdates(quiet bool) {
	u := &a.upd
	st := u.st()
	if p := st.Peek().phase; p == updChecking || p == updDownloading || p == updReady {
		return
	}
	st.Update(func(s *updState) { s.phase, s.err = updChecking, "" })
	a.busyOps.Add(1)
	go func() {
		up, err := u.check(a.ctx)
		if err == nil {
			if err := a.svc.SetUpdateCheck(time.Now()); err != nil {
				log.Printf("updates: record the check: %v", err)
			}
		}
		a.post(func() {
			defer a.busyOps.Add(-1) // once applied
			if st.Peek().phase != updChecking {
				return
			}
			switch {
			case err != nil:
				msg := locales.UpdatesCheckFailed(updateError(err))
				st.Update(func(s *updState) { s.phase, s.err = updFailed, msg })
				if quiet {
					log.Printf("updates: %v", err)
				}
			case up == nil:
				st.Update(func(s *updState) { s.phase = updLatest })
			default:
				st.Update(func(s *updState) { s.phase, s.up = updFound, up })
				if quiet || a.toolSig.Peek() != "settings" {
					a.toastAction(locales.UpdatesAvailableToast(up.Version), locales.UpdatesView(), a.openUpdates)
				}
			}
		})
	}()
}

// installUpdate downloads and installs the update found; a download can be
// cancelled and started again. Each start is an attempt of its own: what the
// download of an earlier one reports late (its progress, its being cancelled)
// is dropped, so it cannot change the one that runs now.
func (a *app) installUpdate() {
	u := &a.upd
	st := u.st()
	cur := st.Peek()
	if cur.phase != updFound && cur.phase != updFailed || cur.up == nil {
		return
	}
	up, att := cur.up, cur.attempt+1
	ctx, cancel := context.WithCancel(a.ctx)
	u.cancel = cancel
	st.Update(func(s *updState) {
		s.phase, s.err, s.attempt = updDownloading, "", att
		s.done, s.total = 0, up.Size
	})
	a.busyOps.Add(1)
	go func() {
		var last time.Time
		err := u.install(ctx, up, func(done, total int64) {
			// About ten times a second, like the progress of a transfer.
			if now := time.Now(); now.Sub(last) >= 100*time.Millisecond || done == total {
				last = now
				a.post(func() {
					if c := st.Peek(); c.attempt == att && c.phase == updDownloading {
						st.Update(func(s *updState) { s.done, s.total = done, total })
					}
				})
			}
		})
		cancelled := ctx.Err() != nil
		cancel()
		a.post(func() {
			defer a.busyOps.Add(-1) // once applied
			if st.Peek().attempt != att {
				return // a newer attempt owns the section now
			}
			u.cancel = nil
			switch {
			case err != nil && cancelled:
				st.Update(func(s *updState) { s.phase = updFound })
			case err != nil:
				msg := locales.UpdatesInstallFailed(updateError(err))
				st.Update(func(s *updState) { s.phase, s.err = updFailed, msg })
				if a.toolSig.Peek() != "settings" {
					a.toast(msg)
				}
			default:
				st.Update(func(s *updState) { s.phase = updReady })
				a.toastAction(locales.UpdatesReadyToast(up.Version), locales.UpdatesRestart(), a.restartForUpdate)
			}
		})
	}()
}

// cancelUpdate stops the download.
func (a *app) cancelUpdate() {
	if a.upd.cancel != nil {
		a.upd.cancel()
	}
}

// restartForUpdate starts the installed update; while transfers are queued or
// running it says so and waits for another click. Paused transfers do not hold
// it back: quitting saves them (main, SaveTransfers) and they come back paused.
func (a *app) restartForUpdate() {
	if n, busy := busyTasks(a.tasks); busy {
		a.toast(locales.UpdatesRestartBusy(max(n, 1)))
		return
	}
	a.upd.relaunch()
}

// openUpdates shows the Updates section of Settings.
func (a *app) openUpdates() {
	if a.toolSig.Peek() != "settings" {
		a.openTool("settings")
	}
	a.srail.ask("updates")
}

// updateError words why a check or an install failed.
func updateError(err error) string {
	switch {
	case errors.Is(err, selfupdate.ErrDevBuild):
		return locales.UpdatesDevBuild()
	case errors.Is(err, selfupdate.ErrNotBundle):
		return locales.UpdatesNotBundle()
	case errors.Is(err, selfupdate.ErrAppImage):
		return locales.UpdatesAppImage()
	case errors.Is(err, selfupdate.ErrNotWritable):
		return locales.UpdatesNotWritable()
	}
	return humanError(err)
}

// changelogURL is the list of changes on the website, in the language shown.
func changelogURL() string {
	if strings.HasPrefix(i18n.Locale(), "zh") {
		return "https://pail.download/zh/changelog/"
	}
	return "https://pail.download/changelog/"
}

// updatePolicies and updateSources are the choices of the Updates section.
func updatePolicies() []choice {
	return []choice{
		{string(selfupdate.PolicyManual), locales.UpdatesPolicyManual()},
		{string(selfupdate.PolicyDaily), locales.UpdatesPolicyDaily()},
		{string(selfupdate.PolicyWeekly), locales.UpdatesPolicyWeekly()},
	}
}

func updateSources() []choice {
	return []choice{
		{string(selfupdate.SourceGitHub), locales.UpdatesSourceGithub()},
		{string(selfupdate.SourceMirror), locales.UpdatesSourceMirror()},
	}
}

// setUpdatePolicy and setUpdateSource save a choice of the Updates section;
// a save that fails puts the choice back to the saved one.
func (a *app) setUpdatePolicy(v string) {
	a.sf.update(func(s *settingsState) { s.updPolicy = v })
	a.applySetting("updPolicy", func(st *core.Settings) { st.Updates.Policy = selfupdate.Policy(v) }, func() {
		saved := updatePolicyValue(a.svc.Settings().Updates)
		a.sf.update(func(s *settingsState) { s.updPolicy = saved })
	})
}

func (a *app) setUpdateSource(v string) {
	a.sf.update(func(s *settingsState) { s.updSource = v })
	a.applySetting("updSource", func(st *core.Settings) { st.Updates.Source = selfupdate.Source(v) }, func() {
		saved := updateSourceValue(a.svc.Settings().Updates)
		a.sf.update(func(s *settingsState) { s.updSource = saved })
	})
}

func updatePolicyValue(st core.UpdateSettings) string {
	if st.Policy == "" {
		return string(selfupdate.PolicyManual)
	}
	return string(st.Policy)
}

func updateSourceValue(st core.UpdateSettings) string {
	if st.Source == "" {
		return string(selfupdate.SourceGitHub)
	}
	return string(st.Source)
}

// updatesSection is the Updates group of Settings: when Pail checks, where
// from, and the state of the update with what can be done next.
func (a *app) updatesSection() {
	sf := a.sf.st()
	us := a.upd.st()
	policySig := storeSig(sf, func(s *settingsState) *string { return &s.updPolicy })
	sourceSig := storeSig(sf, func(s *settingsState) *string { return &s.updSource })

	a.settingsGroup("updates", func() {
		a.settingsCard(func() {
			a.settingsRowHelp(locales.UpdatesPolicy(), locales.UpdatesPolicyHelp(), a.sfErr("updPolicy"), func() {
				a.savedMark("updPolicy")
				selectBox(locales.UpdatesPolicy(), policySig, updatePolicies(), settingsSelW).OnChange(func() {
					a.setUpdatePolicy(policySig.Peek())
				})
			})
			a.settingsRowHelp(locales.UpdatesSource(), locales.UpdatesSourceHelp(), a.sfErr("updSource"), func() {
				a.savedMark("updSource")
				selectBox(locales.UpdatesSource(), sourceSig, updateSources(), settingsSelW).OnChange(func() {
					a.setUpdateSource(sourceSig.Peek())
				})
			})
			ui.Dynamic(func() {
				// The time of the last check is the service's; it changes with the
				// phase (a check ends), which is what the row follows.
				cur := us.Get()
				a.updateStatusRow(cur, ui.Untrack(func() time.Time { return a.svc.Settings().Updates.LastCheck }))
			})
			a.settingsRow(locales.UpdatesChanges(), "", func() {
				a.link("file-text", locales.UpdatesChangelog(), locales.UpdatesChangelogTip(), changelogURL()).Style(s.Margin(0, -8, 0, 0))
			})
		})
		if a.upd.unsupported != nil {
			ui.Text(updateError(a.upd.unsupported)).Style(secondaryText, s.MarginStart(2))
		}
	})
}

// updateStatusRow says where the update stands and offers the next step.
func (a *app) updateStatusRow(u updState, last time.Time) {
	label := locales.UpdatesCurrent(version)
	var notes []string
	checked := ""
	if !last.IsZero() {
		checked = locales.UpdatesLastChecked(formatTime(last.Local()))
	}
	switch u.phase {
	case updIdle, updChecking:
		if checked != "" {
			notes = append(notes, checked)
		}
	case updLatest:
		notes = append(notes, locales.UpdatesUpToDate())
		if checked != "" {
			notes = append(notes, checked)
		}
	case updFound, updDownloading:
		label = locales.UpdatesAvailable(u.up.Version)
		size := locales.UpdatesSize(humanBytes(u.up.Size))
		if u.up.Delta {
			size = locales.UpdatesSizeDelta(humanBytes(u.up.Size))
		}
		notes = append(notes, size)
	case updReady:
		label = locales.UpdatesInstalled(u.up.Version)
		notes = append(notes, locales.UpdatesRestartNote())
	case updFailed:
		if u.up != nil {
			label = locales.UpdatesAvailable(u.up.Version)
		}
	}
	err := ""
	if u.phase == updFailed {
		err = u.err
	}
	a.settingsRowHelp(label, locales.UpdatesStatusHelp(), err, func() {
		if a.upd.unsupported != nil {
			return
		}
		switch u.phase {
		case updChecking:
			secondaryButton(locales.UpdatesChecking(), true)
		case updFound:
			primaryButton(locales.UpdatesInstall(), false).OnClick(func() {
				a.installUpdate()
			})
		case updDownloading:
			frac := 0.0
			if u.total > 0 {
				frac = float64(u.done) / float64(u.total)
			}
			ui.Column().Style(s.Gap(4), s.Align(s.End), s.NoShrink(true)).Children(func() {
				progressBar(frac)
				ui.Text(locales.TransfersBytesOf(humanBytes(u.done), humanBytes(u.total))).Style(secondaryText, s.SingleLine(true))
			})
			secondaryButton(locales.CommonCancel(), false).OnClick(func() {
				a.cancelUpdate()
			})
		case updReady:
			primaryButton(locales.UpdatesRestart(), false).OnClick(func() {
				a.restartForUpdate()
			})
		case updFailed:
			if u.up != nil {
				primaryButton(locales.UpdatesInstall(), false).OnClick(func() {
					a.installUpdate()
				})
			} else {
				secondaryButton(locales.UpdatesCheck(), false).OnClick(func() {
					a.checkUpdates(false)
				})
			}
		default:
			secondaryButton(locales.UpdatesCheck(), false).OnClick(func() {
				a.checkUpdates(false)
			})
		}
	}, notes...)
}

// quitAccepted is the moment a quit can no longer be canceled (OnWillQuit):
// no update begins to replace the files of the installation from here on, so
// none starts while the settings are still being written.
func (a *app) quitAccepted() { a.upd.fence.Refuse() }

// quitEnded runs as the app stops (OnQuit, the last hook of every way out): an
// update that has begun to replace the files places them or puts the old ones
// back before the process may exit, past the quit's deadline if it must, since
// an exit between two of its renames would leave an installation that cannot
// start. It also cancels the app's context, which stops its background work
// and refuses what is queued after: nothing before this point is irreversible, as a quit can be
// vetoed (OnWillQuit) after its windows closed. It may be called again.
func (a *app) quitEnded() {
	a.upd.fence.Close()
	a.stop()
}
