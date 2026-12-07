package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Settings apply as they change: a switch, a segmented control or a drop-down
// saves at once; a number or a folder path saves when the field loses the
// focus or Enter is pressed. A value that does not validate is explained under
// its field and the field goes back to the saved value. Every save shows a
// quiet "Saved" mark next to its control for a moment; a failed save shows
// the reason there instead.

// settingsForm is the Settings tool view. Fields are text so that a
// half-typed number never snaps back; each is checked when it is committed.
type settingsForm struct {
	loaded                           bool
	upload, download, other, workers string
	part                             string
	upRate, downRate                 string // bandwidth limits, KiB/s
	conflict                         string
	dir                              string
	logOn                            bool
	recentOps                        string               // how many recent operations to keep
	keepOps                          bool                 // keep them when another account is chosen
	http2, softRender                bool                 // HTTP/2 with the services; drawing on the CPU
	cmdLinked                        bool                 // macOS: the pail command is linked to this app
	proxy                            proxyForm            // the Network section (proxy_view.go)
	errs                             map[string]string    // by setting key: why the last edit was not saved
	saved                            map[string]time.Time // by setting key: when it was last saved

	// Reactive control signals paired with the fields above (initialized in loadSettingsForm).
	uploadSig, downloadSig, otherSig, workersSig *ui.Signal[string]
	partSig, upRateSig, downRateSig              *ui.Signal[string]
	conflictSig, dirSig, recentOpsSig            *ui.Signal[string]
	logOnSig, keepOpsSig, http2Sig               *ui.Signal[bool]
	softRenderSig, cmdLinkedSig                  *ui.Signal[bool]
	themeIdxSig                                  *ui.Signal[int]
	langSig                                      *ui.Signal[string]
	trayOnSig, quitIdleSig                       *ui.Signal[bool]
}

// themeModes are the ids of the themes; their names are themeLabels.
var themeModes = []string{"system", "light", "dark"}

// themeLabels are the names of themeModes, in the language shown now.
func themeLabels() []string {
	return []string{locales.SettingsThemeSystem(), locales.SettingsThemeLight(), locales.SettingsThemeDark()}
}

// conflictChoices are the file-exists policies, in the language shown now.
func conflictChoices() []choice {
	return []choice{
		{string(core.ConflictRename), locales.SettingsConflictRename()},
		{string(core.ConflictSkip), locales.SettingsConflictSkip()},
		{string(core.ConflictOverwrite), locales.SettingsConflictOverwrite()},
		{string(core.ConflictNewer), locales.SettingsConflictNewer()},
		{string(core.ConflictDifferentSize), locales.SettingsConflictSize()},
	}
}

// numSetting is a whole-number setting edited in a text field. The label and
// the help are functions: they say their text in the language shown now.
type numSetting struct {
	key        string
	label, tip func() string
	lo, hi     int
	unit       string
	text       func(f *settingsForm) *string
	sig        func(f *settingsForm) **ui.Signal[string]
	get        func(core.Settings) int
	set        func(*core.Settings, int)
}

