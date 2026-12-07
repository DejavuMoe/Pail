package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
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

// settingsForm is the Settings tool view. What the page edits is one store;
// the rest is what other code writes as plain fields until it is converted.
type settingsForm struct {
	loaded bool
	// cmdLinked is written by cmdlink.go when the command is installed (macOS);
	// syncPlainSettings copies it to the store.
	cmdLinked bool
	// langSig is set by setLanguage (i18n.go).
	langSig *ui.Signal[string]
	form    *ui.Store[settingsState]
	// pickSeq numbers the folder choosers asked for (chooseDownloadDir): an
	// answer applies only to the last one asked, and none once the page is left
	// (settingsView retires them). Plain, so the page's cleanup can advance it.
	pickSeq uint64
}

// settingsState is what the Settings page edits. Fields are text so that a
// half-typed number never snaps back; each is checked when it is committed.
type settingsState struct {
	upload, download, other, workers string
	part                             string
	upRate, downRate                 string // bandwidth limits, KiB/s
	conflict                         string
	dir                              string
	// dirRev counts the edits of dir (typing, clearing, a picked folder): a folder
	// chooser's answer applies only to the edit it was opened over.
	dirRev               int
	logOn                bool
	recentOps            string // how many recent operations to keep
	keepOps              bool   // keep them when another account is chosen
	http2, softRender    bool   // HTTP/2 with the services; drawing on the CPU
	trayOn, quitIdle     bool
	cmdLinked            bool // macOS: the pail command is linked to this app
	themeIdx             int
	updPolicy, updSource string
	proxy                proxyForm          // the Network section (proxy_view.go)
	savedProxy           core.ProxySettings // the proxy as saved
	errs                 map[string]string  // by setting key: why the last edit was not saved
	saved                map[string]time.Time
}

// st is the form's store (made on first use, empty until loadSettingsForm).
func (f *settingsForm) st() *ui.Store[settingsState] {
	if f.form == nil {
		f.form = ui.NewStore(settingsState{})
	}
	return f.form
}

// now is the form as it stands.
func (f *settingsForm) now() settingsState { return f.st().Peek() }

// update edits the form.
func (f *settingsForm) update(fn func(*settingsState)) { f.st().Update(fn) }

// setErr files why key was not saved.
func (s *settingsState) setErr(key, msg string) {
	s.errs = withEntry(s.errs, key, msg)
}

// clearErr forgets the failure of key.
func (s *settingsState) clearErr(key string) {
	if _, ok := s.errs[key]; ok {
		s.errs = maps.Clone(s.errs)
		delete(s.errs, key)
	}
}

// markSaved notes that key was saved now.
func (s *settingsState) markSaved(key string) {
	s.saved = withEntry(s.saved, key, time.Now())
}

func (s *settingsState) clearSaved(key string) {
	if _, ok := s.saved[key]; ok {
		s.saved = maps.Clone(s.saved)
		delete(s.saved, key)
	}
}

// withEntry is m with key set, as a new map: a map in a store is replaced,
// never edited, so a reader of the old one is not changed under it.
func withEntry[V any](m map[string]V, key string, v V) map[string]V {
	out := maps.Clone(m)
	if out == nil {
		out = map[string]V{}
	}
	out[key] = v
	return out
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
	text       func(f *settingsState) *string
	get        func(core.Settings) int
	set        func(*core.Settings, int)
}

