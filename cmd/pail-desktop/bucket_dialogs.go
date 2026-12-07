package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// bucketDialogs draws the bucket dialogs.
func (a *app) bucketDialogs() {
	a.newBucketDialog()
	a.deleteBucketDialog()
	a.emptyBucketDialog()
	a.bucketSettingsDialog()
}

// ---- create ------------------------------------------------------------------------------

type newBucketForm struct {
	openFlag
	form *ui.Store[newBucketState]
}

// newBucketState is one opening of the create dialog: the account it opened
// on, which a submit checks is still the selected one.
type newBucketState struct {
	id       int
	acct     string
	endpoint string
	name     string
	region   string
	lock     bool
	err      string
	busy     bool
}

func (d *newBucketForm) st() *ui.Store[newBucketState] {
	if d.form == nil {
		d.form = ui.NewStore(newBucketState{})
	}
	return d.form
}

var commonRegions = []string{
	"us-east-1", "us-east-2", "us-west-1", "us-west-2", "ca-central-1",
	"eu-west-1", "eu-west-2", "eu-west-3", "eu-central-1", "eu-north-1",
	"ap-south-1", "ap-southeast-1", "ap-southeast-2", "ap-northeast-1", "ap-northeast-2", "sa-east-1",
}

var bucketIPv4 = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)

// bucketNameError checks the general-purpose bucket naming rules the service
// enforces, so the dialog can say what is wrong while the name is typed. "" is
// a valid name.
func bucketNameError(name string) string {
	alnum := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }
	switch {
	case name == "":
		return locales.BucketDialogsNameEnter()
	case len(name) < 3 || len(name) > 63:
		return locales.BucketDialogsNameLength()
	case !alnum(name[0]) || !alnum(name[len(name)-1]):
		return locales.BucketDialogsNameEdges()
	case strings.Contains(name, ".."):
		return locales.BucketDialogsNamePeriods()
	case bucketIPv4.MatchString(name):
		return locales.BucketDialogsNameIpLike()
	case strings.HasPrefix(name, "xn--"):
		return locales.BucketDialogsNameXn()
	case strings.HasSuffix(name, "-s3alias"), strings.HasSuffix(name, "--ol-s3"):
		return locales.BucketDialogsNameSuffix()
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; !alnum(c) && c != '.' && c != '-' {
			return locales.BucketDialogsNameChars()
		}
	}
	return ""
}

// bucketTarget is the bucket a dialog was opened for, copied when it opened:
// the account, the service it reaches, the bucket, and what to say about them.
// Everything the dialog does afterwards, and says, comes from this copy and
// never from what is selected now, so that choosing another account while the
// dialog is open cannot send its action to the same bucket name there.
type bucketTarget struct {
	acct, endpoint string
	bucket         string
	account        core.Account // as it was when the dialog opened (name and service for the notice)
	region         string
}

// targetOf copies the current account's bucket for a dialog. Account has
// slices, so a target is compared through its identity (key).
func (a *app) targetOf(bucket string) bucketTarget {
	ac := a.account()
	return bucketTarget{acct: ac.ID, endpoint: ac.Endpoint, bucket: bucket, account: ac, region: a.bucketRegion(bucket)}
}

// key is what makes two targets the same (comparable: reads are keyed by it).
func (t bucketTarget) key() bucketKey {
	return bucketKey{acct: t.acct, endpoint: t.endpoint, bucket: t.bucket}
}

// bucketKey is a target's identity.
type bucketKey struct{ acct, endpoint, bucket string }

// live reports whether the current account is still the one the target was
// taken from: the same account, reaching the same service.
func (a *app) live(t bucketTarget) bool {
	ac := a.account()
	return t.acct != "" && ac.ID == t.acct && ac.Endpoint == t.endpoint
}

// watchTarget closes a dialog when the account it was opened on goes: the
// selected account, or its service, no longer the target's.
func (a *app) watchTarget(o *openFlag, target func() bucketTarget) {
	ui.Watch(func() string {
		a.accountIDSig.Get()
		a.accountsSig.Get()
		return a.account().ID + "|" + a.account().Endpoint
	}, func(string, string) {
		if o.open && !a.live(target()) {
			o.setOpen(false)
		}
	})
}