var numSettings = []numSetting{
	{"upload", locales.SettingsUploads, locales.SettingsUploadsHelp, 1, 64, "",
		func(f *settingsForm) *string { return &f.upload },
		func(f *settingsForm) **ui.Signal[string] { return &f.uploadSig },
		func(s core.Settings) int { return s.Limits.Upload },
		func(s *core.Settings, n int) { s.Limits.Upload = n }},
	{"download", locales.SettingsDownloadsN, locales.SettingsDownloadsNHelp, 1, 64, "",
		func(f *settingsForm) *string { return &f.download },
		func(f *settingsForm) **ui.Signal[string] { return &f.downloadSig },
		func(s core.Settings) int { return s.Limits.Download },
		func(s *core.Settings, n int) { s.Limits.Download = n }},
	{"other", locales.SettingsOther, locales.SettingsOtherHelp, 1, 64, "",
		func(f *settingsForm) *string { return &f.other },
		func(f *settingsForm) **ui.Signal[string] { return &f.otherSig },
		func(s core.Settings) int { return s.Limits.Other },
		func(s *core.Settings, n int) { s.Limits.Other = n }},
	{"workers", locales.SettingsWorkers, locales.SettingsWorkersHelp, 1, 64, "",
		func(f *settingsForm) *string { return &f.workers },
		func(f *settingsForm) **ui.Signal[string] { return &f.workersSig },
		func(s core.Settings) int { return s.BulkWorkers },
		func(s *core.Settings, n int) { s.BulkWorkers = n }},
	{"part", locales.SettingsPart, locales.SettingsPartHelp, 5, 5120, " MiB",
		func(f *settingsForm) *string { return &f.part },
		func(f *settingsForm) **ui.Signal[string] { return &f.partSig },
		func(s core.Settings) int { return s.PartSizeMiB },
		func(s *core.Settings, n int) { s.PartSizeMiB = n }},
	{"upRate", locales.SettingsUploadRate, locales.SettingsRateHelp, 0, core.MaxBandwidthKiBps, " KiB/s",
		func(f *settingsForm) *string { return &f.upRate },
		func(f *settingsForm) **ui.Signal[string] { return &f.upRateSig },
		func(s core.Settings) int { return s.UploadKiBps },
		func(s *core.Settings, n int) { s.UploadKiBps = n }},
	{"downRate", locales.SettingsDownloadRate, locales.SettingsRateHelp, 0, core.MaxBandwidthKiBps, " KiB/s",
		func(f *settingsForm) *string { return &f.downRate },
		func(f *settingsForm) **ui.Signal[string] { return &f.downRateSig },
		func(s core.Settings) int { return s.DownloadKiBps },
		func(s *core.Settings, n int) { s.DownloadKiBps = n }},
	{"recentOps", locales.SettingsRecentOps, locales.SettingsRecentOpsHelp, core.MinRecentOps, core.MaxRecentOps, "",
		func(f *settingsForm) *string { return &f.recentOps },
		func(f *settingsForm) **ui.Signal[string] { return &f.recentOpsSig },
		func(s core.Settings) int { return s.RecentOps },
		func(s *core.Settings, n int) { s.RecentOps = n }},
}

// loadSettingsForm fills the form from the saved settings. It constructs fresh
// signals for each control so calling it on initial view mount causes zero
// OwnedWrites.
func (a *app) loadSettingsForm() {
	st := a.svc.Settings()
	f := &a.sf
	*f = settingsForm{loaded: true, errs: map[string]string{}, saved: map[string]time.Time{}}
	f.upload, f.download, f.other = strconv.Itoa(st.Limits.Upload), strconv.Itoa(st.Limits.Download), strconv.Itoa(st.Limits.Other)
	f.workers, f.part = strconv.Itoa(st.BulkWorkers), strconv.Itoa(st.PartSizeMiB)
	f.upRate, f.downRate = strconv.Itoa(st.UploadKiBps), strconv.Itoa(st.DownloadKiBps)
	f.conflict, f.dir = string(st.Conflict), st.DefaultDownloadDir
	f.proxy = proxyFormOf(st.Proxy)
	f.logOn = st.LogToFile
	f.recentOps, f.keepOps = strconv.Itoa(st.RecentOps), st.KeepRecentOps
	f.http2, f.softRender = !st.HTTP1Only, st.SoftwareRendering
	if cmdLinkOffered() {
		target, err := cmdLinkTarget()
		f.cmdLinked = err == nil && cmdLinked(cmdLinkPath, target)
	}

	f.uploadSig = sigOf(f.upload)
	f.downloadSig = sigOf(f.download)
	f.otherSig = sigOf(f.other)
	f.workersSig = sigOf(f.workers)
	f.partSig = sigOf(f.part)
	f.upRateSig = sigOf(f.upRate)
	f.downRateSig = sigOf(f.downRate)
	f.conflictSig = sigOf(f.conflict)
	f.dirSig = sigOf(f.dir)
	f.recentOpsSig = sigOf(f.recentOps)
	f.logOnSig = sigOf(f.logOn)
	f.keepOpsSig = sigOf(f.keepOps)
	f.http2Sig = sigOf(f.http2)
	f.softRenderSig = sigOf(f.softRender)
	f.cmdLinkedSig = sigOf(f.cmdLinked)
	f.themeIdxSig = sigOf(max(0, slices.Index(themeModes, a.themeMode())))
	f.langSig = sigOf(a.lang)
	f.trayOnSig = sigOf(a.tray.on)
	f.quitIdleSig = sigOf(a.tray.quitIdle)
}

