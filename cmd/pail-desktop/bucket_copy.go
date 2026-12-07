package main

import (
	"path/filepath"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/i18n"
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

// bucketCopyData is the form of the dialog.
type bucketCopyData struct {
	move       bool
	confirming bool // a move waits for its second, Danger confirmation
	src        Scope
	// acct is the account the dialog opened on: where src is, and where the
	// target bucket is (copying never leaves it). endpoint is the service it
	// reached. Both are copied at open and never read from the live account.
	acct, endpoint string
	dest           string // target bucket
	prefix         string // target prefix, as typed
	conflict       string
	est            estState
	busy           bool
	err            string
}

// bucketCopyGate is what decides whether the dialog may go on.
type bucketCopyGate struct {
	dest, prefix string
	busy         bool
}

func (g bucketCopyGate) canSubmit() bool {
	return !g.busy && g.dest != "" && bucketCopyData{prefix: g.prefix}.prefixError() == ""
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
	for _, b := range a.bucketsSig.Peek() {
		if b.Name != src {
			out = append(out, choice{b.Name, b.Name})
		}
	}
	return out
}

func (f bucketCopyData) destScope(acct string) Scope {
	return Scope{AccountID: acct, Bucket: f.dest, Prefix: normPrefix(f.prefix)}
}

// prefixError words what is wrong with the target prefix; "" is fine.
func (f bucketCopyData) prefixError() string {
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
	d := &a.objOps.bc
	d.init()
	d.est.stop()
	ac := a.account()
	form := bucketCopyData{move: move, src: a.bucketRoot(name), acct: ac.ID, endpoint: ac.Endpoint, conflict: string(a.svc.Settings().Conflict)}
	if ch := a.destChoices(name); len(ch) > 0 {
		form.dest = ch[0].Value
	}
	id := d.show(form)
	a.countScope(&d.est, core.Selection{Location: form.src, All: true}, nil, func(e estState) {
		if d.current(id) {
			d.update(func(f *bucketCopyData) { f.est = e })
		}
	})
}

func (a *app) closeBucketCopy() { a.objOps.bc.close() }

// bucketCopyLive reports whether the account selected now is the one the dialog
// opened on, reaching the same service.
func (a *app) bucketCopyLive(f bucketCopyData) bool {
	return a.live(bucketTarget{acct: f.acct, endpoint: f.endpoint})
}

func (f bucketCopyData) canSubmit() bool {
	return bucketCopyGate{f.dest, f.prefix, f.busy}.canSubmit()
}

// submitBucketCopy queues the copy (or move) of the whole bucket.
func (a *app) submitBucketCopy() {
	d := &a.objOps.bc
	f := d.data()
	if !d.isOpen() || !f.canSubmit() {
		return
	}
	if !a.bucketCopyLive(f) { // another account is selected than the one the dialog opened on
		a.closeBucketCopy()
		return
	}
	formID := d.formID
	src, dest, move := f.src, f.destScope(f.acct), f.move
	opt := core.CopyOptions{Conflict: core.ConflictPolicy(f.conflict), Move: move}
	d.update(func(f *bucketCopyData) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		id, err := a.svc.Copy(core.Selection{Location: src, All: true}, dest, opt)
		return func() {
			// A completion is for the opening that sent it.
			mine := d.current(formID)
			if mine {
				d.update(func(f *bucketCopyData) { f.busy = false })
			}
			if err != nil {
				if mine {
					d.update(func(f *bucketCopyData) { f.err, f.confirming = humanError(err), false })
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if mine {
				a.closeBucketCopy()
			}
			a.setTransfersOpen(true)
			a.setTransTab(0)
			a.follow(id, a.copyDone(move, src, dest))
		}
	})
}

func (a *app) bucketCopyDialog() {
	d := &a.objOps.bc
	d.init()
	ui.Watch(d.open.Get, func(on, prev bool) {
		if !on && prev {
			d.est.stop() // closed by Escape or a click outside
		}
	})
	// The dialog is about one account: it goes when another is selected.
	ui.Watch(func() string {
		a.accountIDSig.Get()
		a.accountsSig.Get()
		return a.account().ID + "|" + a.account().Endpoint
	}, func(string, string) {
		if d.isOpen() && !a.bucketCopyLive(d.data()) {
			a.closeBucketCopy()
		}
	})
	type titleKey struct {
		confirming, move bool
		bucket           string
	}
	title := formSel(d, func(f *bucketCopyData) titleKey { return titleKey{f.confirming, f.move, f.src.Bucket} })
	confirming := formSel(d, func(f *bucketCopyData) bool { return f.confirming })
	dialogW(d.open, func() string {
		k := title()
		if k.confirming {
			return locales.BucketCopyMoveConfirmTitle(k.bucket)
		}
		if k.move {
			return locales.BucketCopyMoveTitle()
		}
		return locales.BucketCopyCopyTitle()
	}, 440, func() {
		cur := d.data()
		destSig := ui.NewSignal(cur.dest)
		prefixSig := ui.NewSignal(cur.prefix)
		conflictSig := ui.NewSignal(cur.conflict)
		src := cur.src
		est := formSel(d, func(f *bucketCopyData) estState { return f.est })
		where := formSel(d, func(f *bucketCopyData) string {
			dest := f.destScope(f.acct)
			return dest.Bucket + "/" + dest.Prefix
		})
		ui.Column().Style(style.Gap(8)).Children(func() {
			boundFieldRow(locales.CommonAccount, a.account().Name, false)
			boundFieldRow(locales.BucketCopyFrom, src.Bucket, false)
			ui.Show(confirming, func() {
				ui.Row().Style(style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Text(locales.BucketCopyTo).Style(secondaryText, style.Width(64), style.NoShrink(true))
					mono(ui.Text(where).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true)))
				})
			})
		})
		ui.Show(confirming, func() {
			ui.Column().Style(style.Gap(2)).Children(func() {
				countRow(est)
				mutedText(func() string { return locales.BucketCopyMoveWarning(src.Bucket) })
			})
		}, func() {
			choices := a.destChoices(src.Bucket)
			boundField(locales.BucketCopyTargetBucket, nil, nil, func() {
				if len(choices) == 0 {
					mutedText(locales.BucketCopyNoOther)
					return
				}
				selectBox(locales.BucketCopyTargetBucket(), destSig, choices, 0).OnChange(func() {
					d.update(func(f *bucketCopyData) { f.dest, f.err = destSig.Peek(), "" })
				}).Label(locales.BucketCopyTargetBucket)
			})
			prefixErr := formSel(d, func(f *bucketCopyData) string { return f.prefixError() })
			boundField(locales.BucketCopyTargetPrefix, locales.BucketCopyTargetPrefixHelp, prefixErr, func() {
				in := inputBox(prefixSig, locales.BucketCopyTargetPrefix(), locales.BucketCopyPrefixPlaceholder(), inputOpts{
					mono:      true,
					invalidFn: func() bool { return prefixErr() != "" },
				})
				in.Label(locales.BucketCopyTargetPrefix)
				in.OnChange(func() {
					d.update(func(f *bucketCopyData) { f.prefix, f.err = prefixSig.Peek(), "" })
				})
				in.OnSubmit(func() {
					a.bucketCopyGo()
				})
			})
			boundField(locales.BucketCopyIfExists, nil, nil, func() {
				ui.DynamicOn(i18n.Locale, func(string) {
					selectBox(locales.BucketCopyConflictPolicy(), conflictSig, conflictChoices(), 0).OnChange(func() {
						d.update(func(f *bucketCopyData) { f.conflict = conflictSig.Peek() })
					})
				})
			})
			countRow(est)
		})
	}, func() {
		errOf := formSel(d, func(f *bucketCopyData) string { return f.err })
		busy := formSel(d, func(f *bucketCopyData) bool { return f.busy })
		gate := formSel(d, func(f *bucketCopyData) bucketCopyGate { return bucketCopyGate{f.dest, f.prefix, f.busy} })
		move := formSel(d, func(f *bucketCopyData) bool { return f.move })
		ui.Show(func() bool { return errOf() != "" }, func() { errorLine(errOf) })
		buttonRow(func() {
			ui.Show(confirming, func() {
				back := secondaryButton(locales.CommonBack(), false)
				back.Label(locales.CommonBack)
				back.Disabled(busy).OnClick(func() {
					d.update(func(f *bucketCopyData) { f.confirming = false })
				})
				every := dangerButton(locales.BucketCopyMoveEverything(), false)
				every.Label(locales.BucketCopyMoveEverything)
				every.Disabled(busy).OnClick(func() {
					a.submitBucketCopy()
				})
			}, func() {
				cancel := secondaryButton(locales.CommonCancel(), false)
				cancel.Label(locales.CommonCancel)
				cancel.OnClick(func() {
					a.closeBucketCopy()
				})
				label := func() string {
					if move() {
						return locales.BucketCopyContinue()
					}
					return locales.BucketCopyCopyContents()
				}
				go1 := primaryButton(ui.Untrack(label), false)
				go1.Label(label)
				go1.Disabled(func() bool { return !gate().canSubmit() }).OnClick(func() {
					a.bucketCopyGo()
				})
			})
		})
	})
}

// bucketCopyGo is the primary button: a copy starts, a move goes on to its
// confirmation.
func (a *app) bucketCopyGo() {
	d := &a.objOps.bc
	f := d.data()
	if !f.canSubmit() {
		return
	}
	if f.move {
		d.update(func(f *bucketCopyData) { f.confirming = true })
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
	if a.scopeSig.Peek().Bucket != name {
		a.openBucket(name)
	}
	a.openInvalidation("/*")
}