// remoteNoticeFor is remote.go's remoteNotice for a target: the account and
// the service it names are the ones the dialog was opened on.
func remoteNoticeFor(t bucketTarget, msg string) {
	ac := t.account
	ui.Column().Style(
		s.Gap(8), s.Padding(10, 12), s.Radius(RadiusControl),
		s.Background(s.Palette.Danger.Alpha(0.10)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.35)),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
			ui.Icon(icons.Get("cloud")).Style(s.FontSize(14), s.TextColor(s.Palette.Danger), s.NoShrink(true), s.Margin(2, 0, 0, 0))
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(locales.RemoteHeading()).Style(s.FontSize(sizeBody), s.FontWeight(600), s.TextColor(s.Palette.Text))
				ui.Text(msg).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text))
			})
		})
		ui.Column().Style(s.Gap(6), s.Padding(0, 0, 0, 22)).Children(func() {
			fieldRow(locales.CommonAccount(), ac.Name, false)
			fieldRow(locales.RemoteService(), serviceLabel(ac, t.region), false)
		})
	})
}

// errorLines shows the error of a form while it has one, its text bound.
func errorLines(errMsg *ui.Memo[string]) {
	ui.Show(func() bool { return errMsg.Get() != "" }, func() {
		resultLineBound("circle-alert", s.Palette.Danger, errMsg.Get)
	})
}

func (a *app) openNewBucket() {
	if !a.hasAccount() {
		return
	}
	// The account's own region, else (AWS profile or default chain) the one
	// its client resolved from the profile or environment.
	region := a.svc.AccountRegion(a.accountID)
	if region == "" {
		region = "us-east-1"
	}
	a.mg.nb.st().Set(newBucketState{id: nextFormID(), acct: a.accountID, endpoint: a.account().Endpoint, region: region})
	a.mg.nb.setOpen(true)
}