// sfFail files why a setting was not saved, under its field.
func (a *app) sfFail(key, msg string) {
	if a.sf.errs == nil {
		a.sf.errs = map[string]string{}
	}
	a.sf.errs[key] = msg
	a.notifyTool()
}

// sfErr returns a reactive reader for the inline error of setting key.
func (a *app) sfErr(key string) func() string {
	return func() string {
		if a.toolRev != nil {
			a.toolRev.Get()
		}
		return a.sf.errs[key]
	}
}

// applySetting saves one change: mutate edits a fresh copy of the saved
// settings, so a setting this change does not touch is never overwritten by a
// stale form. Changes are written one at a time. revert puts the control back
// when the save fails.
func (a *app) applySetting(key string, mutate func(*core.Settings), revert func()) {
	delete(a.sf.errs, key)
	delete(a.sf.saved, key)
	a.notifyTool()
	if a.settingsPending == nil {
		a.settingsPending = map[string]chan struct{}{}
	}
	prev, done := a.settingsTail, make(chan struct{})
	a.settingsTail, a.settingsPending[key] = done, done
	a.busyOps.Add(1)
	go func() {
		if prev != nil {
			<-prev
		}
		a.settingsMu.Lock()
		st := a.svc.Settings()
		mutate(&st)
		err := a.svc.SaveSettings(st)
		a.settingsMu.Unlock()
		close(done)
		a.post(func() {
			a.busyOps.Add(-1)
			if a.settingsPending[key] != done {
				return
			}
			delete(a.settingsPending, key)
			if err != nil {
				if revert != nil {
					revert()
				}
				msg := locales.SettingsErrSave(humanError(err))
				if key == "autolock" {
					msg = locales.VaultSaveFailed(humanError(err))
				}
				a.sfFail(key, msg)
				if a.tool != "settings" || key == "autolock" {
					a.toast(msg) // nothing on screen shows the inline reason
				}
				return
			}
			if a.sf.saved == nil {
				a.sf.saved = map[string]time.Time{}
			}
			a.sf.saved[key] = time.Now()
			a.notifyTool()
		})
	}()
}

// commitNumber checks and saves one number field. An invalid number is
// explained and the field goes back to the saved value.
func (a *app) commitNumber(ns numSetting) {
	f := &a.sf
	txt := ns.text(f)
	cur := ns.get(a.svc.Settings())
	n, err := strconv.Atoi(strings.TrimSpace(*txt))
	if err != nil || n < ns.lo || n > ns.hi {
		*txt = strconv.Itoa(cur)
		if sig := *ns.sig(f); sig != nil {
			sig.Set(*txt)
		}
		a.sfFail(ns.key, locales.SettingsErrNumber(strconv.Itoa(ns.lo), strconv.Itoa(ns.hi), ns.unit))
		return
	}
	delete(f.errs, ns.key)
	*txt = strconv.Itoa(n)
	if sig := *ns.sig(f); sig != nil {
		sig.Set(*txt)
	}
	if n == cur && a.settingsPending[ns.key] == nil {
		a.notifyTool()
		return
	}
	a.applySetting(ns.key, func(st *core.Settings) { ns.set(st, n) }, func() {
		v := strconv.Itoa(ns.get(a.svc.Settings()))
		*ns.text(&a.sf) = v
		if sig := *ns.sig(&a.sf); sig != nil {
			sig.Set(v)
		}
	})
}

// commitDir checks and saves the default download folder ("" asks every time).
func (a *app) commitDir() {
	f := &a.sf
	cur := a.svc.Settings().DefaultDownloadDir
	d := strings.TrimSpace(f.dir)
	if d != "" && !filepath.IsAbs(d) {
		f.dir = cur
		if f.dirSig != nil {
			f.dirSig.Set(cur)
		}
		a.sfFail("dir", locales.SettingsErrDir())
		return
	}
	delete(f.errs, "dir")
	f.dir = d
	if f.dirSig != nil {
		f.dirSig.Set(d)
	}
	if d == cur && a.settingsPending["dir"] == nil {
		a.notifyTool()
		return
	}
	a.applySetting("dir", func(st *core.Settings) { st.DefaultDownloadDir = d }, func() {
		v := a.svc.Settings().DefaultDownloadDir
		a.sf.dir = v
		if a.sf.dirSig != nil {
			a.sf.dirSig.Set(v)
		}
	})
}

