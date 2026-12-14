package main

import (
	"cmp"
	"context"
	"encoding/json"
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

// Sync jobs tool: saved jobs on the left, the chosen job's editor on the
// right, and below it the preview of what a run would do. Run executes
// exactly the previewed plan; editing the job clears the preview.
//
// What the tool keeps is one store (the jobs, which one is chosen, the bucket
// names asked for, the preview's request) and the boxes of the form, which are
// the form's one source. The bucket names and the preview are reads of the
// mounted view (viewAsync): leaving the tool, choosing another job or the window
// going to the tray cancels them, and a late answer is dropped. A run that was
// accepted is app work: it goes on in the tray.

// syncForm is the form's text as a value; syncSigs holds it as the boxes do.
type syncForm struct {
	name, dir, acct, bucket, prefix string
	up                              int // segmented: 0 upload, 1 download
	mode, compare, excludes         string
	noRules                         bool
}

type syncSigs struct {
	name, dir, acct, bucket, prefix, mode, compare, excludes *ui.Signal[string]
	up                                                       *ui.Signal[int]
	noRules                                                  *ui.Signal[bool]
}

func newSyncSigs(f syncForm) syncSigs {
	return syncSigs{
		name: sigOf(f.name), dir: sigOf(f.dir), acct: sigOf(f.acct), bucket: sigOf(f.bucket), prefix: sigOf(f.prefix),
		mode: sigOf(f.mode), compare: sigOf(f.compare), excludes: sigOf(f.excludes), up: sigOf(f.up), noRules: sigOf(f.noRules),
	}
}

// set fills the boxes with f (a handler's write).
func (g syncSigs) set(f syncForm) {
	g.name.Set(f.name)
	g.dir.Set(f.dir)
	g.acct.Set(f.acct)
	g.bucket.Set(f.bucket)
	g.prefix.Set(f.prefix)
	g.mode.Set(f.mode)
	g.compare.Set(f.compare)
	g.excludes.Set(f.excludes)
	g.up.Set(f.up)
	g.noRules.Set(f.noRules)
}

// form is what the boxes say, untracked; read is the same, tracked.
func (g syncSigs) form() syncForm {
	return syncForm{name: g.name.Peek(), dir: g.dir.Peek(), acct: g.acct.Peek(), bucket: g.bucket.Peek(), prefix: g.prefix.Peek(),
		up: g.up.Peek(), mode: g.mode.Peek(), compare: g.compare.Peek(), excludes: g.excludes.Peek(), noRules: g.noRules.Peek()}
}

func (g syncSigs) read() syncForm {
	return syncForm{name: g.name.Get(), dir: g.dir.Get(), acct: g.acct.Get(), bucket: g.bucket.Get(), prefix: g.prefix.Get(),
		up: g.up.Get(), mode: g.mode.Get(), compare: g.compare.Get(), excludes: g.excludes.Get(), noRules: g.noRules.Get()}
}

// syncTool is what the tool keeps.
type syncTool struct {
	form     uint64 // which form is being edited: it changes as another job, a new draft or a new session takes the boxes
	pick     uint64 // the folder choice asked for last
	jobs     []core.SyncJob
	selID    string // the chosen saved job; "" for none or for the new draft
	hasDraft bool
	base     string // signature of a new draft as created, to tell whether it was edited
	saving   bool
	err      string

	buckets map[string][]string // account id -> bucket names
	bErr    map[string]string   // account id -> why its buckets could not be listed (not cached as an empty list)
	bRetry  int                 // asks for the names again

	pvReq   syncPvKey // the preview asked for; n == 0 for none
	pvFor   string    // signature of the job the preview shown is of
	pvBusy  bool
	running bool
	pvErr   string
}

// syncState is the tool's store, the boxes of its form and the preview, and
// what the discard dialog (syncDiscOpenSig) runs once the draft is dropped.
type syncState struct {
	dsc struct {
		then func()
	}
	discName *ui.Signal[string]

	// viewGen advances when the view that asked for a folder choice goes (syncView's
	// cleanup): the choice is the view's, so an answer after that is dropped, even
	// when an unsaved draft kept the same store and form for the next visit. Plain,
	// so the cleanup can advance it.
	viewGen uint64

	st     *formStore[syncTool]
	f      syncSigs
	pv     *ui.Signal[*core.SyncPreview]
	filter *ui.Signal[int] // 0 all, 1 changes, 2 deletes, 3 skipped
}

// The whole requests of the tool's reads, and their answers.
type (
	syncBKey struct {
		acct  string // "" when nothing needs asking
		retry int
	}
	syncBAnswer struct {
		acct  string
		names []string
	}
	syncPvKey struct {
		n   int    // which request; 0 for none
		job string // the job to preview, as jobSig
	}
	syncPvAnswer struct {
		job string
		pv  *core.SyncPreview
	}
)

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

func (f syncForm) job(id string) core.SyncJob {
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

// at is where the chosen saved job is in the list, -1 for none.
func (t syncTool) at() int {
	if t.selID == "" {
		return -1
	}
	return slices.IndexFunc(t.jobs, func(j core.SyncJob) bool { return j.ID == t.selID })
}

// nothing reports that there is no job, saved or new, chosen.
func (t syncTool) nothing() bool { return t.at() < 0 && !t.hasDraft }

// edited reports unsaved edits: a saved job that differs from its saved form,
// or a new draft the user has changed.
func (t syncTool) edited(f syncForm) bool {
	switch i := t.at(); {
	case i >= 0:
		return jobSig(f.job(t.selID)) != jobSig(t.jobs[i])
	case t.hasDraft:
		return jobSig(f.job("")) != t.base
	}
	return false
}

// dirty is what Save asks: a saved job that differs from its saved form, or a
// new draft.
func (t syncTool) dirty(f syncForm) bool {
	if i := t.at(); i >= 0 {
		return jobSig(f.job(t.selID)) != jobSig(t.jobs[i])
	}
	return t.hasDraft
}

// edited reports unsaved edits of the form on screen (or left behind).
func (s *syncState) edited() bool {
	return s.st != nil && s.st.Peek().edited(s.f.form())
}

// discardName is the signal the discard dialog's title follows.
func (s *syncState) discardName() *ui.Signal[string] {
	if s.discName == nil {
		s.discName = sigOf("")
	}
	return s.discName
}

// syncGuard runs then at once, or after the user decided what happens to
// unsaved edits.
func (a *app) syncGuard(then func()) {
	s := &a.tl.sync
	if !s.edited() {
		then()
		return
	}
	t, f := s.st.Peek(), s.f.form()
	name := strings.TrimSpace(f.name)
	if i := t.at(); name == "" && i >= 0 {
		name = t.jobs[i].Name
	}
	s.discardName().Set(cmp.Or(name, locales.SyncNewJob()))
	s.dsc.then = then
	a.syncDiscOpenSig.Set(true)
}

// remoteText is "s3://bucket/prefix".
func remoteText(r Scope) string { return "s3://" + r.Bucket + "/" + r.Prefix }

// ---- model ------------------------------------------------------------------------------------

// syncEnter makes the state of a session of the tool, or keeps the one whose
// edits are unsaved: leaving the tool by the sidebar, the palette or another
// account does not throw them away.
func (a *app) syncEnter() {
	s := &a.tl.sync
	if s.edited() {
		return
	}
	t := syncTool{hasDraft: false, buckets: map[string][]string{}, bErr: map[string]string{}}
	if s.st != nil {
		t.form = s.st.Peek().form + 1
	}
	t.jobs = a.svc.SyncJobs()
	f := syncForm{}
	if len(t.jobs) > 0 {
		t.selID = t.jobs[0].ID
		f = formFromJob(t.jobs[0])
	}
	s.st, s.f = newForm(t), newSyncSigs(f)
	s.pv, s.filter = ui.NewSignal[*core.SyncPreview](nil), sigOf(0)
}

// syncClearPreview drops the preview and cancels the one being made.
func (a *app) syncClearPreview() {
	s := &a.tl.sync
	if s.st == nil {
		return // the tool was never opened: no preview to drop
	}
	s.st.Update(func(t *syncTool) { t.clearPreview() })
	s.pv.Set(nil)
}

// syncClearAccepted drops the preview that a run was accepted from, once the run
// is queued: only while that preview, in that store, is still the one on show. A
// run queued after the user moved on (another draft, or its own preview in the
// making) leaves the newer one alone.
func (a *app) syncClearAccepted(st *formStore[syncTool], shown *core.SyncPreview) {
	s := &a.tl.sync
	if s.st != st || s.pv == nil || shown == nil || s.pv.Peek() != shown {
		return
	}
	a.syncClearPreview()
}

func (t *syncTool) clearPreview() {
	t.pvReq, t.pvFor, t.pvBusy, t.pvErr = syncPvKey{}, "", false, ""
}

func (a *app) syncSelect(id string) {
	s := &a.tl.sync
	t := s.st.Peek()
	i := slices.IndexFunc(t.jobs, func(j core.SyncJob) bool { return j.ID == id })
	if i < 0 {
		return
	}
	f := formFromJob(t.jobs[i])
	s.st.Update(func(t *syncTool) {
		t.selID, t.hasDraft, t.err, t.saving = id, false, "", false
		t.form++
		t.clearPreview()
	})
	s.f.set(f)
	s.pv.Set(nil)
}

func (a *app) syncNew() {
	s := &a.tl.sync
	f := newSyncForm(a.accountIDSig.Peek(), a.scopeSig.Peek().Bucket)
	s.st.Update(func(t *syncTool) {
		t.selID, t.hasDraft, t.err, t.saving = "", true, "", false
		t.form++
		t.base = jobSig(f.job(""))
		t.clearPreview()
	})
	s.f.set(f)
	s.pv.Set(nil)
}

// syncOnFormEdit clears any stale preview after a form field changes.
func (a *app) syncOnFormEdit() {
	s := &a.tl.sync
	t := s.st.Peek()
	if t.pvBusy || (s.pv.Peek() != nil && t.pvFor != jobSig(s.f.form().job(t.selID))) {
		a.syncClearPreview()
	}
}

// syncRetryBuckets asks again for the bucket names of the form's account.
func (a *app) syncRetryBuckets() {
	a.tl.sync.st.Update(func(t *syncTool) {
		delete(t.bErr, a.tl.sync.f.acct.Peek())
		t.bRetry++
	})
}

func (a *app) syncSave(then ...func()) {
	s := &a.tl.sync
	st := s.st
	t := st.Peek()
	if t.saving || t.nothing() {
		return
	}
	form := s.f.form()
	job := form.job(t.selID)
	id := t.form
	st.Update(func(t *syncTool) { t.saving, t.err = true, "" })
	a.bg(func() func() {
		saved, err := a.svc.SaveSyncJob(job)
		return func() {
			now := st.Peek()
			current := now.form == id
			if current {
				st.Update(func(t *syncTool) { t.saving = false })
			}
			if err != nil {
				if current {
					st.Update(func(t *syncTool) { t.err = humanError(err) })
				} else {
					a.toast(humanError(err))
				}
				return
			}
			sel := now.selID
			if current {
				sel = saved.ID
			}
			jobs := a.svc.SyncJobs()
			if !slices.ContainsFunc(jobs, func(j core.SyncJob) bool { return j.ID == sel }) {
				sel = ""
			}
			a.toast(locales.SyncSaved())
			if !current {
				st.Update(func(t *syncTool) { t.jobs, t.selID = jobs, sel })
				return
			}
			st.Update(func(t *syncTool) { t.jobs, t.selID, t.hasDraft = jobs, sel, false })
			if s.f.form() != form {
				return // later edits still belong to this saved job
			}
			s.f.set(formFromJob(saved))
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
	st := s.st
	t := st.Peek()
	i := t.at()
	if i < 0 {
		if t.hasDraft {
			st.Update(func(t *syncTool) { t.hasDraft = false })
			a.syncClearPreview()
			if len(t.jobs) > 0 {
				a.syncSelect(t.jobs[0].ID)
			}
		}
		return
	}
	j := t.jobs[i]
	a.askConfirm(confirmState{
		title:   locales.SyncDeleteTitle(),
		rows:    []KV{{locales.SyncRowJob(), j.Name}, {locales.SyncRowLocal(), j.LocalDir}, {locales.SyncRowRemote(), remoteText(j.Remote)}},
		message: locales.SyncDeleteNote(),
		action:  locales.SyncDeleteAction(), danger: true,
		run: func() {
			id := st.Peek().form
			a.bg(func() func() {
				err := a.svc.DeleteSyncJob(j.ID)
				return func() {
					if st.Peek().form != id {
						// Another job was chosen meanwhile: only the list of jobs is
						// brought up to date, not what is on screen.
						if err == nil {
							jobs := a.svc.SyncJobs()
							st.Update(func(t *syncTool) { t.jobs = jobs })
						}
						return
					}
					if err != nil {
						st.Update(func(t *syncTool) { t.err = humanError(err) })
						return
					}
					jobs := a.svc.SyncJobs()
					st.Update(func(t *syncTool) { t.jobs, t.selID, t.hasDraft = jobs, "", false })
					a.syncClearPreview()
					if len(jobs) > 0 {
						a.syncSelect(jobs[0].ID)
					}
				}
			})
		},
	})
}

// syncChoose lets the user pick the local folder. The pick is told which form
// asked and which pick it is: the answer of one that was superseded by another
// pick, or that comes after the form was left, changed to another job or made
// anew, is dropped.
func (a *app) syncChoose() {
	s := &a.tl.sync
	st := s.st
	var form, pick uint64
	st.Update(func(t *syncTool) { t.pick++; form, pick = t.form, t.pick })
	view := s.viewGen
	go func() {
		ds := a.pick(true)
		if len(ds) == 0 {
			return
		}
		a.post(func() {
			now := a.tl.sync
			if now.st != st || now.viewGen != view {
				return
			}
			if t := st.Peek(); t.form != form || t.pick != pick {
				return
			}
			now.f.dir.Set(ds[0])
			a.syncOnFormEdit()
		})
	}()
}

func (a *app) syncPreview() {
	s := &a.tl.sync
	t := s.st.Peek()
	if t.pvBusy || t.nothing() {
		return
	}
	job := s.f.form().job(t.selID)
	if job.LocalDir == "" || job.Remote.Bucket == "" {
		s.st.Update(func(t *syncTool) { t.clearPreview(); t.pvErr = locales.SyncChooseFirst() })
		s.pv.Set(nil)
		return
	}
	sig := jobSig(job)
	s.st.Update(func(t *syncTool) {
		t.clearPreview()
		t.pvReq, t.pvBusy = syncPvKey{n: t.pvReq.n + 1, job: sig}, true
	})
	s.pv.Set(nil)
}

// shownActions is the previewed actions the filter lets through.
func shownActions(pv *core.SyncPreview, filter int) []core.SyncAction {
	if pv == nil {
		return nil
	}
	var out []core.SyncAction
	for _, act := range pv.Actions {
		ok := false
		switch filter {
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
			out = append(out, act)
		}
	}
	return out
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
	if s.st.Peek().running {
		return
	}
	p := s.pv.Peek()
	if p == nil {
		return
	}
	pv := *p
	st := s.st // the preview, and the store it is in, that this run is accepted from
	if pv.Uploads+pv.Downloads+pv.Deletes == 0 {
		a.toast(locales.SyncNothingToDo())
		return
	}
	if pv.Deletes == 0 {
		a.runSyncFrom(pv, st, p)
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
	a.askConfirm(confirmState{
		title: locales.SyncRunTitle(), rows: rows, message: msg,
		action: locales.SyncRun(), danger: true, dangerRows: []string{rowDeletes},
		run: func() { a.runSyncFrom(pv, st, p) },
	})
}

// runSyncFrom starts the plan pv, which was accepted from the preview shown in
// the tool's store st: once the run is queued only that preview is dropped.
func (a *app) runSyncFrom(pv core.SyncPreview, st *formStore[syncTool], shown *core.SyncPreview) {
	if st != nil {
		if st.Peek().running {
			return
		}
		st.Update(func(t *syncTool) { t.running = true })
	}
	a.bg(func() func() {
		gid, err := a.svc.RunSync(pv)
		return func() {
			if st != nil {
				st.Update(func(t *syncTool) { t.running = false })
			}
			if err != nil {
				a.toast(locales.SyncStartFailed(humanError(err)))
				return
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.syncClearAccepted(st, shown)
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
	st := s.st
	// The view is going: a folder choice it asked for answers nobody, whether or
	// not the unsaved draft stays for the next visit.
	ui.OnCleanup(func() { s.viewGen++ })

	// The bucket names of the form's account, asked for while the view is
	// mounted and the form needs them.
	names := func(t *syncTool, acct string) []string {
		if acct == a.accountIDSig.Get() {
			if bs := a.bucketsSig.Get(); len(bs) > 0 {
				out := make([]string, len(bs))
				for i, b := range bs {
					out[i] = b.Name
				}
				return out
			}
		}
		return t.buckets[acct]
	}
	bread := viewAsync(a, 30*time.Second, func() syncBKey {
		acct := s.f.acct.Get()
		t := st.Get()
		if acct == "" || t.bErr[acct] != "" || len(names(&t, acct)) > 0 {
			return syncBKey{retry: t.bRetry}
		}
		return syncBKey{acct: acct, retry: t.bRetry}
	}, func(ctx context.Context, k syncBKey) (syncBAnswer, error) {
		if k.acct == "" {
			return syncBAnswer{}, nil
		}
		bs, err := a.svc.Buckets(ctx, k.acct)
		out := syncBAnswer{acct: k.acct, names: []string{}}
		for _, b := range bs {
			out.names = append(out.names, b.Name)
		}
		return out, err
	})
	onAnswer(bread, func(ans syncBAnswer, err error) {
		if ans.acct == "" {
			return
		}
		st.Update(func(t *syncTool) {
			if err != nil {
				// Not remembered as "no buckets": the form says why and Retry asks again.
				t.bErr[ans.acct] = humanError(err)
				return
			}
			t.buckets[ans.acct] = ans.names
		})
	})

	// The preview of the job as the user asked for it.
	pvKey := st.Select(func(t *syncTool) syncPvKey { return t.pvReq })
	pread := viewAsync(a, 10*time.Minute, pvKey.Get, func(ctx context.Context, k syncPvKey) (syncPvAnswer, error) {
		if k.n == 0 {
			return syncPvAnswer{}, nil
		}
		var job core.SyncJob
		if err := json.Unmarshal([]byte(k.job), &job); err != nil {
			return syncPvAnswer{}, err
		}
		pv, err := a.svc.PreviewSync(ctx, job)
		return syncPvAnswer{job: k.job, pv: &pv}, err
	})
	onAnswer(pread, func(ans syncPvAnswer, err error) {
		switch {
		case err != nil:
			st.Update(func(t *syncTool) { t.pvBusy, t.pvErr = false, humanError(err) })
		case ans.pv != nil:
			st.Update(func(t *syncTool) { t.pvBusy, t.pvFor = false, ans.job })
			s.filter.Set(0)
			s.pv.Set(ans.pv)
		}
	})

	empty := st.Select(func(t *syncTool) bool { return t.nothing() && len(t.jobs) == 0 })
	ui.Show(empty, func() {
		// No list and no editor: one empty state over the whole body.
		emptyAction("refresh-ccw", locales.SyncEmpty(), locales.SyncEmptySub(), locales.SyncNewJob(), func() { a.syncGuard(a.syncNew) })
	}, func() {
		ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
			a.syncList()
			a.syncEditor(names)
		})
	})
}

// syncRowText is what a row of the list says.
type syncRowText struct{ icon, name, line string }

func (a *app) syncList() {
	s := &a.tl.sync
	st := s.st
	nothing := st.Select(func(t *syncTool) bool { return t.nothing() })
	selID := st.Select(func(t *syncTool) string { return t.selID })
	chosen := ui.NewSelector(selID)
	hasDraft := st.Select(func(t *syncTool) bool { return t.hasDraft })
	toolPane("sync-pane", 300, func() {
		paneBar("sync-bar", func() {
			paneCreate(locales.SyncNew(), locales.SyncNewTip()).OnClick(func() {
				a.syncGuard(a.syncNew)
			})
			ui.Spacer()
			paneIcon("trash-2", locales.CommonDelete(), locales.SyncDeleteJobTip(), false).
				Disabled(nothing).
				OnClick(a.syncAskDelete)
		})
		toolListScroll(func() {
			keyedRows(func() []core.SyncJob { return st.Get().jobs }, func(j core.SyncJob) string { return j.ID }, func(first core.SyncJob, job func() core.SyncJob) {
				id := first.ID
				text := ui.NewMemo(func() syncRowText {
					j := job()
					if chosen.Is(id) {
						d := s.f.read().job(id) // the list follows the edits
						d.Name = cmp.Or(d.Name, j.Name)
						j = d
					}
					return jobRowText(j)
				})
				a.syncRow("job:"+id, func() bool { return chosen.Is(id) }, text, func() {
					if st.Peek().selID != id {
						a.syncGuard(func() { a.syncSelect(id) })
					}
				})
			})
			ui.Show(hasDraft, func() {
				text := ui.NewMemo(func() syncRowText { return jobRowText(s.f.read().job("")) })
				a.syncRow("job:new", func() bool { return true }, text, func() {})
			})
		})
	})
}

func jobRowText(j core.SyncJob) syncRowText {
	r := syncRowText{icon: "arrow-up", name: j.Name}
	if j.Direction == "download" {
		r.icon = "arrow-down"
	}
	if r.name == "" {
		r.name = locales.SyncNewJob()
	}
	r.line = filepath.Base(j.LocalDir) + " ↔ " + remoteText(j.Remote)
	if j.LocalDir == "" {
		r.line = remoteText(j.Remote)
	}
	return r
}

func (a *app) syncRow(key string, on func() bool, text *ui.Memo[syncRowText], click func()) {
	icon := ui.NewMemo(func() string { return text.Get().icon })
	row := toolListRow(key, on)
	row.Children(func() {
		ui.DynamicOn(icon.Get, func(name string) {
			ui.Icon(icons.Get(name)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted),
				style.When(on, style.TextColor(style.Palette.Text)), style.NoShrink(true))
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(func() string { return text.Get().name }).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text), style.SingleLine(true))
			line := func() string { return text.Get().line }
			tipIfCut(ui.Text(line).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)), line)
		})
	})
	row.OnClick(click)
}

func (a *app) syncEditor(names func(*syncTool, string) []string) {
	st := a.tl.sync.st
	nothing := st.Select(func(t *syncTool) bool { return t.nothing() })
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Show(nothing, func() {
			emptyBlock("refresh-ccw", locales.SyncNoneSelected(), "", 0)
		}, func() {
			paneScroll(func() {
				ui.Column().Style(style.MaxWidth(880), style.Padding(20, 24, 24, 24), style.Gap(16)).Children(func() {
					a.syncFields(names)
					a.syncActions()
					a.syncPreviewPane()
				})
			})
		})
	})
}

func (a *app) syncFields(names func(*syncTool, string) []string) {
	s := &a.tl.sync
	st, f := s.st, s.f
	edit := a.syncOnFormEdit
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("sn", func() {
			formField(locales.CommonName(), "", func() {
				inputBox(f.name, locales.SyncJobName(), locales.SyncNamePh(), inputOpts{}).OnChange(edit)
			})
		})
		ui.Box().Key("sd").Style(style.NoShrink(true)).Children(func() {
			formFieldHelp(locales.SyncDirection(), locales.SyncDirectionHelp(), "", func() {
				segmented(f.up, locales.SyncDirection(), locales.SyncUpload, locales.SyncDownload).OnChange(edit)
			})
		})
	})
	formField(locales.SyncLocalFolder(), "", func() {
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				inputBox(f.dir, locales.SyncLocalFolder(), locales.SyncFolderPath(), inputOpts{mono: true}).OnChange(edit)
			})
			secondaryButton(locales.CommonChoose(), false).OnClick(a.syncChoose)
		})
	})
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("sa", func() {
			formField(locales.CommonAccount(), "", func() {
				selectBoxDetailFn(locales.SyncAccountLabel(), f.acct, func() []choiceDetail {
					var opts []choiceDetail
					for _, ac := range a.accountsSig.Get() {
						opts = append(opts, choiceDetail{Value: ac.ID, Label: ac.Name})
					}
					return opts
				}, "", 0).OnChange(func() {
					f.bucket.Set("")
					edit()
				})
			})
		})
		cell("sb", func() {
			bucketErr := st.Select(func(t *syncTool) string {
				acct := f.acct.Get()
				if e := t.bErr[acct]; e != "" && len(names(t, acct)) == 0 {
					return locales.SyncBucketsFailed(e)
				}
				return ""
			})
			// The box for the bucket is a choice among the names, or a field to
			// type it in while there are none: a structural choice.
			type bucketKey struct {
				acct, names string
				hasErr      bool
			}
			key := ui.NewMemo(func() bucketKey {
				t := st.Get()
				acct := f.acct.Get()
				return bucketKey{acct: acct, names: strings.Join(names(&t, acct), "\x00"), hasErr: t.bErr[acct] != ""}
			})
			formField(locales.CommonBucket(), bucketErr.Get, func() {
				ui.DynamicOn(key.Get, func(bk bucketKey) {
					if bk.names == "" {
						inputBox(f.bucket, locales.SyncBucketLabel(), locales.SyncBucketName(), inputOpts{mono: true}).OnChange(edit)
						if bk.hasErr {
							ghostButton(icons.Get("rotate-cw"), locales.CommonRetry, locales.CommonRetry, false).OnClick(a.syncRetryBuckets)
						}
						return
					}
					selectBox(locales.SyncBucketLabel(), f.bucket, plainChoices(strings.Split(bk.names, "\x00"), f.bucket.Peek()), 0).OnChange(edit)
				})
			})
		})
		cell("sp", func() {
			formField(locales.CommonPrefix(), "", func() {
				inputBox(f.prefix, locales.SyncPrefixLabel(), locales.SyncPrefixPh(), inputOpts{mono: true}).OnChange(edit)
			})
		})
	})
	ui.Row().Style(style.Gap(12), style.Align(style.Start)).Children(func() {
		cell("sm", func() {
			ui.Column().Style(style.Gap(6)).Children(func() {
				formFieldHelp(locales.SyncMode(), locales.SyncModeHelp(trashName()), "", func() {
					selectBox(locales.SyncModeLabel(), f.mode, syncModeChoices(), 0).OnChange(edit)
				})
				ui.Show(func() bool { return f.mode.Get() == "mirror" }, func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Start)).Children(func() {
						ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.NoShrink(true), style.Margin(1, 0, 1, 0))
						ui.Text(locales.SyncMirrorWarning()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
					})
				})
			})
		})
		cell("sc", func() {
			formFieldHelp(locales.SyncCompare(), locales.SyncCompareHelp(), "", func() {
				selectBox(locales.SyncCompareLabel(), f.compare, syncCompareChoices(), 0).OnChange(edit)
			})
		})
	})
	formFieldHelp(locales.SyncExcludes(), locales.SyncExcludesHelp(), "", func() {
		textAreaBox(f.excludes, locales.SyncExcludes(), locales.SyncExcludesPh(), 72, inputOpts{mono: true}).OnChange(edit)
	})
}