func (a *app) createBucket() {
	st := a.mg.nb.st()
	f := st.Peek()
	name := strings.TrimSpace(f.name)
	if f.busy || bucketNameError(name) != "" {
		return
	}
	if !a.liveAccount(f.acct, f.endpoint) { // the account the dialog opened on is gone
		a.mg.nb.setOpen(false)
		return
	}
	region, lock, acct, id := strings.TrimSpace(f.region), f.lock, f.acct, f.id
	st.Update(func(f *newBucketState) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		err := a.svc.CreateBucket(ctx, acct, name, region, lock)
		var bs []core.Bucket
		var berr error
		if err == nil {
			bs, berr = a.svc.Buckets(ctx, acct)
		}
		return func() {
			current := a.mg.nb.open && st.Peek().id == id && acct == a.accountID
			if st.Peek().id == id {
				st.Update(func(f *newBucketState) { f.busy = false })
			}
			if err != nil {
				if current {
					msg := humanError(err)
					st.Update(func(f *newBucketState) { f.err = msg })
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if current {
				a.mg.nb.setOpen(false)
			}
			a.toast(locales.BucketDialogsCreated(name))
			if acct != a.accountID {
				return
			}
			if berr == nil {
				a.buckets = bs
				a.notifyNav()
			} else {
				a.loadBuckets(false)
			}
			if current {
				a.openBucket(name)
			}
		}
	})
}

// liveAccount reports whether the selected account is the one with this id,
// reaching this service.
func (a *app) liveAccount(acct, endpoint string) bool {
	ac := a.account()
	return acct != "" && ac.ID == acct && ac.Endpoint == endpoint
}

func (a *app) newBucketDialog() {
	d := &a.mg.nb
	st := d.st()
	openSig := d.sig()
	ui.Watch(openSig.Get, func(on, _ bool) { d.open = on })
	invalid := st.Select(func(f *newBucketState) bool { return bucketNameError(strings.TrimSpace(f.name)) != "" || f.busy })
	errMsg := st.Select(func(f *newBucketState) string { return f.err })
	dialogW(openSig, func() string {
		return locales.BucketDialogsNewTitle()
	}, 480, func() {
		nameSig := storeSig(st, func(f *newBucketState) *string { return &f.name })
		regionSig := storeSig(st, func(f *newBucketState) *string { return &f.region })
		lockSig := storeSig(st, func(f *newBucketState) *bool { return &f.lock })
		nameErr := func() string {
			if n := strings.TrimSpace(nameSig.Get()); n != "" {
				return bucketNameError(n)
			}
			return ""
		}
		formField(locales.CommonName(), nameErr, func() {
			in := inputBox(nameSig, locales.BucketDialogsNameInput(), "my-bucket", inputOpts{
				focus:     true,
				mono:      true,
				invalidFn: func() bool { return nameErr() != "" },
			})
			in.OnChange(storeSet(st, nameSig, func(f *newBucketState) *string { return &f.name }, func(f *newBucketState) { f.err = "" }))
			in.OnSubmit(func() {
				a.createBucket()
			})
			ui.Show(func() bool { return nameErr() == "" }, func() {
				// A name rule line, not a "?": a focusable icon before this auto-focused input would take the focus back.
				mutedText(func() string {
					return locales.BucketDialogsNameHint()
				})
			})
		})
		formFieldHelp(locales.CommonRegion(), locales.BucketDialogsRegionHelp(), "", func() {
			if a.account().Provider == core.ProviderAWS {
				// A region outside the list stays, at the top.
				region := st.Peek().region
				opts := plainChoices(commonRegions, "")
				if region != "" && !slices.Contains(commonRegions, region) {
					opts = append([]choice{{region, region}}, opts...)
				}
				selectBox(locales.CommonRegion(), regionSig, opts, 0).OnChange(
					storeSet(st, regionSig, func(f *newBucketState) *string { return &f.region }, nil))
				return
			}
			inputBox(regionSig, locales.CommonRegion(), "us-east-1", inputOpts{}).OnChange(
				storeSet(st, regionSig, func(f *newBucketState) *string { return &f.region }, nil))
		})
		switchRowHelp(locales.BucketDialogsObjectLock(), locales.BucketDialogsObjectLockHelp(), lockSig).OnChange(
			storeSet(st, lockSig, func(f *newBucketState) *bool { return &f.lock }, nil))
	}, func() {
		ui.Column().Style(s.Gap(8)).KeepFocus().Children(func() {
			errorLines(errMsg)
			confirmButtons(primaryButton, locales.CommonCreate(), invalid.Get, func() {
				d.setOpen(false)
			}, a.createBucket)
		})
	})
}

// ---- delete ------------------------------------------------------------------------------

type deleteBucketForm struct {
	openFlag
	form *ui.Store[deleteBucketState]
}

// deleteBucketState is one opening of the delete dialog.
type deleteBucketState struct {
	id       int
	target   bucketTarget
	typed    string
	err      string
	notEmpty bool
	busy     bool
}

func (d *deleteBucketForm) st() *ui.Store[deleteBucketState] {
	if d.form == nil {
		d.form = ui.NewStore(deleteBucketState{})
	}
	return d.form
}

func (a *app) openDeleteBucket(name string) {
	a.mg.db.st().Set(deleteBucketState{id: nextFormID(), target: a.targetOf(name)})
	a.mg.db.setOpen(true)
}

func isBucketNotEmpty(err error) bool {
	var oe *core.OpError
	return errors.As(err, &oe) && oe.Code == "BucketNotEmpty"
}

func (a *app) deleteBucket() {
	st := a.mg.db.st()
	f := st.Peek()
	t := f.target
	if f.busy || f.typed != t.bucket {
		return
	}
	if !a.live(t) { // another account is selected than the one the dialog opened on
		a.mg.db.setOpen(false)
		return
	}
	id := f.id
	st.Update(func(f *deleteBucketState) { f.busy, f.err, f.notEmpty = true, "", false })
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		err := a.svc.DeleteBucket(ctx, t.acct, t.bucket)
		return func() {
			mine := st.Peek().id == id
			if mine {
				st.Update(func(f *deleteBucketState) { f.busy = false })
			}
			if err != nil {
				if mine {
					msg, notEmpty := humanError(err), isBucketNotEmpty(err)
					st.Update(func(f *deleteBucketState) { f.err, f.notEmpty = msg, notEmpty })
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if mine {
				a.mg.db.setOpen(false)
			}
			a.invalidateVersioning(t.acct, t.bucket)
			a.toast(locales.BucketDialogsDeleted(t.bucket))
			if t.acct != a.accountID {
				return
			}
			if a.scope.Bucket == t.bucket {
				a.scope = Scope{AccountID: t.acct}
				a.navSel, a.tool = "", ""
				a.notifyNav()
				a.clearListing()
			}
			a.loadBuckets(true)
		}
	})
}

func (a *app) deleteBucketDialog() {
	d := &a.mg.db
	st := d.st()
	openSig := d.sig()
	ui.Watch(openSig.Get, func(on, _ bool) { d.open = on })
	a.watchTarget(&d.openFlag, func() bucketTarget { return st.Peek().target })
	mismatch := st.Select(func(f *deleteBucketState) bool { return f.typed != f.target.bucket || f.busy })
	errMsg := st.Select(func(f *deleteBucketState) string { return f.err })
	notEmpty := st.Select(func(f *deleteBucketState) bool { return f.notEmpty && f.err != "" })
	dialogW(openSig, func() string {
		return locales.BucketDialogsDeleteTitle()
	}, 440, func() {
		t := st.Peek().target // what the dialog says, all of it, is about this one bucket
		typedSig := storeSig(st, func(f *deleteBucketState) *string { return &f.typed })
		remoteNoticeFor(t, locales.BucketDialogsDeleteWarning(t.bucket))
		fieldRow(locales.CommonBucket(), t.bucket, true)
		formField(locales.BucketDialogsTypeName(), "", func() {
			in := inputBox(typedSig, locales.BucketDialogsNameInput(), t.bucket, inputOpts{focus: true, mono: true})
			in.OnChange(storeSet(st, typedSig, func(f *deleteBucketState) *string { return &f.typed }, func(f *deleteBucketState) { f.err, f.notEmpty = "", false }))
			in.OnSubmit(func() {
				a.deleteBucket()
			})
		})
		ui.Show(func() bool { return errMsg.Get() != "" }, func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				resultLineBound("circle-alert", s.Palette.Danger, errMsg.Get)
				ui.Show(notEmpty, func() {
					ghostButton(nil, locales.BucketDialogsEmptyButton(), locales.BucketDialogsEmptyFirst(), false).Style(s.AlignSelf(s.Start)).OnClick(func() {
						name := st.Peek().target.bucket
						d.setOpen(false)
						a.openEmptyBucket(name)
					})
				})
			})
		})
	}, func() {
		ui.Column().KeepFocus().Children(func() {
			confirmButtons(dangerButton, locales.BucketDialogsDeleteButton(), mismatch.Get, func() {
				d.setOpen(false)
			}, a.deleteBucket)
		})
	})
}

