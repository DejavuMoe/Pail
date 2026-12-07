package main

import (
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Restore from archive: objects in Glacier Flexible Retrieval or Deep
// Archive are copied back for a number of days before they can be read.

// archiveGate is what decides whether the dialog may submit.
type archiveGate struct {
	days string
	busy bool
}

// archiveData is the form of the dialog.
type archiveData struct {
	scope rewriteScope
	est   estState
	days  string
	tier  int // index into archiveTiers
	busy  bool
	err   string
}

var archiveTiers = []core.RestoreTier{core.TierStandard, core.TierBulk, core.TierExpedited}

// archiveTierLabels are the segment labels in the order of archiveTiers.
func archiveTierLabels() []string {
	return []string{locales.ArchiveTierStandard(), locales.ArchiveTierBulk(), locales.ArchiveTierExpedited()}
}

// archiveDays is the parsed day count; ok is false while it is not valid.
func (f archiveData) archiveDays() (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(f.days))
	return n, err == nil && n >= 1 && n <= core.MaxRestoreDays
}

func (a *app) openArchiveRestore() {
	keys := a.selectedKeys()
	if len(keys) == 0 || !a.browsing() {
		return
	}
	d := &a.objOps.ar
	d.init()
	d.est.stop()
	form := archiveData{scope: rewriteScope{loc: a.scopeSig.Peek(), keys: keys}, days: "7"}
	id := d.show(form)
	a.countScope(&d.est, form.scope.selection(), a.selectionEstimate(keys), func(e estState) {
		if d.current(id) {
			d.update(func(f *archiveData) { f.est = e })
		}
	})
}

func (a *app) closeArchiveRestore() { a.objOps.ar.close() }

func (a *app) submitArchiveRestore() {
	d := &a.objOps.ar
	f := d.data()
	days, ok := f.archiveDays()
	if f.busy || !d.isOpen() || !ok {
		return
	}
	id := d.formID
	sel, loc := f.scope.selection(), f.scope.loc
	opt := core.ArchiveRestoreOptions{Days: days, Tier: archiveTiers[f.tier]}
	d.update(func(f *archiveData) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		rid, err := a.svc.RestoreArchived(sel, opt)
		return func() {
			mine := d.current(id)
			if mine {
				d.update(func(f *archiveData) { f.busy = false })
			}
			if err != nil {
				if mine {
					d.update(func(f *archiveData) { f.err = humanError(err) })
				} else {
					a.toast(locales.ArchiveFailed(humanError(err)))
				}
				return
			}
			if mine {
				a.closeArchiveRestore()
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(rid, func(t Task) {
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
	d := &a.objOps.ar
	d.init()
	ui.Watch(d.open.Get, func(on, prev bool) {
		if !on && prev {
			d.est.stop() // closed by Escape or a click outside
		}
	})
	dialogW(d.open, locales.ArchiveTitle, 460, func() {
		cur := d.data()
		daysSig := ui.NewSignal(cur.days)
		tierSig := ui.NewSignal(cur.tier)
		scope := cur.scope
		est := formSel(d, func(f *archiveData) estState { return f.est })
		ui.Column().Style(s.Gap(8)).Children(func() {
			boundFieldRow(locales.CommonAccount, a.account().Name, false)
			boundFieldRow(locales.CommonBucket, scope.loc.Bucket, false)
			boundFieldRow(locales.RewriteScope, scope.describe(), false)
		})
		if len(scope.keys) > 1 {
			keyListBlock(scope.keys)
		}
		daysErr := func() string {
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
		boundField(locales.ArchiveDays, locales.ArchiveDaysHelp, daysErr, func() {
			in := inputBox(daysSig, locales.ArchiveDays(), "7", inputOpts{
				focus:     true,
				width:     120,
				invalidFn: func() bool { return daysErr() != "" },
			})
			in.Label(locales.ArchiveDays)
			in.OnChange(func() {
				d.update(func(f *archiveData) { f.days, f.err = daysSig.Peek(), "" })
			})
			in.OnSubmit(func() {
				a.submitArchiveRestore()
			})
		})
		boundField(locales.ArchiveTier, locales.ArchiveTierHelp, nil, func() {
			ui.DynamicOn(i18n.Locale, func(string) {
				segmented(tierSig, locales.ArchiveTier(), archiveTierLabels()...).OnChange(func() {
					d.update(func(f *archiveData) { f.tier, f.err = tierSig.Peek(), "" })
				})
			})
		})
		ui.Column().Style(s.Gap(2)).Children(func() {
			countRow(est)
			ui.Show(func() bool { return est().state == delFailed }, func() {
				mutedText(func() string { return est().err })
			})
			mutedText(locales.ArchiveNote)
		})
	}, func() {
		errOf := formSel(d, func(f *archiveData) string { return f.err })
		ui.Show(func() bool { return errOf() != "" }, func() { errorLine(errOf) })
		gate := formSel(d, func(f *archiveData) archiveGate { return archiveGate{f.days, f.busy} })
		boundConfirm(primaryButton, locales.ArchiveSubmit, func() bool {
			g := gate()
			_, daysOK := archiveData{days: g.days}.archiveDays()
			return g.busy || !daysOK
		}, a.closeArchiveRestore, a.submitArchiveRestore)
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
