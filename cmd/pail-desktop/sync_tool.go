package main

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Sync jobs tool: saved jobs on the left, the chosen job's editor on the
// right, and below it the preview of what a run would do. Run executes
// exactly the previewed plan; editing the job clears the preview.

type syncForm struct {
	name, dir, acct, bucket, prefix string
	up                              int // segmented: 0 upload, 1 download
	mode, compare, excludes         string
	noRules                         bool
}

type syncState struct {
	gen      int
	jobs     []core.SyncJob
	sel      int // index of the chosen saved job, -1 for the new draft
	hasDraft bool
	f        syncForm
	err      string
	saving   bool

	buckets map[string][]string // account id -> bucket names
	bLoad   map[string]bool
	bErr    map[string]string // account id -> why its buckets could not be listed (not cached as an empty list)

	pv       *core.SyncPreview
	pvSig    string
	pvBusy   bool
	pvErr    string
	pvGen    int
	pvCancel context.CancelFunc
	filter   int // 0 all, 1 changes, 2 deletes, 3 skipped
	shown    []core.SyncAction
	shownPV  *core.SyncPreview
	shownF   int
	base     string // signature of a new draft as created, to tell whether it was edited
	dsc      struct {
		open bool
		name string
		then func()
	}

	// Reactive signals for MyGo 1.0 views.
	rev         *ui.Signal[uint64]
	nameSig     *ui.Signal[string]
	dirSig      *ui.Signal[string]
	acctSig     *ui.Signal[string]
	bucketSig   *ui.Signal[string]
	prefixSig   *ui.Signal[string]
	upSig       *ui.Signal[int]
	modeSig     *ui.Signal[string]
	compareSig  *ui.Signal[string]
	excludesSig *ui.Signal[string]
	filterSig   *ui.Signal[int]
	shownSig    *ui.Signal[[]core.SyncAction]
}

func (s *syncState) initSigs() {
	if s.rev == nil {
		s.rev = revSig()
	}
	ensureSig(&s.nameSig, s.f.name)
	ensureSig(&s.dirSig, s.f.dir)
	ensureSig(&s.acctSig, s.f.acct)
	ensureSig(&s.bucketSig, s.f.bucket)
	ensureSig(&s.prefixSig, s.f.prefix)
	ensureSig(&s.upSig, s.f.up)
	ensureSig(&s.modeSig, s.f.mode)
	ensureSig(&s.compareSig, s.f.compare)
	ensureSig(&s.excludesSig, s.f.excludes)
	ensureSig(&s.filterSig, s.filter)
	if s.shownSig == nil {
		s.shownSig = ui.NewSignalFunc(s.shown, nil)
	}
}

func (s *syncState) syncSigs() {
	setSig(&s.nameSig, s.f.name)
	setSig(&s.dirSig, s.f.dir)
	setSig(&s.acctSig, s.f.acct)
	setSig(&s.bucketSig, s.f.bucket)
	setSig(&s.prefixSig, s.f.prefix)
	setSig(&s.upSig, s.f.up)
	setSig(&s.modeSig, s.f.mode)
	setSig(&s.compareSig, s.f.compare)
	setSig(&s.excludesSig, s.f.excludes)
	setSig(&s.filterSig, s.filter)
	if s.shownSig == nil {
		s.shownSig = ui.NewSignalFunc(s.shown, nil)
	} else {
		s.shownSig.Set(s.shown)
	}
}

func (s *syncState) track() {
	if s.rev != nil {
		s.rev.Get()
	}
}

func (s *syncState) bump() {
	bumpRev(s.rev)
}

func syncModeChoices() []choice {
	return []choice{
		{"new", locales.SyncModeNew()},
		{"new_changed", locales.SyncModeNewChanged()},
		{"mirror", locales.SyncModeMirror()},
	}
}

func syncCompareChoices() []choice {
	return []choice{
		{"size_time", locales.SyncCompareSizeTime()},
		{"size", locales.CommonSize()},
		{"checksum", locales.SyncCompareChecksum()},
	}
}

func syncColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: "", ID: "op", Width: 36, Fixed: true},
		{Title: locales.SyncPath(), ID: "path", MinWidth: 200},
		{Title: locales.SyncReason(), ID: "reason", Width: 180, MinWidth: 80},
		{Title: locales.CommonSize(), ID: "size", Width: 90, MinWidth: 60, Align: style.End},
	}
}

// syncReasons are the fixed reasons the application layer gives to a sync
// action; any other reason (it may carry a detail) is shown as it came.
var syncReasons = map[string]func() string{
	"new":                  locales.SyncReasonNew,
	"exists":               locales.SyncReasonExists,
	"size differs":         locales.SyncReasonSizeDiffers,
	"newer":                locales.SyncReasonNewer,
	"time differs":         locales.SyncReasonTimeDiffers,
	"checksum differs":     locales.SyncReasonChecksumDiffers,
	"no checksum metadata": locales.SyncReasonNoChecksum,
	"no size metadata":     locales.SyncReasonNoSize,
	"unchanged":            locales.SyncReasonUnchanged,
	"not in the source":    locales.SyncReasonNotInSource,
	"excluded":             locales.SyncReasonExcluded,

	"symbolic link (not followed)":                         locales.SyncReasonSymlink,
	"reparse point or irregular file (not followed)":       locales.SyncReasonReparse,
	"Pail temporary file":                                  locales.SyncReasonTemp,
	"not a regular file (device, socket or pipe)":          locales.SyncReasonIrregular,
	"name is not valid UTF-8":                              locales.SyncReasonBadName,
	"object key is longer than 1024 bytes":                 locales.SyncReasonLongKey,
	"the remote object has no ETag to guard the overwrite": locales.SyncReasonNoETag,
}

// syncReason words the reason of a previewed action.
func syncReason(r string) string {
	if f, ok := syncReasons[r]; ok {
		return f()
	}
	return r
}

func newSyncForm(acct, bucket string) syncForm {
	return syncForm{acct: acct, bucket: bucket, mode: "new_changed", compare: "size_time"}
}

func formFromJob(j core.SyncJob) syncForm {
	f := syncForm{name: j.Name, dir: j.LocalDir, acct: j.Remote.AccountID, bucket: j.Remote.Bucket, prefix: j.Remote.Prefix,
		mode: j.Mode, compare: j.Compare, excludes: strings.Join(j.Excludes, "\n"), noRules: j.NoRules}
	if j.Direction == "download" {
		f.up = 1
	}
	return f
}

func (f *syncForm) job(id string) core.SyncJob {
	j := core.SyncJob{ID: id, Name: strings.TrimSpace(f.name), LocalDir: strings.TrimSpace(f.dir),
		Remote:    Scope{AccountID: f.acct, Bucket: strings.TrimSpace(f.bucket), Prefix: strings.TrimSpace(f.prefix)},
		Direction: "upload", Mode: f.mode, Compare: f.compare, NoRules: f.noRules}
	if f.up == 1 {
		j.Direction = "download"
	}
	for _, l := range strings.Split(f.excludes, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			j.Excludes = append(j.Excludes, l)
		}
	}
	return j
}

func jobSig(j core.SyncJob) string {
	b, _ := json.Marshal(j)
	return string(b)
}

func (s *syncState) jobID() string {
	if s.sel >= 0 && s.sel < len(s.jobs) {
		return s.jobs[s.sel].ID
	}
	return ""
}

func (s *syncState) draftJob() core.SyncJob { return s.f.job(s.jobID()) }

// edited reports unsaved edits: a saved job that differs from its saved form,
// or a new draft the user has changed.
func (s *syncState) edited() bool {
	switch {
	case s.sel >= 0 && s.sel < len(s.jobs):
		return jobSig(s.draftJob()) != jobSig(s.jobs[s.sel])
	case s.hasDraft:
		return jobSig(s.draftJob()) != s.base
	}
	return false
}

// syncGuard runs then at once, or after the user decided what happens to
// unsaved edits.
func (a *app) syncGuard(then func()) {
	s := &a.tl.sync
	if !s.edited() {
		then()
		return
	}
	name := strings.TrimSpace(s.f.name)
	if name == "" && s.sel >= 0 && s.sel < len(s.jobs) {
		name = s.jobs[s.sel].Name
	}
	s.dsc.open, s.dsc.name, s.dsc.then = true, cmp.Or(name, locales.SyncNewJob()), then
	a.notifyDlg()
}

