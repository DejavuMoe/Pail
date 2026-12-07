package main

import (
	"path/filepath"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Whole-bucket actions of the sidebar's bucket menu: download, copy or move
// the contents to another bucket, change class and encryption (rewrite_storage.go)
// and invalidate CloudFront.

// ---- download ------------------------------------------------------------------------------------

// downloadBucket asks for a folder and downloads every object of the bucket
// into a sub-folder of it named after the bucket. For a bucket the account
// names with a folder, that folder is downloaded, keeping its path, without
// listing the bucket root the key may not see.
func (a *app) downloadBucket(name string) {
	if !a.hasAccount() || name == "" {
		return
	}
	loc := a.bucketRoot(name)
	req := core.DownloadRequest{Source: loc, WholeBucket: true}
	if loc.Prefix != "" {
		req = core.DownloadRequest{Source: Scope{AccountID: loc.AccountID, Bucket: name}, Keys: []string{loc.Prefix}}
	}
	go func() {
		ds := a.pick(true)
		if len(ds) == 0 {
			return
		}
		dest := filepath.Join(ds[0], name)
		a.post(func() {
			a.bg(func() func() {
				req.DestDir, req.Conflict = dest, a.svc.Settings().Conflict
				gid, err := a.svc.Download(req)
				return func() {
					if err != nil {
						a.toast(locales.BucketCopyDownloadFailed(humanError(err)))
						return
					}
					a.setTransfersOpen(true)
					a.setTransTab(0)
					a.addWatch(gid, &watch{loc: loc, kind: "download", dest: dest})
				}
			})
		})
	}()
}

// ---- copy and move contents ------------------------------------------------------------------------

type bucketCopyForm struct {
	open       bool
	openSig    *ui.Signal[bool]
	move       bool
	confirming bool // a move waits for its second, Danger confirmation
	src        Scope
	dest       string // target bucket
	prefix     string // target prefix, as typed
	conflict   string
	est        estState
	busy       bool
	err        string
}

// normPrefix turns what was typed into a folder prefix: no leading slash and
// one trailing slash, or "" for the bucket root.
func normPrefix(s string) string {
	s = strings.Trim(strings.TrimSpace(s), "/")
	if s == "" {
		return ""
	}
	return s + "/"
}

// destChoices are the buckets of the account a bucket's contents can go to:
// every other bucket (copying into the same bucket's root can only collide).
func (a *app) destChoices(src string) []choice {
	var out []choice
	for _, b := range a.buckets {
		if b.Name != src {
			out = append(out, choice{b.Name, b.Name})
		}
	}
	return out
}

func (f *bucketCopyForm) destScope(acct string) Scope {
	return Scope{AccountID: acct, Bucket: f.dest, Prefix: normPrefix(f.prefix)}
}

// prefixError words what is wrong with the target prefix; "" is fine.
func (f *bucketCopyForm) prefixError() string {
	p := normPrefix(f.prefix)
	switch {
	case len(p) > 900:
		return locales.BucketCopyPrefixTooLong()
	case strings.Contains(p, "//"):
		return locales.BucketCopyPrefixEmptyName()
	case strings.ContainsAny(p, "\x00\r\n"):
		return locales.BucketCopyPrefixControl()
	}
	return ""
}

func (a *app) openBucketCopy(name string, move bool) {
	if !a.hasAccount() || name == "" {
		return
	}
	f := &a.objOps.bc
	f.est.stop()
	sig := ensureSig(&f.openSig, false)
	*f = bucketCopyForm{open: true, openSig: sig, move: move, src: a.bucketRoot(name), conflict: string(a.svc.Settings().Conflict)}
	if ch := a.destChoices(name); len(ch) > 0 {
		f.dest = ch[0].Value
	}
	sig.Set(true)
	a.countScope(&f.est, core.Selection{Location: f.src, All: true}, nil)
}

func (a *app) closeBucketCopy() {
	f := &a.objOps.bc
	f.open = false
	dlgSyncOpen(false, &f.openSig)
	f.est.stop()
	a.notifyDlg()
}

func (f *bucketCopyForm) canSubmit() bool {
	return !f.busy && f.dest != "" && f.prefixError() == ""
}

// submitBucketCopy queues the copy (or move) of the whole bucket.
func (a *app) submitBucketCopy() {
	f := &a.objOps.bc
	if !f.open || !f.canSubmit() {
		return
	}
	src, dest, move := f.src, f.destScope(a.accountID), f.move
	opt := core.CopyOptions{Conflict: core.ConflictPolicy(f.conflict), Move: move}
	f.busy, f.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		id, err := a.svc.Copy(core.Selection{Location: src, All: true}, dest, opt)
		return func() {
			f.busy = false
			if err != nil {
				f.err = humanError(err)
				f.confirming = false
				a.notifyDlg()
				return
			}
			a.closeBucketCopy()
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(id, a.copyDone(move, src, dest))
		}
	})
}