func (a *app) syncActions() {
	s := &a.tl.sync
	st, f := s.st, s.f
	dirty := ui.NewMemo(func() bool { t := st.Get(); return t.dirty(f.read()) })
	saving := st.Select(func(t *syncTool) bool { return t.saving })
	busy := st.Select(func(t *syncTool) bool { return t.pvBusy })
	running := st.Select(func(t *syncTool) bool { return t.running })
	errText := st.Select(func(t *syncTool) string { return t.err })
	hasPV := ui.NewMemo(func() bool { return s.pv.Get() != nil })
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		secondaryButton(locales.CommonSave(), false).
			Disabled(func() bool { return saving.Get() || !dirty.Get() }).
			OnClick(func() { a.syncSave() })
		secondaryButton(locales.SyncPreview(), false).
			Disabled(busy).
			OnClick(a.syncPreview)
		helpIcon(locales.SyncPreviewHelp())
		ui.Show(busy, func() {
			ui.Spinner().Style(style.Width(14), style.Height(14))
			mutedText(locales.SyncComparing())
		})
		ui.Show(func() bool { return errText.Get() != "" }, func() {
			ui.Row().Style(style.Shrink(1), style.MinWidth(0)).Children(func() {
				boundResultLine("circle-alert", style.Palette.Danger, errText.Get)
			})
		})
		ui.Spacer()
		primaryButton(locales.SyncRun(), false).
			Disabled(func() bool { return !hasPV.Get() || busy.Get() || running.Get() }).
			OnClick(a.syncAskRun)
	})
}