// commitConflict saves the file-exists policy.
func (a *app) commitConflict() {
	cur := string(a.svc.Settings().Conflict)
	v := a.sf.conflict
	if a.sf.conflictSig != nil {
		a.sf.conflictSig.Set(v)
	}
	if v == cur && a.settingsPending["conflict"] == nil {
		return
	}
	a.applySetting("conflict", func(st *core.Settings) { st.Conflict = core.ConflictPolicy(v) }, func() {
		saved := string(a.svc.Settings().Conflict)
		a.sf.conflict = saved
		if a.sf.conflictSig != nil {
			a.sf.conflictSig.Set(saved)
		}
	})
}

// setTheme applies a theme at once and saves the choice.
func (a *app) setTheme(mode string) {
	prev := a.themeMode()
	if mode == prev {
		return
	}
	a.setThemeMode(mode)
	a.applySetting("theme", func(st *core.Settings) { st.Theme = mode }, func() {
		a.setThemeMode(a.svc.Settings().Theme)
	})
}

// setLogToFile switches the diagnostic log at once and saves the choice.
func (a *app) setLogToFile(on bool) {
	a.sf.logOn = on
	if a.sf.logOnSig != nil {
		a.sf.logOnSig.Set(on)
	}
	a.applySetting("log", func(st *core.Settings) { st.LogToFile = on }, func() {
		v := a.svc.Settings().LogToFile
		a.sf.logOn = v
		if a.sf.logOnSig != nil {
			a.sf.logOnSig.Set(v)
		}
	})
}

// setKeepRecentOps chooses whether the list of recent operations survives a
// change of account, and saves the choice. It takes effect at the next change.
func (a *app) setKeepRecentOps(on bool) {
	a.sf.keepOps = on
	if a.sf.keepOpsSig != nil {
		a.sf.keepOpsSig.Set(on)
	}
	a.applySetting("keepOps", func(st *core.Settings) { st.KeepRecentOps = on }, func() {
		v := a.svc.Settings().KeepRecentOps
		a.sf.keepOps = v
		if a.sf.keepOpsSig != nil {
			a.sf.keepOpsSig.Set(v)
		}
	})
}

// setHTTP2 chooses whether requests use HTTP/2 where it is offered, and saves
// the choice. The next request of each account connects anew.
func (a *app) setHTTP2(on bool) {
	a.sf.http2 = on
	if a.sf.http2Sig != nil {
		a.sf.http2Sig.Set(on)
	}
	a.applySetting("http2", func(st *core.Settings) { st.HTTP1Only = !on }, func() {
		v := !a.svc.Settings().HTTP1Only
		a.sf.http2 = v
		if a.sf.http2Sig != nil {
			a.sf.http2Sig.Set(v)
		}
	})
}

// setSoftwareRendering chooses whether the window is drawn on the CPU, and
// saves the choice. It takes effect when the app starts again.
func (a *app) setSoftwareRendering(on bool) {
	a.sf.softRender = on
	if a.sf.softRenderSig != nil {
		a.sf.softRenderSig.Set(on)
	}
	a.applySetting("softRender", func(st *core.Settings) { st.SoftwareRendering = on }, func() {
		v := a.svc.Settings().SoftwareRendering
		a.sf.softRender = v
		if a.sf.softRenderSig != nil {
			a.sf.softRenderSig.Set(v)
		}
	})
}

// openLogDir shows the folder of the diagnostic log files in the file manager.
func (a *app) openLogDir() {
	dir := a.svc.LogDir()
	if dir == "" {
		a.toast(locales.SettingsNoLogDir())
		return
	}
	go func() {
		err := os.MkdirAll(dir, 0o700) // nothing is logged yet on a fresh install
		if err == nil {
			err = a.openPath(dir)
		}
		if err != nil {
			a.post(func() { a.toast(locales.SettingsLogOpenFail(err.Error())) })
		}
	}()
}

func (a *app) chooseDownloadDir() {
	go func() {
		ds := a.pick(true)
		if len(ds) == 0 {
			return
		}
		a.post(func() {
			a.sf.dir = ds[0]
			if a.sf.dirSig != nil {
				a.sf.dirSig.Set(ds[0])
			}
			a.commitDir()
		})
	}()
}

// ---- view -----------------------------------------------------------------------------------
//
// The rows and cards are in settings_layout.go.