// ---- empty -------------------------------------------------------------------------------

type emptyBucketForm struct {
	openFlag
	form *ui.Store[emptyBucketState]
}

// emptyBucketState is one opening of the empty dialog.
type emptyBucketState struct {
	id        int
	target    bucketTarget
	est       core.Estimate
	state     int // delCounting, delReady, delFailed
	versioned bool
	all       bool
	err       string
	busy      bool
}

func (d *emptyBucketForm) st() *ui.Store[emptyBucketState] {
	if d.form == nil {
		d.form = ui.NewStore(emptyBucketState{})
	}
	return d.form
}

// emptyRead is what the dialog's read lands: the count of what the bucket
// holds and whether it is versioned, for the form it was started for.
type emptyRead struct {
	id        int
	key       bucketKey
	est       core.Estimate
	versioned bool
	err       error
}

// openEmptyBucket opens the dialog; the open dialog counts what is in the
// bucket (emptyBucketDialog), and that read ends with the dialog.
func (a *app) openEmptyBucket(name string) {
	a.mg.eb.st().Set(emptyBucketState{id: nextFormID(), target: a.targetOf(name), state: delCounting})
	a.mg.eb.setOpen(true)
	a.ensureVersioning(a.accountID, name) // the toolbar and the other dialogs share this answer
}

func (f emptyBucketState) summary() string {
	switch f.state {
	case delCounting:
		return locales.BucketDialogsCounting()
	case delFailed:
		return locales.BucketDialogsCountFailed()
	}
	n := locales.CommonObjects(f.est.Objects)
	if f.est.Truncated {
		n = locales.BucketDialogsAtLeast(n)
	}
	return n + " · " + humanBytes(f.est.Bytes)
}