var numSettings = []numSetting{
	{"upload", locales.SettingsUploads, locales.SettingsUploadsHelp, 1, 64, "",
		func(f *settingsState) *string { return &f.upload },
		func(s core.Settings) int { return s.Limits.Upload },
		func(s *core.Settings, n int) { s.Limits.Upload = n }},
	{"download", locales.SettingsDownloadsN, locales.SettingsDownloadsNHelp, 1, 64, "",
		func(f *settingsState) *string { return &f.download },
		func(s core.Settings) int { return s.Limits.Download },
		func(s *core.Settings, n int) { s.Limits.Download = n }},
	{"other", locales.SettingsOther, locales.SettingsOtherHelp, 1, 64, "",
		func(f *settingsState) *string { return &f.other },
		func(s core.Settings) int { return s.Limits.Other },
		func(s *core.Settings, n int) { s.Limits.Other = n }},
	{"workers", locales.SettingsWorkers, locales.SettingsWorkersHelp, 1, 64, "",
		func(f *settingsState) *string { return &f.workers },
		func(s core.Settings) int { return s.BulkWorkers },
		func(s *core.Settings, n int) { s.BulkWorkers = n }},
	{"part", locales.SettingsPart, locales.SettingsPartHelp, 5, 5120, " MiB",
		func(f *settingsState) *string { return &f.part },
		func(s core.Settings) int { return s.PartSizeMiB },
		func(s *core.Settings, n int) { s.PartSizeMiB = n }},
	{"upRate", locales.SettingsUploadRate, locales.SettingsRateHelp, 0, core.MaxBandwidthKiBps, " KiB/s",
		func(f *settingsState) *string { return &f.upRate },
		func(s core.Settings) int { return s.UploadKiBps },
		func(s *core.Settings, n int) { s.UploadKiBps = n }},
	{"downRate", locales.SettingsDownloadRate, locales.SettingsRateHelp, 0, core.MaxBandwidthKiBps, " KiB/s",
		func(f *settingsState) *string { return &f.downRate },
		func(s core.Settings) int { return s.DownloadKiBps },
		func(s *core.Settings, n int) { s.DownloadKiBps = n }},
	{"recentOps", locales.SettingsRecentOps, locales.SettingsRecentOpsHelp, core.MinRecentOps, core.MaxRecentOps, "",
		func(f *settingsState) *string { return &f.recentOps },
		func(s core.Settings) int { return s.RecentOps },
		func(s *core.Settings, n int) { s.RecentOps = n }},
}

// loadSettingsForm fills the form from the saved settings. The store is made
// with its value (not written), so calling it as the view is built writes
// nothing.
func (a *app) loadSettingsForm() {
	st := a.settingsNow()
	f := &a.sf
	s := settingsState{errs: map[string]string{}, saved: map[string]time.Time{}}
	s.upload, s.download, s.other = strconv.Itoa(st.Limits.Upload), strconv.Itoa(st.Limits.Download), strconv.Itoa(st.Limits.Other)
	s.workers, s.part = strconv.Itoa(st.BulkWorkers), strconv.Itoa(st.PartSizeMiB)
	s.upRate, s.downRate = strconv.Itoa(st.UploadKiBps), strconv.Itoa(st.DownloadKiBps)
	s.conflict, s.dir = string(st.Conflict), st.DefaultDownloadDir
	s.proxy, s.savedProxy = proxyFormOf(st.Proxy), st.Proxy
	s.logOn = st.LogToFile
	s.recentOps, s.keepOps = strconv.Itoa(st.RecentOps), st.KeepRecentOps
	s.http2, s.softRender = !st.HTTP1Only, st.SoftwareRendering
	if cmdLinkOffered() {
		target, err := cmdLinkTarget()
		f.cmdLinked = err == nil && cmdLinked(cmdLinkPath, target)
	}
	s.cmdLinked = f.cmdLinked
	s.themeIdx = max(0, slices.Index(themeModes, a.themeMode()))
	s.trayOn, s.quitIdle = a.tray.on, a.tray.quitIdle
	s.updPolicy, s.updSource = updatePolicyValue(st.Updates), updateSourceValue(st.Updates)

	f.form = ui.NewStore(s)
	f.langSig = ui.NewSignal(a.lang)
	f.loaded = true
}

// syncPlainSettings copies into the form what other code still keeps as plain
// state: the tray's two switches and whether the command is linked.
func (a *app) syncPlainSettings() {
	if !a.sf.loaded {
		return
	}
	on, idle, linked := a.tray.on, a.tray.quitIdle, a.sf.cmdLinked
	a.sf.update(func(s *settingsState) { s.trayOn, s.quitIdle, s.cmdLinked = on, idle, linked })
}

// syncSavedProxy copies the proxy as saved into the form (a vault reset can
// drop the proxy password).
func (a *app) syncSavedProxy() {
	if !a.sf.loaded {
		return
	}
	p := a.svc.Settings().Proxy
	a.sf.update(func(s *settingsState) { s.savedProxy = p })
}

