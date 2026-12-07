package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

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
	open    bool
	openSig *ui.Signal[bool]
	gen     int
	name    string
	region  string
	lock    bool
	err     string
	busy    bool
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
	sig := ensureSig(&a.mg.nb.openSig, false)
	a.mg.nb = newBucketForm{open: true, openSig: sig, region: region, gen: a.mg.nb.gen + 1}
	sig.Set(true)
	a.notifyDlg()
}

func (a *app) createBucket() {
	f := &a.mg.nb
	name := strings.TrimSpace(f.name)
	if f.busy || bucketNameError(name) != "" {
		return
	}
	region, lock, acct := strings.TrimSpace(f.region), f.lock, a.accountID
	gen := f.gen
	f.busy, f.err = true, ""
	a.notifyDlg()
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
			f := &a.mg.nb
			current := f.open && f.gen == gen && acct == a.accountID
			if current {
				f.busy = false
			}
			if err != nil {
				if current {
					f.err = humanError(err)
					a.notifyDlg()
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if current {
				f.open = false
				dlgSyncOpen(false, &f.openSig)
			}
			a.notifyDlg()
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

func (a *app) newBucketDialog() {
	f := &a.mg.nb
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, _ bool) { f.open = on })
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.BucketDialogsNewTitle()
	}, 480, func() {
		nameSig := ui.NewSignal(f.name)
		regionSig := ui.NewSignal(f.region)
		lockSig := ui.NewSignal(f.lock)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			nameSig.Set(f.name)
			regionSig.Set(f.region)
			lockSig.Set(f.lock)
		})
		nameErr := func() string {
			a.langRev.Get()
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
			in.OnChange(func() {
				f.name = nameSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.createBucket()
			})
			ui.Show(func() bool { return nameErr() == "" }, func() {
				// A name rule line, not a "?": a focusable icon before this auto-focused input would take the focus back.
				mutedText(func() string {
					a.langRev.Get()
					return locales.BucketDialogsNameHint()
				})
			})
		})
		formFieldHelp(locales.CommonRegion(), locales.BucketDialogsRegionHelp(), "", func() {
			if a.account().Provider == core.ProviderAWS {
				// A region outside the list stays, at the top.
				opts := plainChoices(commonRegions, "")
				if f.region != "" && !slices.Contains(commonRegions, f.region) {
					opts = append([]choice{{f.region, f.region}}, opts...)
				}
				selectBox(locales.CommonRegion(), regionSig, opts, 0).OnChange(func() {
					f.region = regionSig.Peek()
					a.notifyDlg()
				})
				return
			}
			inputBox(regionSig, locales.CommonRegion(), "us-east-1", inputOpts{}).OnChange(func() {
				f.region = regionSig.Peek()
				a.notifyDlg()
			})
		})
		switchRowHelp(locales.BucketDialogsObjectLock(), locales.BucketDialogsObjectLockHelp(), lockSig).OnChange(func() {
			f.lock = lockSig.Peek()
			a.notifyDlg()
		})
	}, func() {
		ui.Column().Style(s.Gap(8)).KeepFocus().Children(func() {
			ui.Show(func() bool {
				a.dlgRev.Get()
				return f.err != ""
			}, func() {
				ui.Dynamic(func() {
					a.dlgRev.Get()
					a.langRev.Get()
					if f.err != "" {
						errorLine(f.err)
					}
				})
			})
			ui.DynamicOn(a.langRev.Get, func(_ uint64) {
				confirmButtons(primaryButton, locales.CommonCreate(), func() bool {
					a.dlgRev.Get()
					return bucketNameError(strings.TrimSpace(f.name)) != "" || f.busy
				}, func() {
					f.open = false
					openSig.Set(false)
					a.notifyDlg()
				}, a.createBucket)
			})
		})
	})
}

// ---- delete ------------------------------------------------------------------------------

type deleteBucketForm struct {
	open     bool
	openSig  *ui.Signal[bool]
	bucket   string
	typed    string
	err      string
	notEmpty bool
	busy     bool
}

func (a *app) openDeleteBucket(name string) {
	sig := ensureSig(&a.mg.db.openSig, false)
	a.mg.db = deleteBucketForm{open: true, openSig: sig, bucket: name}
	sig.Set(true)
	a.notifyDlg()
}

func isBucketNotEmpty(err error) bool {
	var oe *core.OpError
	return errors.As(err, &oe) && oe.Code == "BucketNotEmpty"
}

func (a *app) deleteBucket() {
	f := &a.mg.db
	if f.busy || f.typed != f.bucket {
		return
	}
	name, acct := f.bucket, a.accountID
	f.busy, f.err, f.notEmpty = true, "", false
	a.notifyDlg()
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		err := a.svc.DeleteBucket(ctx, acct, name)
		return func() {
			f := &a.mg.db
			f.busy = false
			if err != nil {
				f.err = humanError(err)
				f.notEmpty = isBucketNotEmpty(err)
				a.notifyDlg()
				return
			}
			f.open = false
			dlgSyncOpen(false, &f.openSig)
			a.notifyDlg()
			a.invalidateVersioning(acct, name)
			a.toast(locales.BucketDialogsDeleted(name))
			if acct != a.accountID {
				return
			}
			if a.scope.Bucket == name {
				a.scope = Scope{AccountID: acct}
				a.navSel, a.tool = "", ""
				a.notifyNav()
				a.clearListing()
			}
			a.loadBuckets(true)
		}
	})
}

