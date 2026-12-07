package main

import (
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Restore from archive: objects in Glacier Flexible Retrieval or Deep
// Archive are copied back for a number of days before they can be read.

type archiveForm struct {
	open    bool
	openSig *ui.Signal[bool]
	scope   rewriteScope
	est     estState
	days    string
	tier    int // index into archiveTiers
	busy    bool
	err     string
}

var archiveTiers = []core.RestoreTier{core.TierStandard, core.TierBulk, core.TierExpedited}

// archiveTierLabels are the segment labels in the order of archiveTiers.
func archiveTierLabels() []string {
	return []string{locales.ArchiveTierStandard(), locales.ArchiveTierBulk(), locales.ArchiveTierExpedited()}
}

// archiveDays is the parsed day count; ok is false while it is not valid.
func (f *archiveForm) archiveDays() (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(f.days))
	return n, err == nil && n >= 1 && n <= core.MaxRestoreDays
}

func (a *app) openArchiveRestore() {
	keys := a.selectedKeys()
	if len(keys) == 0 || !a.browsing() {
		return
	}
	f := &a.objOps.ar
	f.est.stop()
	sig := ensureSig(&f.openSig, false)
	*f = archiveForm{open: true, openSig: sig, scope: rewriteScope{loc: a.scope, keys: keys}, days: "7"}
	sig.Set(true)
	a.countScope(&f.est, f.scope.selection(), a.selectionEstimate(keys))
}

func (a *app) closeArchiveRestore() {
	f := &a.objOps.ar
	f.open = false
	dlgSyncOpen(false, &f.openSig)
	f.est.stop()
	a.notifyDlg()
}

func (a *app) submitArchiveRestore() {
	f := &a.objOps.ar
	days, ok := f.archiveDays()
	if f.busy || !f.open || !ok {
		return
	}
	sel, loc := f.scope.selection(), f.scope.loc
	opt := core.ArchiveRestoreOptions{Days: days, Tier: archiveTiers[f.tier]}
	f.busy, f.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		id, err := a.svc.RestoreArchived(sel, opt)
		return func() {
			f.busy = false
			if err != nil {
				f.err = humanError(err)
				a.notifyDlg()
				return
			}
			a.closeArchiveRestore()
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(id, func(t Task) {
				sum := a.bulkSummary(t)
				switch {
				case t.Status == core.StatusCanceled:
					a.toast(locales.ArchiveCanceled())
				case t.Status == core.StatusFailed && sum.ok == 0 && sum.failed == 0:
					a.toast(locales.ArchiveFailed(t.Err))
				case sum.failed > 0 && sum.ok == 0:
					a.toast(locales.ArchiveFailed(sum.firstErr))
				case sum.failed > 0:
					a.toast(locales.ArchivePartial(sum.ok, sum.failed))
				case sum.ok == 0:
					a.toast(locales.ArchiveNothing(sum.skipped))
				default:
					a.toast(locales.ArchiveStarted(sum.ok))
				}
				a.headTouched(loc, false, sel.Keys...)
			})
		}
	})
}

// archiveDialog draws the Restore from archive dialog.
func (a *app) archiveDialog() {
	f := &a.objOps.ar
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev && f.open {
			a.closeArchiveRestore()
		} else {
			f.open = on
		}
	})
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.ArchiveTitle()
	}, 460, func() {
		daysSig := ui.NewSignal(f.days)
		tierSig := ui.NewSignal(f.tier)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			daysSig.Set(f.days)
			tierSig.Set(f.tier)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(s.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.CommonBucket(), f.scope.loc.Bucket, false)
				fieldRow(locales.RewriteScope(), f.scope.describe(), false)
			})
			if len(f.scope.keys) > 1 {
				keyListBlock(f.scope.keys)
			}
		})
		daysErr := func() string {
			a.langRev.Get()
			txt := strings.TrimSpace(daysSig.Get())
			if txt == "" {
				return ""
			}
			n, err := strconv.Atoi(txt)
			if err != nil || n < 1 || n > core.MaxRestoreDays {
				return locales.ArchiveDaysInvalid(strconv.Itoa(core.MaxRestoreDays))
			}
			return ""
		}
		formFieldHelp(locales.ArchiveDays(), locales.ArchiveDaysHelp(), daysErr, func() {
			in := inputBox(daysSig, locales.ArchiveDays(), "7", inputOpts{
				focus:     true,
				width:     120,
				invalidFn: func() bool { return daysErr() != "" },
			})
			in.OnChange(func() {
				f.days = daysSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.submitArchiveRestore()
			})
		})
		formFieldHelp(locales.ArchiveTier(), locales.ArchiveTierHelp(), "", func() {
			segmented(tierSig, locales.ArchiveTier(), archiveTierLabels()...).OnChange(func() {
				f.tier = tierSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(s.Gap(2)).Children(func() {
				countRow(&f.est)
				if f.est.state == delFailed {
					mutedText(f.est.err)
				}
				mutedText(locales.ArchiveNote())
			})
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				errorLine(f.err)
			}
			_, daysOK := f.archiveDays()
			confirmButtons(primaryButton, locales.ArchiveSubmit(), f.busy || !daysOK, a.closeArchiveRestore, a.submitArchiveRestore)
		})
	})
}

// restoreStatusText words an x-amz-restore value for the inspector.
func restoreStatusText(raw string) string {
	st, ok := core.ParseRestore(raw)
	switch {
	case !ok:
		return ""
	case st.InProgress:
		return locales.ArchiveInProgress()
	case st.Expiry != "":
		return locales.ArchiveAvailableUntil(st.Expiry)
	}
	return raw
}