// sfFail files why a setting was not saved, under its field.
func (a *app) sfFail(key, msg string) {
	a.sf.update(func(s *settingsState) { s.setErr(key, msg) })
}

// sfErr returns a reactive reader for the inline error of setting key. Make it
// where the view is built.
func (a *app) sfErr(key string) func() string {
	return a.sf.st().Select(func(s *settingsState) string { return s.errs[key] }).Get
}

// applySetting saves one change: mutate edits a fresh copy of the saved
// settings, so a setting this change does not touch is never overwritten by a
// stale form. Changes are written one at a time, in the order they were made,
// and the app waits for the last of them when it quits (drainSettings).
// revert puts the control back when the save fails.
func (a *app) applySetting(key string, mutate func(*core.Settings), revert func()) {
	a.sf.update(func(s *settingsState) {
		s.clearErr(key)
		s.clearSaved(key)
	})
	if a.settingsPending == nil {
		a.settingsPending = map[string]chan struct{}{}
	}
	prev, done := a.settingsTail, make(chan struct{})
	a.settingsTail, a.settingsPending[key] = done, done
	w := a.writer()
	pend := w.accept(key, mutate)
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
		w.wrote(key, err) // before the writer is said to be done: a drain then sees the error
		close(done)
		a.post(func() {
			defer a.busyOps.Add(-1) // once applied
			w.land(pend)
			if a.settingsPending[key] != done {
				return
			}
			delete(a.settingsPending, key)
			if err != nil {
				if revert != nil {
					revert()
				}
				a.syncPlainSettings()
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
			a.sf.update(func(s *settingsState) { s.markSaved(key) })
		})
	}()
}

// drainSettings waits, at most limit, for the settings saves that were asked
// for to be written: each save waits for the one before it, so the last one
// being done means all are. It is what the app does on the way out, so a switch
// flipped just before closing is kept. It reports whether they all were, and
// written: a write that failed is not reported as drained.
func (a *app) drainSettings(limit time.Duration) bool {
	if tail := a.settingsTail; tail != nil {
		t := time.NewTimer(limit)
		defer t.Stop()
		select {
		case <-tail:
		case <-t.C:
			return false
		}
	}
	return a.writer().failure() == nil
}

// commitNumber checks and saves one number field. An invalid number is
// explained and the field goes back to the saved value.
func (a *app) commitNumber(ns numSetting) {
	st := a.sf.st()
	f := st.Peek()
	cur := ns.get(a.svc.Settings())
	n, err := strconv.Atoi(strings.TrimSpace(*ns.text(&f)))
	if err != nil || n < ns.lo || n > ns.hi {
		msg := locales.SettingsErrNumber(strconv.Itoa(ns.lo), strconv.Itoa(ns.hi), ns.unit)
		st.Update(func(s *settingsState) {
			*ns.text(s) = strconv.Itoa(cur)
			s.setErr(ns.key, msg)
		})
		return
	}
	st.Update(func(s *settingsState) {
		s.clearErr(ns.key)
		*ns.text(s) = strconv.Itoa(n)
	})
	if n == cur && a.settingsPending[ns.key] == nil {
		return
	}
	a.applySetting(ns.key, func(st *core.Settings) { ns.set(st, n) }, func() {
		v := strconv.Itoa(ns.get(a.svc.Settings()))
		a.sf.update(func(s *settingsState) { *ns.text(s) = v })
	})
}

// commitDir checks and saves the default download folder ("" asks every time).
func (a *app) commitDir() {
	st := a.sf.st()
	cur := a.svc.Settings().DefaultDownloadDir
	d := strings.TrimSpace(st.Peek().dir)
	if d != "" && !filepath.IsAbs(d) {
		msg := locales.SettingsErrDir()
		st.Update(func(s *settingsState) {
			s.dir = cur
			s.dirRev++
			s.setErr("dir", msg)
		})
		return
	}
	st.Update(func(s *settingsState) {
		s.clearErr("dir")
		s.dir = d
	})
	if d == cur && a.settingsPending["dir"] == nil {
		return
	}
	a.applySetting("dir", func(st *core.Settings) { st.DefaultDownloadDir = d }, func() {
		v := a.svc.Settings().DefaultDownloadDir
		a.sf.update(func(s *settingsState) {
			s.dir = v
			s.dirRev++
		})
	})
}