func (s *syncState) dirty() bool {
	if s.sel < 0 {
		return s.hasDraft
	}
	return jobSig(s.draftJob()) != jobSig(s.jobs[s.sel])
}

// remoteText is "s3://bucket/prefix".
func remoteText(r Scope) string { return "s3://" + r.Bucket + "/" + r.Prefix }

// ---- model ------------------------------------------------------------------------------------

func (a *app) syncEnter() {
	s := &a.tl.sync
	if s.edited() {
		// Unsaved edits wait where the user left them: leaving the tool by the
		// sidebar, the palette or another account does not throw them away.
		s.initSigs()
		return
	}
	if s.pvCancel != nil {
		s.pvCancel()
	}
	*s = syncState{sel: -1, buckets: map[string][]string{}, bLoad: map[string]bool{}, bErr: map[string]string{}, pvGen: s.pvGen + 1, gen: s.gen + 1}
	s.jobs = a.svc.SyncJobs()
	if len(s.jobs) > 0 {
		s.sel = 0
		s.f = formFromJob(s.jobs[0])
	}
	// Create fresh signals on enter (no writes to existing signals -> zero OwnedWrites).
	s.initSigs()
	if s.sel >= 0 {
		a.syncEnsureBuckets(s.f.acct)
	}
}

func (a *app) syncClearPreview() {
	s := &a.tl.sync
	if s.pvCancel != nil {
		s.pvCancel()
		s.pvCancel = nil
	}
	s.pvGen++
	s.pv, s.pvBusy, s.pvErr, s.shown, s.shownPV = nil, false, "", nil, nil
	if s.shownSig != nil {
		s.shownSig.Set(nil)
	}
	s.bump()
}

func (a *app) syncSelect(i int) {
	s := &a.tl.sync
	if i < 0 || i >= len(s.jobs) {
		return
	}
	s.sel, s.hasDraft, s.err = i, false, ""
	s.gen++
	s.saving = false
	s.f = formFromJob(s.jobs[i])
	a.syncClearPreview()
	s.syncSigs()
	a.syncEnsureBuckets(s.f.acct)
	s.bump()
}

func (a *app) syncNew() {
	s := &a.tl.sync
	s.sel, s.hasDraft, s.err = -1, true, ""
	s.gen++
	s.saving = false
	s.f = newSyncForm(a.accountID, a.scope.Bucket)
	s.base = jobSig(s.draftJob())
	a.syncClearPreview()
	s.syncSigs()
	a.syncEnsureBuckets(s.f.acct)
	s.bump()
}

// syncOnFormEdit clears any stale preview after a form field changes.
func (a *app) syncOnFormEdit() {
	s := &a.tl.sync
	if s.pv != nil && s.pvSig != jobSig(s.draftJob()) {
		a.syncClearPreview()
		return
	}
	s.bump()
}

// syncEnsureBuckets loads the bucket names of the form's account once.
func (a *app) syncEnsureBuckets(acct string) {
	s := &a.tl.sync
	if acct == "" || s.buckets == nil {
		return
	}
	if _, ok := s.buckets[acct]; ok || s.bLoad[acct] || s.bErr[acct] != "" {
		return
	}
	if acct == a.accountID && len(a.buckets) > 0 {
		for _, b := range a.buckets {
			s.buckets[acct] = append(s.buckets[acct], b.Name)
		}
		return
	}
	s.bLoad[acct] = true
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		bs, err := a.svc.Buckets(ctx, acct)
		return func() {
			delete(s.bLoad, acct)
			if err != nil {
				// Not remembered as "no buckets": the form says why and Retry asks again.
				s.bErr[acct] = humanError(err)
				s.bump()
				return
			}
			names := []string{}
			for _, b := range bs {
				names = append(names, b.Name)
			}
			s.buckets[acct] = names
			s.bump()
		}
	})
}