func (a *app) syncPreviewPane() {
	s := &a.tl.sync
	st := s.st
	pvErr := st.Select(func(t *syncTool) string { return t.pvErr })
	ui.Show(func() bool { return pvErr.Get() != "" }, func() {
		boundResultLine("circle-alert", style.Palette.Danger, pvErr.Get)
	})
	hasPV := ui.NewMemo(func() bool { return s.pv.Get() != nil })
	all := ui.NewMemoFunc(func() []core.SyncAction {
		if pv := s.pv.Get(); pv != nil {
			return pv.Actions
		}
		return nil
	}, sameSlice)
	shown := ui.NewMemoFunc(func() []core.SyncAction { return shownActions(s.pv.Get(), s.filter.Get()) }, slices.Equal)
	ui.Show(hasPV, func() {
		hairline()
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(s.pv.Get, func(pv *core.SyncPreview) {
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
			segmented(s.filter, locales.SyncFilter(), locales.SyncFilterAll, locales.SyncFilterChanges, locales.SyncFilterDeletes, locales.SyncFilterSkipped)
		})
		kind := ui.NewMemo(func() int {
			switch {
			case len(all.Get()) == 0:
				return 0
			case len(shown.Get()) == 0:
				return 1
			}
			return 2
		})
		ui.DynamicOn(kind.Get, func(kind int) {
			switch kind {
			case 0:
				emptyBlock("circle-check", locales.SyncNothing(), "", 120)
			case 1:
				emptyBlock("list-filter", locales.SyncNoActionsFilter(), "", 120)
			default:
				ui.Column().Style(style.Height(300), style.NoShrink(true)).Children(func() {
					toolTable(shown.Get, func(act core.SyncAction) string { return act.Op + ":" + act.Path }, syncColumns(), func(act core.SyncAction, col int) {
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
					}, nil).Label(locales.SyncActionsLabel())
				})
			}
		})
	})
}

// syncDiscardDialog asks what to do with unsaved edits before the editor
// moves to another job, a new draft, or out of the tool.
func (a *app) syncDiscardDialog() {
	s := &a.tl.sync
	name := s.discardName()
	saving := ui.NewMemo(func() bool { return s.st != nil && s.st.Get().saving })
	// close shuts the dialog and hands back what was to follow.
	closeIt := func() func() {
		then := s.dsc.then
		s.dsc.then = nil
		a.syncDiscOpenSig.Set(false)
		return then
	}
	dialog(a.syncDiscOpenSig, func() string { return locales.SyncDiscardTitle(name.Get()) }, nil, func() {
		buttonRow(func() {
			secondaryButton(locales.CommonCancel(), false).OnClick(func() { closeIt() })
			ghostDanger(locales.SyncDiscard(), locales.SyncDiscardTip(), false).OnClick(func() {
				if then := closeIt(); then != nil {
					then()
				}
			})
			primaryButton(locales.CommonSave(), false).
				Disabled(saving).
				OnClick(func() { a.syncSave(closeIt()) })
		})
	})
}

var _ = strconv.Itoa