// commitConflict saves the file-exists policy.
func (a *app) commitConflict() {
	cur := string(a.svc.Settings().Conflict)
	v := a.sf.now().conflict
	if v == cur && a.settingsPending["conflict"] == nil {
		return
	}
	a.applySetting("conflict", func(st *core.Settings) { st.Conflict = core.ConflictPolicy(v) }, func() {
		saved := string(a.svc.Settings().Conflict)
		a.sf.update(func(s *settingsState) { s.conflict = saved })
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
	a.sf.update(func(s *settingsState) { s.logOn = on })
	a.applySetting("log", func(st *core.Settings) { st.LogToFile = on }, func() {
		v := a.svc.Settings().LogToFile
		a.sf.update(func(s *settingsState) { s.logOn = v })
	})
}

// setKeepRecentOps chooses whether the list of recent operations survives a
// change of account, and saves the choice. It takes effect at the next change.
func (a *app) setKeepRecentOps(on bool) {
	a.sf.update(func(s *settingsState) { s.keepOps = on })
	a.applySetting("keepOps", func(st *core.Settings) { st.KeepRecentOps = on }, func() {
		v := a.svc.Settings().KeepRecentOps
		a.sf.update(func(s *settingsState) { s.keepOps = v })
	})
}

// setHTTP2 chooses whether requests use HTTP/2 where it is offered, and saves
// the choice. The next request of each account connects anew.
func (a *app) setHTTP2(on bool) {
	a.sf.update(func(s *settingsState) { s.http2 = on })
	a.applySetting("http2", func(st *core.Settings) { st.HTTP1Only = !on }, func() {
		v := !a.svc.Settings().HTTP1Only
		a.sf.update(func(s *settingsState) { s.http2 = v })
	})
}

// setSoftwareRendering chooses whether the window is drawn on the CPU, and
// saves the choice. It takes effect when the app starts again.
func (a *app) setSoftwareRendering(on bool) {
	a.sf.update(func(s *settingsState) { s.softRender = on })
	a.applySetting("softRender", func(st *core.Settings) { st.SoftwareRendering = on }, func() {
		v := a.svc.Settings().SoftwareRendering
		a.sf.update(func(s *settingsState) { s.softRender = v })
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

// chooseDownloadDir asks for a folder for the downloads. The chooser belongs to
// the edit of the folder field it was opened over: if the field was edited (or
// the page made again) while the chooser was up, its answer is dropped, so it
// never overwrites a newer draft.
func (a *app) chooseDownloadDir() {
	st := a.sf.st()
	rev := st.Peek().dirRev
	a.sf.pickSeq++ // the chooser asked for last is the one that counts
	seq := a.sf.pickSeq
	go func() {
		ds := a.pick(true)
		if len(ds) == 0 {
			return
		}
		a.post(func() {
			if a.sf.st() != st || a.sf.pickSeq != seq || st.Peek().dirRev != rev {
				return
			}
			st.Update(func(s *settingsState) {
				s.dir = ds[0]
				s.dirRev++
			})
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
	st := a.sf.st()
	at := st.Select(func(s *settingsState) time.Time { return s.saved[key] })
	var cancel func()
	clearTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(clearTimer)
	// show says the mark for the save at t and sets the time it goes.
	show := func(t time.Time) bool {
		clearTimer()
		left := savedFor - time.Since(t)
		if t.IsZero() || left <= 0 {
			return false
		}
		return true
	}
	t0 := at.Peek()
	shown := ui.NewSignal(show(t0))
	arm := func(t time.Time) {
		cancel = c.After(savedFor-time.Since(t), func() {
			cancel = nil
			shown.Set(false)
		})
	}
	if shown.Peek() {
		arm(t0)
	}
	ui.Watch(at.Get, func(t, _ time.Time) {
		on := show(t)
		shown.Set(on)
		if on {
			arm(t)
		}
	})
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
		if a.sf.now().errs[key] != "" {
			a.sf.update(func(s *settingsState) { s.clearErr(key) })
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
	st := a.sf.st()
	sig := storeSig(st, ns.text)
	errFn := a.sfErr(ns.key)
	a.settingsRowHelp(ns.label(), ns.tip(), errFn, func() {
		a.savedMark(ns.key)
		in := inputBox(sig, ns.label(), "", inputOpts{
			width:     settingsNumW,
			invalidFn: func() bool { return errFn() != "" },
			suffix:    strings.TrimSpace(ns.unit),
		})
		a.commitOnLeave(ns.key, in, storeSet(st, sig, ns.text, nil), func() {
			a.commitNumber(ns)
		})
	})
}

func (a *app) settingsView() {
	c := ui.Current()
	if !a.sf.loaded {
		a.loadSettingsForm()
	}
	st := a.sf.st()
	n := &a.srail
	sc := n.scrollState()
	if !n.bp.set {
		n.bp.at = settingsRailNeed
	}

	type scrollPos struct {
		y         float32
		scrolling bool
	}
	ui.Watch(func() scrollPos {
		return scrollPos{y: sc.Y(), scrolling: sc.Scrolling()}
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
		n.measure(sc.Y())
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
		// The page is gone (left, or its window to the tray): a folder chooser
		// still up answers nobody.
		a.sf.pickSeq++
	})
	// A section asked for (openUpdates) while the page is up.
	ui.Watch(n.wantSignal().Get, func(_, _ int) { tryWant() })

	// The tray's switches and the command link are plain state that tray.go and
	// cmdlink.go write and announce with notifyTool: this is the one place the
	// page still follows that announcement, until they write the form.
	if a.toolRev != nil {
		ui.Watch(a.toolRev.Get, func(_, _ uint64) { a.syncPlainSettings() })
	}
	ui.Watch(a.themeSig.Get, func(mode, _ string) {
		idx := max(0, slices.Index(themeModes, mode))
		st.Update(func(s *settingsState) { s.themeIdx = idx })
	})

	railMemo := ui.NewMemo(func() bool {
		return !n.bp.update(a.layout().barW)
	})
	curMemo := ui.NewMemo(n.current)

	ui.Row().Key("settings").Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		ui.Show(railMemo, func() {
			a.settingsRailView(curMemo)
		})
		page := ui.ScrollView().TrackScroll(sc).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).ScrollbarInsets(style.Pad(0, 2, 0, 0))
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
	// A section asked for before the page was up (openUpdates opens it first).
	ui.Untrack(func() bool { tryWant(); return true })
}

func (a *app) appearanceSection() {
	st := a.sf.st()
	themeSig := storeSig(st, func(s *settingsState) *int { return &s.themeIdx })
	langSig := a.sf.langSig
	if langSig == nil {
		langSig = ui.NewSignal(a.lang)
		a.sf.langSig = langSig
	}
	traySig := storeSig(st, func(s *settingsState) *bool { return &s.trayOn })
	quitIdleSig := storeSig(st, func(s *settingsState) *bool { return &s.quitIdle })
	softSig := storeSig(st, func(s *settingsState) *bool { return &s.softRender })
	cmdSig := storeSig(st, func(s *settingsState) *bool { return &s.cmdLinked })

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
	st := a.sf.st()
	conflictSig := storeSig(st, func(s *settingsState) *string { return &s.conflict })
	a.settingsGroup("transfers", func() {
		a.settingsCard(func() {
			for _, ns := range numSettings[:7] {
				a.numberRow(ns)
			}
			a.settingsRowHelp(locales.SettingsConflictRow(), locales.SettingsConflictHelp(), a.sfErr("conflict"), func() {
				a.savedMark("conflict")
				selectBox(locales.SettingsConflictLabel(), conflictSig, conflictChoices(), settingsSelW).OnChange(func() {
					storeSet(st, conflictSig, func(s *settingsState) *string { return &s.conflict }, nil)()
					a.commitConflict()
				})
			})
		})
	})
}

func (a *app) downloadsSection() {
	st := a.sf.st()
	dirField := func(s *settingsState) *string { return &s.dir }
	dirSig := storeSig(st, dirField)
	errFn := a.sfErr("dir")
	// Every edit of the field is a new draft: a chooser opened over an older one
	// does not replace it (chooseDownloadDir).
	syncDir := func() {
		v := dirSig.Peek()
		st.Update(func(s *settingsState) {
			if s.dir != v {
				s.dir = v
				s.dirRev++
			}
		})
	}
	a.settingsGroup("downloads", func() {
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsDir(), locales.SettingsDirHelp(), errFn, func() {
				a.savedMark("dir")
				ui.Box().Style(style.Basis(settingsWideW), style.Shrink(1), style.MinWidth(120)).Children(func() {
					in := inputBox(dirSig, locales.SettingsDir(), locales.SettingsDirPlaceholder(), inputOpts{
						invalidFn: func() bool { return errFn() != "" },
					})
					in.Style(style.When(func() bool { return dirSig.Get() != "" }, style.Font("monospace")))
					a.commitOnLeave("dir", in, syncDir, a.commitDir)
				})
				secondaryButton(locales.CommonChoose(), false).Style(style.NoShrink(true)).OnClick(func() {
					a.chooseDownloadDir()
				})
				ui.Show(func() bool { return dirSig.Get() != "" }, func() {
					ghostButton(icons.Get("x"), "", locales.SettingsClear(), false).Label(locales.SettingsClearLabel()).Style(style.NoShrink(true)).OnClick(func() {
						dirSig.Set("")
						syncDir()
						a.commitDir()
					})
				})
			})
		})
	})
}

func (a *app) diagnosticsSection() {
	st := a.sf.st()
	logSig := storeSig(st, func(s *settingsState) *bool { return &s.logOn })
	keepOpsSig := storeSig(st, func(s *settingsState) *bool { return &s.keepOps })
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

// ---- the writer of the settings ---------------------------------------------------------------

// settingsWriter keeps what the settings saves that were accepted have come to:
// the ones still on their way (so a page made while they are, shows their
// values, not the older saved ones) and the ones that failed (so quitting does
// not call a failed write drained). The saves themselves run in order on
// goroutines (applySetting); this is only their record, behind a mutex.
type settingsWriter struct {
	mu      sync.Mutex
	pending []*pendingSetting
	failed  map[string]error // by setting key, until a later save of it succeeds
}

// pendingSetting is a save that was accepted and has not landed yet.
type pendingSetting struct {
	key    string
	mutate func(*core.Settings)
}

// writer is the record of the settings saves.
func (a *app) writer() *settingsWriter {
	if a.mg.setw == nil {
		a.mg.setw = &settingsWriter{}
	}
	return a.mg.setw
}

// accept records a save that is about to be queued.
func (w *settingsWriter) accept(key string, mutate func(*core.Settings)) *pendingSetting {
	p := &pendingSetting{key: key, mutate: mutate}
	w.mu.Lock()
	w.pending = append(w.pending, p)
	w.mu.Unlock()
	return p
}

// land drops a save that has been written (or failed) and told to the page.
func (w *settingsWriter) land(p *pendingSetting) {
	w.mu.Lock()
	w.pending = slices.DeleteFunc(w.pending, func(q *pendingSetting) bool { return q == p })
	w.mu.Unlock()
}

// wrote records how the write of key ended. It is called before the save is
// said to be done, so whoever waits for it then finds the error.
func (w *settingsWriter) wrote(key string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil {
		delete(w.failed, key)
		return
	}
	if w.failed == nil {
		w.failed = map[string]error{}
	}
	w.failed[key] = err
}

// failure is the writes that failed and were not saved since, nil when none.
func (w *settingsWriter) failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	keys := slices.Sorted(maps.Keys(w.failed))
	errs := make([]error, 0, len(keys))
	for _, k := range keys {
		errs = append(errs, fmt.Errorf("saving %s: %w", k, w.failed[k]))
	}
	return errors.Join(errs...)
}

// settingsNow is the settings as the saved file will hold them once the saves
// accepted so far have been written: the saved ones with those applied in order.
func (a *app) settingsNow() core.Settings {
	st := a.svc.Settings()
	w := a.writer()
	w.mu.Lock()
	pend := slices.Clone(w.pending)
	w.mu.Unlock()
	for _, p := range pend {
		p.mutate(&st)
	}
	return st
}