func (a *app) syncSave(then ...func()) {
	s := &a.tl.sync
	if s.saving || (s.sel < 0 && !s.hasDraft) {
		return
	}
	job := s.draftJob()
	gen, form := s.gen, s.f
	s.saving, s.err = true, ""
	s.bump()
	a.bg(func() func() {
		saved, err := a.svc.SaveSyncJob(job)
		return func() {
			current := s.gen == gen
			if current {
				s.saving = false
			}
			if err != nil {
				if current {
					s.err = humanError(err)
					s.bump()
				} else {
					a.toast(humanError(err))
				}
				return
			}
			id := s.jobID()
			if current {
				id = saved.ID
			}
			s.jobs = a.svc.SyncJobs()
			s.sel = -1
			for i, j := range s.jobs {
				if j.ID == id {
					s.sel = i
				}
			}
			a.toast(locales.SyncSaved())
			if !current {
				s.bump()
				return
			}
			s.hasDraft = false
			if s.f != form {
				s.bump()
				return // later edits still belong to this saved job
			}
			s.f = formFromJob(saved)
			s.syncSigs()
			s.bump()
			for _, f := range then {
				if f != nil {
					f()
				}
			}
		}
	})
}

func (a *app) syncAskDelete() {
	s := &a.tl.sync
	if s.sel < 0 {
		if s.hasDraft {
			s.hasDraft = false
			a.syncClearPreview()
			if len(s.jobs) > 0 {
				a.syncSelect(0)
			} else {
				s.bump()
			}
		}
		return
	}
	j := s.jobs[s.sel]
	name := j.Name
	a.confirm = confirmState{
		open: true, title: locales.SyncDeleteTitle(),
		rows:    []KV{{locales.SyncRowJob(), name}, {locales.SyncRowLocal(), j.LocalDir}, {locales.SyncRowRemote(), remoteText(j.Remote)}},
		message: locales.SyncDeleteNote(),
		action:  locales.SyncDeleteAction(), danger: true,
		run: func() {
			gen := s.gen
			a.bg(func() func() {
				err := a.svc.DeleteSyncJob(j.ID)
				return func() {
					if gen != s.gen {
						// The tool was left or another job chosen meanwhile: only the
						// list of jobs is brought up to date, not what is on screen.
						if err == nil {
							s.jobs = a.svc.SyncJobs()
							s.bump()
						}
						return
					}
					if err != nil {
						s.err = humanError(err)
						s.bump()
						return
					}
					s.jobs = a.svc.SyncJobs()
					s.sel, s.hasDraft = -1, false
					a.syncClearPreview()
					if len(s.jobs) > 0 {
						a.syncSelect(0)
					} else {
						s.bump()
					}
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

func (a *app) syncChoose() {
	go func() {
		ds := a.pick(true)
		if len(ds) == 0 {
			return
		}
		a.post(func() {
			s := &a.tl.sync
			s.f.dir = ds[0]
			if s.dirSig != nil {
				s.dirSig.Set(ds[0])
			}
			a.syncOnFormEdit()
		})
	}()
}

func (a *app) syncPreview() {
	s := &a.tl.sync
	if s.pvBusy || (s.sel < 0 && !s.hasDraft) {
		return
	}
	job := s.draftJob()
	a.syncClearPreview()
	if job.LocalDir == "" || job.Remote.Bucket == "" {
		s.pvErr = locales.SyncChooseFirst()
		s.bump()
		return
	}
	gen, sig := s.pvGen, jobSig(job)
	ctx, cancel := a.timeout(10 * time.Minute)
	s.pvCancel, s.pvBusy = cancel, true
	s.bump()
	a.bg(func() func() {
		defer cancel()
		pv, err := a.svc.PreviewSync(ctx, job)
		return func() {
			if gen != s.pvGen {
				return
			}
			s.pvBusy = false
			if err != nil {
				s.pvErr = humanError(err)
				s.bump()
				return
			}
			s.pv, s.pvSig, s.filter = &pv, sig, 0
			if s.filterSig != nil {
				s.filterSig.Set(0)
			}
			s.rebuildShown()
			s.bump()
		}
	})
}

// rebuildShown filters the previewed actions for the table.
func (s *syncState) rebuildShown() {
	s.shown = s.shown[:0]
	if s.pv != nil {
		for _, act := range s.pv.Actions {
			ok := false
			switch s.filter {
			case 0:
				ok = true
			case 1:
				ok = act.Op == "upload" || act.Op == "download"
			case 2:
				ok = act.Op == "delete"
			case 3:
				ok = act.Op == "skip"
			}
			if ok {
				s.shown = append(s.shown, act)
			}
		}
	}
	s.shownPV, s.shownF = s.pv, s.filter
	if s.shownSig != nil {
		s.shownSig.Set(s.shown)
	}
}

// trashName is where local deletes of a sync go.
func trashName() string {
	if runtime.GOOS == "windows" {
		return locales.SyncTrashRecycleBin()
	}
	return locales.SyncTrashTrash()
}

// syncAskRun runs the previewed plan. The preview beside the button already
// says what will happen, so Run is the decision; only a plan that deletes
// files asks once more, with the deletes in Danger.
func (a *app) syncAskRun() {
	s := &a.tl.sync
	if s.pv == nil {
		return
	}
	pv := *s.pv
	if pv.Uploads+pv.Downloads+pv.Deletes == 0 {
		a.toast(locales.SyncNothingToDo())
		return
	}
	if pv.Deletes == 0 {
		a.runSync(pv)
		return
	}
	job := pv.Job
	rows := []KV{{locales.SyncRowJob(), job.Name}}
	if job.Name == "" {
		rows[0].Value = locales.SyncUntitledJob()
	}
	rows = append(rows, KV{locales.SyncRowLocal(), job.LocalDir}, KV{locales.SyncRowRemote(), remoteText(job.Remote)})
	rows = append(rows, KV{locales.SyncRowUploads(), locales.CommonFiles(pv.Uploads)}, KV{locales.SyncRowDownloads(), locales.CommonFiles(pv.Downloads)})
	rowDeletes := locales.SyncRowDeletes()
	rows = append(rows, KV{rowDeletes, locales.SyncDeleteWill(pv.Deletes)}, KV{locales.CommonSize(), humanBytes(pv.Bytes)})
	msg := ""
	if job.Direction == "download" {
		msg = locales.SyncTrashNote(trashName())
	}
	a.confirm = confirmState{
		open: true, title: locales.SyncRunTitle(), rows: rows, message: msg,
		action: locales.SyncRun(), danger: true, dangerRows: []string{rowDeletes},
		run: func() { a.runSync(pv) },
	}
	a.setConfirmOpen(true)
}

// runSync starts the plan pv.
func (a *app) runSync(pv core.SyncPreview) {
	a.bg(func() func() {
		gid, err := a.svc.RunSync(pv)
		return func() {
			if err != nil {
				a.toast(locales.SyncStartFailed(humanError(err)))
				return
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.syncClearPreview()
			a.toast(locales.SyncStarted())
			// The finish is told like any queued action's: a toast (a system
			// notification while the window is hidden), a line in the recent
			// operations and, if the run wrote to the bucket on screen, its listing.
			a.addWatch(gid, &watch{loc: pv.Job.Remote, kind: "sync", dest: pv.Job.LocalDir, remote: pv.Job.Direction == "upload"})
		}
	})
}

// ---- view -------------------------------------------------------------------------------------

func (a *app) syncView() {
	s := &a.tl.sync
	s.initSigs()
	emptyMemo := ui.NewMemo(func() bool {
		s.track()
		return len(s.jobs) == 0 && !s.hasDraft
	})
	ui.Show(emptyMemo, func() {
		// No list and no editor: one empty state over the whole body.
		emptyAction("refresh-ccw", locales.SyncEmpty(), locales.SyncEmptySub(), locales.SyncNewJob(), func() { a.syncGuard(a.syncNew) })
	}, func() {
		ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
			a.syncList()
			a.syncEditor()
		})
	})
}

func (a *app) syncList() {
	s := &a.tl.sync
	toolPane("sync-pane", 300, func() {
		paneBar("sync-bar", func() {
			paneCreate(locales.SyncNew(), locales.SyncNewTip()).OnClick(func() {
				a.syncGuard(a.syncNew)
			})
			ui.Spacer()
			paneIcon("trash-2", locales.CommonDelete(), locales.SyncDeleteJobTip(), false).
				Disabled(func() bool { s.track(); return s.sel < 0 && !s.hasDraft }).
				OnClick(func() {
					a.syncAskDelete()
				})
		})
		toolListScroll(func() {
			ui.Dynamic(func() {
				s.track()
				for i := range s.jobs {
					idx := i
					j := s.jobs[idx]
					if idx == s.sel {
						j = s.draftJob() // the list follows the edits
						j.Name = cmp.Or(j.Name, s.jobs[idx].Name)
					}
					a.syncRow("job:"+strconv.Itoa(idx), idx == s.sel, j, func() {
						if idx != s.sel {
							a.syncGuard(func() { a.syncSelect(idx) })
						}
					})
				}
				if s.hasDraft {
					j := s.draftJob()
					a.syncRow("job:new", true, j, func() {})
				}
			})
		})
	})
}

func (a *app) syncRow(key string, on bool, j core.SyncJob, click func()) {
	row := toolListRow(key, on)
	row.Children(func() {
		icon := "arrow-up"
		if j.Direction == "download" {
			icon = "arrow-down"
		}
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			name := j.Name
			if name == "" {
				name = locales.SyncNewJob()
			}
			ui.Text(name).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text), style.SingleLine(true))
			line := filepath.Base(j.LocalDir) + " ↔ " + remoteText(j.Remote)
			if j.LocalDir == "" {
				line = remoteText(j.Remote)
			}
			tipIfCut(ui.Text(line).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)), line)
		})
	})
	row.OnClick(func() {
		click()
	})
}