// savedFor is how long the "Saved" mark stays beside its control.
const savedFor = 2500 * time.Millisecond

// savedMark is the quiet "Saved" confirmation before a setting's control, for
// savedFor after the setting was saved. It stands at the left of the control,
// so the control keeps its place at the edge of the card.
func (a *app) savedMark(key string) {
	c := ui.Current()
	initShown := false
	if t, ok := a.sf.saved[key]; ok && time.Since(t) < savedFor {
		initShown = true
	}
	shown := ui.NewSignal(initShown)
	var cancel func()
	clearTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(clearTimer)
	sync := func() {
		clearTimer()
		t, ok := a.sf.saved[key]
		if !ok {
			shown.Set(false)
			return
		}
		left := savedFor - time.Since(t)
		if left <= 0 {
			delete(a.sf.saved, key)
			shown.Set(false)
			return
		}
		shown.Set(true)
		cancel = c.After(left, func() {
			cancel = nil
			if t2, ok := a.sf.saved[key]; ok && time.Since(t2) >= savedFor {
				delete(a.sf.saved, key)
				shown.Set(false)
				if a.toolRev != nil {
					a.notifyTool()
				}
			}
		})
	}
	if a.toolRev != nil {
		ui.Watch(a.toolRev.Get, func(_, _ uint64) { sync() })
	}
	ui.Show(shown, func() {
		ui.Row().Key("saved:"+key).Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Icon(icons.Get("check")).Style(style.FontSize(14), style.TextColor(style.Palette.Success))
			ui.Text(locales.CommonSaved()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
		})
	})
}

// commitOnLeave wires a text field so typing syncs the field and clears the
// explanation of the last failure, and pressing Enter or leaving keyboard focus
// commits the edit.
func (a *app) commitOnLeave(key string, in *ui.TextInputElement, sync func(), commit func()) {
	in.OnSubmit(func() {
		sync()
		commit()
	})
	in.OnChange(func() {
		sync()
		if a.sf.errs[key] != "" {
			delete(a.sf.errs, key)
			a.notifyTool()
		}
	})
	in.OnFocus(func(focused bool) {
		if !focused {
			sync()
			commit()
		}
	})
}

func (a *app) numberRow(ns numSetting) {
	f := &a.sf
	sig := ensureSig(ns.sig(f), *ns.text(f))
	errFn := a.sfErr(ns.key)
	a.settingsRowHelp(ns.label(), ns.tip(), errFn, func() {
		a.savedMark(ns.key)
		in := inputBox(sig, ns.label(), "", inputOpts{
			width:     settingsNumW,
			invalidFn: func() bool { return errFn() != "" },
			suffix:    strings.TrimSpace(ns.unit),
		})
		a.commitOnLeave(ns.key, in, func() {
			*ns.text(&a.sf) = sig.Peek()
		}, func() {
			a.commitNumber(ns)
		})
	})
}