func (a *app) emptyBucket() {
	st := a.mg.eb.st()
	f := st.Peek()
	t := f.target
	if f.busy || f.state == delCounting {
		return
	}
	if !a.live(t) { // another account is selected than the one the dialog opened on
		a.mg.eb.setOpen(false)
		return
	}
	all, id := f.all && f.versioned, f.id
	st.Update(func(f *emptyBucketState) { f.busy = true })
	a.bg(func() func() {
		taskID, err := a.svc.EmptyBucket(t.acct, t.bucket, all)
		return func() {
			mine := st.Peek().id == id // not another bucket's dialog opened meanwhile
			if mine {
				st.Update(func(f *emptyBucketState) { f.busy = false })
			}
			if err != nil {
				if mine {
					msg := humanError(err)
					st.Update(func(f *emptyBucketState) { f.err = msg })
				} else {
					a.toast(locales.BucketDialogsEmptyFailed(t.bucket, humanError(err)))
				}
				return
			}
			if mine {
				a.mg.eb.setOpen(false)
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(taskID, func(task Task) {
				sum := a.bulkSummary(task)
				switch {
				case task.Status == core.StatusCanceled:
					a.toast(locales.BucketDialogsEmptyCanceled(t.bucket))
				case sum.failed > 0 || task.Status == core.StatusFailed:
					msg := sum.firstErr
					if msg == "" {
						msg = task.Err
					}
					a.toast(locales.BucketDialogsEmptyFailed(t.bucket, msg))
				default:
					a.toast(locales.BucketDialogsEmptied(t.bucket))
				}
				if t.acct == a.accountID && a.scope.Bucket == t.bucket {
					a.reload()
				}
			})
		}
	})
}

// countEmpty is the read of the empty dialog: the number of objects and bytes
// the bucket holds, and whether it keeps versions (which decides whether the
// dialog offers to remove them too).
func (a *app) countEmpty(ctx context.Context, k emptyKey) (*emptyRead, error) {
	out := &emptyRead{id: k.id, key: k.target}
	sel := core.Selection{Location: Scope{AccountID: k.target.acct, Bucket: k.target.bucket}, All: true}
	out.est, out.err = a.svc.Estimate(ctx, sel)
	if out.err == nil {
		if js, err := a.svc.GetBucketConfig(ctx, k.target.acct, k.target.bucket, core.ConfigVersioning); err == nil {
			st := parseVersioning(js)
			out.versioned = st == "Enabled" || st == "Suspended"
		}
	}
	return out, nil
}

// emptyKey is what the count is for: this opening of the dialog, this bucket.
type emptyKey struct {
	id     int
	target bucketKey
}

func (a *app) emptyBucketDialog() {
	d := &a.mg.eb
	st := d.st()
	openSig := d.sig()
	ui.Watch(openSig.Get, func(on, _ bool) { d.open = on })
	a.watchTarget(&d.openFlag, func() bucketTarget { return st.Peek().target })
	view := st.SelectFunc(func(f *emptyBucketState) emptyBucketState {
		return emptyBucketState{state: f.state, est: f.est}
	}, func(x, y emptyBucketState) bool { return x.state == y.state && x.est == y.est })
	errMsg := st.Select(func(f *emptyBucketState) string { return f.err })
	versioned := st.Select(func(f *emptyBucketState) bool { return f.versioned })
	off := st.Select(func(f *emptyBucketState) bool { return f.state == delCounting || f.busy })
	dialogW(openSig, func() string {
		return locales.BucketDialogsEmptyTitle()
	}, 440, func() {
		key := st.Select(func(f *emptyBucketState) emptyKey { return emptyKey{f.id, f.target.key()} })
		read := viewAsync(a, 2*time.Minute, key.Get, a.countEmpty)
		ui.Watch(func() *emptyRead {
			v, _ := read.value()
			return v
		}, func(r, _ *emptyRead) {
			if r == nil {
				return
			}
			cur := st.Peek()
			if r.id != cur.id || r.key != cur.target.key() {
				return
			}
			st.Update(func(f *emptyBucketState) {
				if r.err != nil {
					f.state, f.err = delFailed, humanError(r.err)
					return
				}
				f.est, f.state, f.versioned = r.est, delReady, r.versioned
			})
		})
		allSig := storeSig(st, func(f *emptyBucketState) *bool { return &f.all })
		t := st.Peek().target
		remoteNoticeFor(t, locales.BucketDialogsEmptyWarning(t.bucket))
		ui.Dynamic(func() {
			v := view.Get()
			ui.Column().Style(s.Gap(8)).Children(func() {
				fieldRow(locales.CommonBucket(), t.bucket, true)
				countLine(v.state == delCounting, v.summary())
			})
		})
		ui.Show(versioned, func() {
			checkboxRowHelp(allSig, locales.BucketDialogsAllVersions(), locales.BucketDialogsAllVersionsHelp()).OnChange(
				storeSet(st, allSig, func(f *emptyBucketState) *bool { return &f.all }, nil))
		})
	}, func() {
		errorLines(errMsg)
		confirmButtons(dangerButton, locales.BucketDialogsEmptyAction(), off.Get, func() {
			d.setOpen(false)
		}, a.emptyBucket)
	})
}