func (a *app) syncEditor() {
	s := &a.tl.sync
	noSel := ui.NewMemo(func() bool {
		s.track()
		return s.sel < 0 && !s.hasDraft
	})
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Show(noSel, func() {
			emptyBlock("refresh-ccw", locales.SyncNoneSelected(), "", 0)
		}, func() {
			paneScroll(func() {
				ui.Column().Style(style.MaxWidth(880), style.Padding(20, 24, 24, 24), style.Gap(16)).Children(func() {
					a.syncFields()
					a.syncActions()
					a.syncPreviewPane()
				})
			})
		})
	})
}

func (a *app) syncFields() {
	s := &a.tl.sync
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("sn", func() {
			formField(locales.CommonName(), "", func() {
				inputBox(s.nameSig, locales.SyncJobName(), locales.SyncNamePh(), inputOpts{}).OnChange(func() {
					s.f.name = s.nameSig.Peek()
					a.syncOnFormEdit()
				})
			})
		})
		ui.Box().Key("sd").Style(style.NoShrink(true)).Children(func() {
			formFieldHelp(locales.SyncDirection(), locales.SyncDirectionHelp(), "", func() {
				segmented(s.upSig, locales.SyncDirection(), locales.SyncUpload(), locales.SyncDownload()).OnChange(func() {
					s.f.up = s.upSig.Peek()
					a.syncOnFormEdit()
				})
			})
		})
	})
	formField(locales.SyncLocalFolder(), "", func() {
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				inputBox(s.dirSig, locales.SyncLocalFolder(), locales.SyncFolderPath(), inputOpts{mono: true}).OnChange(func() {
					s.f.dir = s.dirSig.Peek()
					a.syncOnFormEdit()
				})
			})
			secondaryButton(locales.CommonChoose(), false).OnClick(func() {
				a.syncChoose()
			})
		})
	})
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("sa", func() {
			formField(locales.CommonAccount(), "", func() {
				ui.Dynamic(func() {
					accts := a.accountsSig.Get()
					var opts []choice
					for _, ac := range accts {
						opts = append(opts, choice{ac.ID, ac.Name})
					}
					selectBox(locales.SyncAccountLabel(), s.acctSig, opts, 0).OnChange(func() {
						acct := s.acctSig.Peek()
						s.f.acct = acct
						s.f.bucket = ""
						s.bucketSig.Set("")
						a.syncEnsureBuckets(acct)
						a.syncOnFormEdit()
					})
				})
			})
		})
		cell("sb", func() {
			bucketErr := func() string {
				s.track()
				acct := s.f.acct
				if e := s.bErr[acct]; e != "" && len(s.buckets[acct]) == 0 {
					return locales.SyncBucketsFailed(e)
				}
				return ""
			}
			type bucketKey struct {
				acct   string
				count  int
				hasErr bool
			}
			formField(locales.CommonBucket(), bucketErr, func() {
				ui.DynamicOn(func() bucketKey {
					s.track()
					acct := s.f.acct
					return bucketKey{
						acct:   acct,
						count:  len(s.buckets[acct]),
						hasErr: s.bErr[acct] != "",
					}
				}, func(bk bucketKey) {
					names := s.buckets[bk.acct]
					if len(names) == 0 {
						inputBox(s.bucketSig, locales.SyncBucketLabel(), locales.SyncBucketName(), inputOpts{mono: true}).OnChange(func() {
							s.f.bucket = s.bucketSig.Peek()
							a.syncOnFormEdit()
						})
						if bk.hasErr {
							ghostButton(icons.Get("rotate-cw"), locales.CommonRetry(), locales.CommonRetry(), false).OnClick(func() {
								delete(s.bErr, bk.acct)
								a.syncEnsureBuckets(bk.acct)
								s.bump()
							})
						}
						return
					}
					selectBox(locales.SyncBucketLabel(), s.bucketSig, plainChoices(names, s.f.bucket), 0).OnChange(func() {
						s.f.bucket = s.bucketSig.Peek()
						a.syncOnFormEdit()
					})
				})
			})
		})
		cell("sp", func() {
			formField(locales.CommonPrefix(), "", func() {
				inputBox(s.prefixSig, locales.SyncPrefixLabel(), locales.SyncPrefixPh(), inputOpts{mono: true}).OnChange(func() {
					s.f.prefix = s.prefixSig.Peek()
					a.syncOnFormEdit()
				})
			})
		})
	})
	ui.Row().Style(style.Gap(12), style.Align(style.Start)).Children(func() {
		cell("sm", func() {
			ui.Column().Style(style.Gap(6)).Children(func() {
				formFieldHelp(locales.SyncMode(), locales.SyncModeHelp(trashName()), "", func() {
					selectBox(locales.SyncModeLabel(), s.modeSig, syncModeChoices(), 0).OnChange(func() {
						s.f.mode = s.modeSig.Peek()
						a.syncOnFormEdit()
					})
				})
				ui.Show(func() bool { return s.modeSig.Get() == "mirror" }, func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Start)).Children(func() {
						ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.NoShrink(true), style.Margin(1, 0, 1, 0))
						ui.Text(locales.SyncMirrorWarning()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
					})
				})
			})
		})
		cell("sc", func() {
			formFieldHelp(locales.SyncCompare(), locales.SyncCompareHelp(), "", func() {
				selectBox(locales.SyncCompareLabel(), s.compareSig, syncCompareChoices(), 0).OnChange(func() {
					s.f.compare = s.compareSig.Peek()
					a.syncOnFormEdit()
				})
			})
		})
	})
	formFieldHelp(locales.SyncExcludes(), locales.SyncExcludesHelp(), "", func() {
		textAreaBox(s.excludesSig, locales.SyncExcludes(), locales.SyncExcludesPh(), 72, inputOpts{mono: true}).OnChange(func() {
			s.f.excludes = s.excludesSig.Peek()
			a.syncOnFormEdit()
		})
	})
}