func (a *app) bucketCopyDialog() {
	f := &a.objOps.bc
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev && f.open {
			a.closeBucketCopy()
		} else {
			f.open = on
		}
	})
	dialogW(openSig, func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		if f.confirming {
			return locales.BucketCopyMoveConfirmTitle(f.src.Bucket)
		}
		if f.move {
			return locales.BucketCopyMoveTitle()
		}
		return locales.BucketCopyCopyTitle()
	}, 440, func() {
		destSig := ui.NewSignal(f.dest)
		prefixSig := ui.NewSignal(f.prefix)
		conflictSig := ui.NewSignal(f.conflict)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			destSig.Set(f.dest)
			prefixSig.Set(f.prefix)
			conflictSig.Set(f.conflict)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			dest := f.destScope(a.accountID)
			where := dest.Bucket + "/" + dest.Prefix
			ui.Column().Style(style.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.BucketCopyFrom(), f.src.Bucket, false)
				if f.confirming {
					fieldRow(locales.BucketCopyTo(), where, true)
				}
			})
		})
		ui.Show(func() bool {
			a.dlgRev.Get()
			return f.confirming
		}, func() {
			ui.Dynamic(func() {
				a.dlgRev.Get()
				a.langRev.Get()
				ui.Column().Style(style.Gap(2)).Children(func() {
					countRow(&f.est)
					mutedText(locales.BucketCopyMoveWarning(f.src.Bucket))
				})
			})
		}, func() {
			choices := a.destChoices(f.src.Bucket)
			formField(locales.BucketCopyTargetBucket(), "", func() {
				if len(choices) == 0 {
					mutedText(locales.BucketCopyNoOther())
					return
				}
				selectBox(locales.BucketCopyTargetBucket(), destSig, choices, 0).OnChange(func() {
					f.dest = destSig.Peek()
					f.err = ""
					a.notifyDlg()
				})
			})
			prefixErr := func() string {
				a.dlgRev.Get()
				a.langRev.Get()
				return f.prefixError()
			}
			formFieldHelp(locales.BucketCopyTargetPrefix(), locales.BucketCopyTargetPrefixHelp(), prefixErr, func() {
				in := inputBox(prefixSig, locales.BucketCopyTargetPrefix(), locales.BucketCopyPrefixPlaceholder(), inputOpts{
					mono:      true,
					invalidFn: func() bool { return prefixErr() != "" },
				})
				in.OnChange(func() {
					f.prefix = prefixSig.Peek()
					f.err = ""
					a.notifyDlg()
				})
				in.OnSubmit(func() {
					a.bucketCopyGo()
				})
			})
			formField(locales.BucketCopyIfExists(), "", func() {
				selectBox(locales.BucketCopyConflictPolicy(), conflictSig, conflictChoices(), 0).OnChange(func() {
					f.conflict = conflictSig.Peek()
					a.notifyDlg()
				})
			})
			ui.Dynamic(func() {
				a.dlgRev.Get()
				a.langRev.Get()
				countRow(&f.est)
			})
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				errorLine(f.err)
			}
			buttonRow(func() {
				switch {
				case f.confirming:
					secondaryButton(locales.CommonBack(), f.busy).OnClick(func() {
						f.confirming = false
						a.notifyDlg()
					})
					dangerButton(locales.BucketCopyMoveEverything(), f.busy).OnClick(func() {
						a.submitBucketCopy()
					})
				default:
					secondaryButton(locales.CommonCancel(), false).OnClick(func() {
						a.closeBucketCopy()
					})
					label := locales.BucketCopyCopyContents()
					if f.move {
						label = locales.BucketCopyContinue()
					}
					primaryButton(label, !f.canSubmit()).OnClick(func() {
						a.bucketCopyGo()
					})
				}
			})
		})
	})
}

// bucketCopyGo is the primary button: a copy starts, a move goes on to its
// confirmation.
func (a *app) bucketCopyGo() {
	f := &a.objOps.bc
	if !f.canSubmit() {
		return
	}
	if f.move {
		f.confirming = true
		a.notifyDlg()
		return
	}
	a.submitBucketCopy()
}

// ---- CloudFront ------------------------------------------------------------------------------------

// invalidateBucket opens the CloudFront invalidation dialog for a whole bucket
// ("/*"), AWS accounts only.
func (a *app) invalidateBucket(name string) {
	if !a.cfAvailable() || name == "" {
		return
	}
	if a.scope.Bucket != name {
		a.openBucket(name)
	}
	a.openInvalidation("/*")
}