func (a *app) deleteBucketDialog() {
	f := &a.mg.db
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, _ bool) { f.open = on })
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.BucketDialogsDeleteTitle()
	}, 440, func() {
		typedSig := ui.NewSignal(f.typed)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			typedSig.Set(f.typed)
		})
		ui.Dynamic(func() {
			a.langRev.Get()
			a.remoteNotice(locales.BucketDialogsDeleteWarning(f.bucket), f.bucket)
			fieldRow(locales.CommonBucket(), f.bucket, true)
		})
		formField(locales.BucketDialogsTypeName(), "", func() {
			in := inputBox(typedSig, locales.BucketDialogsNameInput(), f.bucket, inputOpts{focus: true, mono: true})
			in.OnChange(func() {
				f.typed = typedSig.Peek()
				f.err, f.notEmpty = "", false
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.deleteBucket()
			})
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				ui.Column().Style(s.Gap(4)).Children(func() {
					errorLine(f.err)
					if f.notEmpty {
						ghostButton(nil, locales.BucketDialogsEmptyButton(), locales.BucketDialogsEmptyFirst(), false).Style(s.AlignSelf(s.Start)).OnClick(func() {
							name := f.bucket
							f.open = false
							openSig.Set(false)
							a.openEmptyBucket(name)
						})
					}
				})
			}
		})
	}, func() {
		ui.Column().KeepFocus().Children(func() {
			ui.DynamicOn(a.langRev.Get, func(_ uint64) {
				confirmButtons(dangerButton, locales.BucketDialogsDeleteButton(), func() bool {
					a.dlgRev.Get()
					return f.typed != f.bucket || f.busy
				}, func() {
					f.open = false
					openSig.Set(false)
					a.notifyDlg()
				}, a.deleteBucket)
			})
		})
	})
}

// ---- empty -------------------------------------------------------------------------------

type emptyBucketForm struct {
	open    bool
	openSig *ui.Signal[bool]
	bucket  string
	est     core.Estimate
	state   int // delCounting, delReady, delFailed
	gen     int
	all     bool
	err     string
	busy    bool
	cancel  context.CancelFunc
}

func (a *app) openEmptyBucket(name string) {
	f := &a.mg.eb
	if f.cancel != nil {
		f.cancel()
	}
	sig := ensureSig(&f.openSig, false)
	*f = emptyBucketForm{open: true, openSig: sig, bucket: name, state: delCounting, gen: f.gen + 1}
	sig.Set(true)
	a.notifyDlg()
	a.ensureVersioning(a.accountID, name)
	gen, acct := f.gen, a.accountID
	ctx, cancel := a.timeout(2 * time.Minute)
	f.cancel = cancel
	sel := core.Selection{Location: Scope{AccountID: acct, Bucket: name}, All: true}
	a.bg(func() func() {
		defer cancel()
		est, err := a.svc.Estimate(ctx, sel)
		return func() {
			f := &a.mg.eb
			if f.gen != gen || !f.open {
				return
			}
			if err != nil {
				f.state, f.err = delFailed, humanError(err)
				a.notifyDlg()
				return
			}
			f.est, f.state = est, delReady
			a.notifyDlg()
		}
	})
}

func (f *emptyBucketForm) summary() string {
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
	f := &a.mg.eb
	if f.busy || f.state == delCounting {
		return
	}
	name, acct, all := f.bucket, a.accountID, f.all && a.versioned(a.accountID, f.bucket)
	gen := f.gen
	f.busy = true
	a.notifyDlg()
	a.bg(func() func() {
		id, err := a.svc.EmptyBucket(acct, name, all)
		return func() {
			f := &a.mg.eb
			current := f.gen == gen // not another bucket's dialog opened meanwhile
			if current {
				f.busy = false
			}
			if err != nil {
				if current {
					f.err = humanError(err)
					a.notifyDlg()
				} else {
					a.toast(locales.BucketDialogsEmptyFailed(name, humanError(err)))
				}
				return
			}
			if current {
				f.open = false
				dlgSyncOpen(false, &f.openSig)
			}
			a.notifyDlg()
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(id, func(t Task) {
				sum := a.bulkSummary(t)
				switch {
				case t.Status == core.StatusCanceled:
					a.toast(locales.BucketDialogsEmptyCanceled(name))
				case sum.failed > 0 || t.Status == core.StatusFailed:
					msg := sum.firstErr
					if msg == "" {
						msg = t.Err
					}
					a.toast(locales.BucketDialogsEmptyFailed(name, msg))
				default:
					a.toast(locales.BucketDialogsEmptied(name))
				}
				if acct == a.accountID && a.scope.Bucket == name {
					a.reload()
				}
			})
		}
	})
}

func (a *app) emptyBucketDialog() {
	f := &a.mg.eb
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		f.open = on
		if !on && prev && f.cancel != nil {
			f.cancel()
			f.cancel = nil
		}
	})
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.BucketDialogsEmptyTitle()
	}, 440, func() {
		allSig := ui.NewSignal(f.all)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			allSig.Set(f.all)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			a.remoteNotice(locales.BucketDialogsEmptyWarning(f.bucket), f.bucket)
			ui.Column().Style(s.Gap(8)).Children(func() {
				fieldRow(locales.CommonBucket(), f.bucket, true)
				countLine(f.state == delCounting, f.summary())
			})
		})
		ui.Show(func() bool {
			a.dlgRev.Get()
			a.headRev.Get()
			return a.versioned(a.accountID, f.bucket)
		}, func() {
			checkboxRowHelp(allSig, locales.BucketDialogsAllVersions(), locales.BucketDialogsAllVersionsHelp()).OnChange(func() {
				f.all = allSig.Peek()
				a.notifyDlg()
			})
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				errorLine(f.err)
			}
			confirmButtons(dangerButton, locales.BucketDialogsEmptyAction(), f.state == delCounting || f.busy, func() {
				f.open = false
				openSig.Set(false)
				a.notifyDlg()
			}, a.emptyBucket)
		})
	})
}