func (a *app) settingsView() {
	c := ui.Current()
	if !a.sf.loaded {
		a.loadSettingsForm()
	}
	n := &a.srail
	st := n.scrollState()
	if !n.bp.set {
		n.bp.at = settingsRailNeed
	}

	type scrollPos struct {
		y         float32
		scrolling bool
	}
	ui.Watch(func() scrollPos {
		return scrollPos{y: st.Y(), scrolling: st.Scrolling()}
	}, func(pos, _ scrollPos) {
		n.syncPin(pos.y, pos.scrolling)
	})

	var cancelWant func()
	var tryWant func()
	tryWant = func() {
		if cancelWant != nil {
			cancelWant()
			cancelWant = nil
		}
		if n.want == "" {
			return
		}
		n.measure(st.Y())
		if _, ok := n.tops[n.want]; ok {
			target := n.want
			n.want = ""
			n.goTo(target)
			return
		}
		cancelWant = c.After(time.Millisecond, func() {
			cancelWant = nil
			tryWant()
		})
	}
	ui.OnCleanup(func() {
		if cancelWant != nil {
			cancelWant()
			cancelWant = nil
		}
	})

	formGen := ui.NewSignal(0)
	ui.Watch(a.toolRev.Get, func(_, _ uint64) {
		if !a.sf.loaded {
			a.loadSettingsForm()
			formGen.Update(func(v int) int { return v + 1 })
		}
		f := &a.sf
		if f.trayOnSig != nil {
			f.trayOnSig.Set(a.tray.on)
		}
		if f.quitIdleSig != nil {
			f.quitIdleSig.Set(a.tray.quitIdle)
		}
		if f.cmdLinkedSig != nil {
			f.cmdLinkedSig.Set(f.cmdLinked)
		}
		tryWant()
	})
	ui.Watch(a.themeSig.Get, func(mode, _ string) {
		if a.sf.themeIdxSig != nil {
			a.sf.themeIdxSig.Set(max(0, slices.Index(themeModes, mode)))
		}
	})
	ui.Watch(a.langRev.Get, func(_, _ uint64) {
		if a.sf.langSig != nil {
			a.sf.langSig.Set(a.lang)
		}
	})

	railMemo := ui.NewMemo(func() bool {
		return !n.bp.update(a.layout().barW)
	})
	curMemo := ui.NewMemo(n.current)

	ui.Row().Key("settings").Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		ui.Show(railMemo, func() {
			a.settingsRailView(curMemo)
		})
		page := ui.ScrollView().TrackScroll(st).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).ScrollbarInsets(style.Pad(0, 2, 0, 0))
		n.pageEl = page
		// A page wider than the column keeps it in the middle, so the free
		// space falls on both sides instead of all at the right.
		page.Children(func() {
			ui.Row().Style(style.Justify(style.Center)).Children(func() {
				ui.Column().Style(
					style.Grow(1),
					style.MaxWidth(settingsColW+settingsPad+settingsPad),
					style.Padding(settingsPad-settingsGroupGap, settingsPad, settingsPad+8, settingsPad),
					style.When(railMemo, style.MaxWidth(settingsColW+8+settingsPad), style.PaddingLeft(8)),
				).Children(func() {
					ui.DynamicOn(formGen.Get, func(_ int) {
						n.els = map[string]ui.Element{}
						a.appearanceSection()
						a.transfersSection()
						a.downloadsSection()
						a.networkSection()
						a.securitySection()
						a.diagnosticsSection()
						a.updatesSection()
						a.aboutSection()
					})
				})
			})
		})
	})
}

func (a *app) appearanceSection() {
	f := &a.sf
	themeSig := ensureSig(&f.themeIdxSig, max(0, slices.Index(themeModes, a.themeMode())))
	langSig := ensureSig(&f.langSig, a.lang)
	traySig := ensureSig(&f.trayOnSig, a.tray.on)
	quitIdleSig := ensureSig(&f.quitIdleSig, a.tray.quitIdle)
	softSig := ensureSig(&f.softRenderSig, f.softRender)
	cmdSig := ensureSig(&f.cmdLinkedSig, f.cmdLinked)

	a.settingsGroup("appearance", func() {
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsTheme(), locales.SettingsThemeHelp(), a.sfErr("theme"), func() {
				a.savedMark("theme")
				light, dark := lightTokens, darkTokens
				labels := themeLabels()
				themePicker(themeSig, locales.SettingsTheme(), []themePick{
					{labels[0], light, &dark},
					{labels[1], light, nil},
					{labels[2], dark, nil},
				}).OnChange(func() {
					idx := themeSig.Peek()
					if idx >= 0 && idx < len(themeModes) {
						a.setTheme(themeModes[idx])
					}
				})
			})
			a.settingsRowHelp(locales.SettingsLanguage(), locales.SettingsLanguageHelp(), "", func() {
				selectBox(locales.SettingsLanguage(), langSig, languageChoices(), settingsSelW).OnChange(func() {
					a.setLanguage(langSig.Peek())
				})
			})
			trayLabel := locales.SettingsTray()
			if runtime.GOOS == "darwin" {
				trayLabel = locales.SettingsTrayMac()
			}
			a.settingsRowHelp(trayLabel, locales.SettingsTrayHelp(), a.sfErr("tray"), func() {
				a.savedMark("tray")
				switchControl(traySig, trayLabel).OnChange(func() {
					a.setTrayShown(traySig.Peek())
				})
			})
			ui.Show(traySig, func() {
				a.srail.rows = 1 // always preceded by Tray icon row in this card
				a.settingsRowHelp(locales.SettingsQuitIdle(), locales.SettingsQuitIdleHelp(), a.sfErr("quitIdle"), func() {
					a.savedMark("quitIdle")
					switchControl(quitIdleSig, locales.SettingsQuitIdle()).OnChange(func() {
						a.setQuitWhenIdle(quitIdleSig.Peek())
					})
				})
			})
			a.settingsRowHelp(locales.SettingsSoftwareRendering(), locales.SettingsSoftwareRenderingHelp(), a.sfErr("softRender"), func() {
				a.savedMark("softRender")
				switchControl(softSig, locales.SettingsSoftwareRendering()).OnChange(func() {
					a.setSoftwareRendering(softSig.Peek())
				})
			})
			if cmdLinkOffered() {
				a.settingsRowHelp(locales.SettingsCommand(), locales.SettingsCommandHelp(), "", func() {
					ui.Show(cmdSig, func() {
						secondaryButton(locales.SettingsCommandInstalled(), true)
					}, func() {
						secondaryButton(locales.SettingsCommandInstall(), false).OnClick(func() {
							a.installCommand()
						})
					})
				})
			}
		})
	})
}