func (a *app) syncActions() {
	s := &a.tl.sync
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		secondaryButton(locales.CommonSave(), false).
			Disabled(func() bool { s.track(); return s.saving || !s.dirty() }).
			OnClick(func() { a.syncSave() })
		secondaryButton(locales.SyncPreview(), false).
			Disabled(func() bool { s.track(); return s.pvBusy }).
			OnClick(func() { a.syncPreview() })
		helpIcon(locales.SyncPreviewHelp())
		ui.Show(func() bool { s.track(); return s.pvBusy }, func() {
			ui.Spinner().Style(style.Width(14), style.Height(14))
			mutedText(locales.SyncComparing())
		})
		ui.Show(func() bool { s.track(); return s.err != "" }, func() {
			ui.Row().Style(style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Dynamic(func() {
					s.track()
					resultLine("circle-alert", style.Palette.Danger, s.err)
				})
			})
		})
		ui.Spacer()
		primaryButton(locales.SyncRun(), false).
			Disabled(func() bool { s.track(); return s.pv == nil || s.pvBusy }).
			OnClick(func() { a.syncAskRun() })
	})
}

func (a *app) syncPreviewPane() {
	s := &a.tl.sync
	ui.Show(func() bool { s.track(); return s.pvErr != "" }, func() {
		ui.Dynamic(func() {
			s.track()
			resultLine("circle-alert", style.Palette.Danger, s.pvErr)
		})
	})
	hasPV := ui.NewMemo(func() bool {
		s.track()
		return s.pv != nil
	})
	ui.Show(hasPV, func() {
		hairline()
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Dynamic(func() {
				s.track()
				pv := s.pv
				if pv == nil {
					return
				}
				chip("arrow-up", locales.SyncUploads(pv.Uploads), style.Palette.Text, false)
				chip("arrow-down", locales.SyncDownloads(pv.Downloads), style.Palette.Text, false)
				if pv.Deletes > 0 {
					chip("trash-2", locales.SyncDeletes(pv.Deletes), style.Palette.Danger, true)
				} else {
					chip("trash-2", locales.SyncDeletes(0), style.Palette.TextMuted, false)
				}
				chip("minus", locales.SyncSkipped(pv.Skips), style.Palette.TextMuted, false)
				if pv.Bytes > 0 {
					ui.Text(humanBytes(pv.Bytes)).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
			})
			ui.Spacer()
			segmented(s.filterSig, locales.SyncFilter(), locales.SyncFilterAll(), locales.SyncFilterChanges(), locales.SyncFilterDeletes(), locales.SyncFilterSkipped()).OnChange(func() {
				s.filter = s.filterSig.Peek()
				s.rebuildShown()
				s.bump()
			})
		})
		ui.DynamicOn(func() int {
			s.track()
			if s.pv == nil || len(s.pv.Actions) == 0 {
				return 0
			}
			if len(s.shown) == 0 {
				return 1
			}
			return 2
		}, func(kind int) {
			switch kind {
			case 0:
				emptyBlock("circle-check", locales.SyncNothing(), "", 120)
			case 1:
				emptyBlock("list-filter", locales.SyncNoActionsFilter(), "", 120)
			default:
				ui.Column().Style(style.Height(300), style.NoShrink(true)).Children(func() {
					toolTable(s.shownSig, func(act core.SyncAction) string { return act.Op + ":" + act.Path }, syncColumns(), func(act core.SyncAction, col int) {
						switch col {
						case 0:
							icon, colTok := "minus", ldTextSubtle
							switch act.Op {
							case "upload":
								icon, colTok = "arrow-up", style.Palette.TextMuted
							case "download":
								icon, colTok = "arrow-down", style.Palette.TextMuted
							case "delete":
								icon, colTok = "trash-2", style.Palette.Danger
							}
							ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(colTok))
						case 1:
							mono(tipIfCut(ui.Text(act.Path).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).TruncateStart(), act.Path))
						case 2:
							secondaryCell(syncReason(act.Reason), true, style.Start)
						case 3:
							secondaryCell(humanBytes(act.Size), act.Size > 0, style.End)
						}
					}).Label(locales.SyncActionsLabel())
				})
			}
		})
	})
}

// syncDiscardDialog asks what to do with unsaved edits before the editor
// moves to another job, a new draft, or out of the tool.
func (a *app) syncDiscardDialog() {
	s := &a.tl.sync
	dialog(a.syncDiscOpenSig, func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		return locales.SyncDiscardTitle(s.dsc.name)
	}, nil, func() {
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			buttonRow(func() {
				secondaryButton(locales.CommonCancel(), false).OnClick(func() {
					s.dsc.open, s.dsc.then = false, nil
					a.notifyDlg()
				})
				ghostDanger(locales.SyncDiscard(), locales.SyncDiscardTip(), false).OnClick(func() {
					then := s.dsc.then
					s.dsc.open, s.dsc.then = false, nil
					a.notifyDlg()
					if then != nil {
						then()
					}
				})
				primaryButton(locales.CommonSave(), false).
					Disabled(func() bool { s.track(); return s.saving }).
					OnClick(func() {
						then := s.dsc.then
						s.dsc.open, s.dsc.then = false, nil
						a.notifyDlg()
						a.syncSave(then)
					})
			})
		})
	})
}