func (a *app) transfersSection() {
	f := &a.sf
	conflictSig := ensureSig(&f.conflictSig, f.conflict)
	a.settingsGroup("transfers", func() {
		a.settingsCard(func() {
			for _, ns := range numSettings[:7] {
				a.numberRow(ns)
			}
			a.settingsRowHelp(locales.SettingsConflictRow(), locales.SettingsConflictHelp(), a.sfErr("conflict"), func() {
				a.savedMark("conflict")
				selectBox(locales.SettingsConflictLabel(), conflictSig, conflictChoices(), settingsSelW).OnChange(func() {
					a.sf.conflict = conflictSig.Peek()
					a.commitConflict()
				})
			})
		})
	})
}

func (a *app) downloadsSection() {
	f := &a.sf
	dirSig := ensureSig(&f.dirSig, f.dir)
	errFn := a.sfErr("dir")
	a.settingsGroup("downloads", func() {
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsDir(), locales.SettingsDirHelp(), errFn, func() {
				a.savedMark("dir")
				ui.Box().Style(style.Basis(settingsWideW), style.Shrink(1), style.MinWidth(120)).Children(func() {
					in := inputBox(dirSig, locales.SettingsDir(), locales.SettingsDirPlaceholder(), inputOpts{
						invalidFn: func() bool { return errFn() != "" },
					})
					in.Style(style.When(func() bool { return dirSig.Get() != "" }, style.Font("monospace")))
					a.commitOnLeave("dir", in, func() {
						a.sf.dir = dirSig.Peek()
					}, a.commitDir)
				})
				secondaryButton(locales.CommonChoose(), false).Style(style.NoShrink(true)).OnClick(func() {
					a.chooseDownloadDir()
				})
				ui.Show(func() bool { return dirSig.Get() != "" }, func() {
					ghostButton(icons.Get("x"), "", locales.SettingsClear(), false).Label(locales.SettingsClearLabel()).Style(style.NoShrink(true)).OnClick(func() {
						a.sf.dir = ""
						dirSig.Set("")
						a.commitDir()
					})
				})
			})
		})
	})
}

func (a *app) diagnosticsSection() {
	f := &a.sf
	logSig := ensureSig(&f.logOnSig, f.logOn)
	keepOpsSig := ensureSig(&f.keepOpsSig, f.keepOps)
	a.settingsGroup("diagnostics", func() {
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsLog(), locales.SettingsLogHelp(), a.sfErr("log"), func() {
				a.savedMark("log")
				switchControl(logSig, locales.SettingsLog()).OnChange(func() {
					a.setLogToFile(logSig.Peek())
				})
			})
			a.settingsRow(locales.SettingsLogFiles(), "", func() {
				secondaryButton(locales.SettingsOpenLogDir(), false).Tooltip(locales.SettingsOpenLogDirTip()).OnClick(func() {
					a.openLogDir()
				})
			})
			a.numberRow(numSettings[7])
			a.settingsRowHelp(locales.SettingsKeepRecentOps(), locales.SettingsKeepRecentOpsHelp(), a.sfErr("keepOps"), func() {
				a.savedMark("keepOps")
				switchControl(keepOpsSig, locales.SettingsKeepRecentOps()).OnChange(func() {
					a.setKeepRecentOps(keepOpsSig.Peek())
				})
			})
		})
	})
}
