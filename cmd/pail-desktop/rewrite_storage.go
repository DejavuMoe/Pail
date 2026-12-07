package main

import (
	"regexp"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Change storage class and Change encryption: both rewrite each object in
// place (the service copies it onto itself), so they share one dialog frame:
// scope grid, key list, one control, the count and a primary button.

// rewriteScope is what a rewrite applies to: chosen keys of a folder, or the
// whole bucket.
type rewriteScope struct {
	loc  Scope
	keys []string
	all  bool
}

func (s rewriteScope) selection() core.Selection {
	return core.Selection{Location: s.loc, Keys: s.keys, All: s.all}
}

// describe is the scope row of the dialog.
func (s rewriteScope) describe() string {
	switch {
	case s.all && s.loc.Prefix == "":
		return locales.RewriteWholeBucket()
	case s.all:
		return s.loc.Prefix
	}
	return describeKeys(s.keys)
}

type rewriteForm struct {
	open    bool
	openSig *ui.Signal[bool]
	enc     bool // false: storage class, true: encryption
	scope   rewriteScope
	est     estState

	class  string // a name of rewriteClassChoices, or customClass
	custom string // the free-text class
	mode   int    // index into encModes
	kms    string
	keyRef string

	busy bool
	err  string
}

const customClass = "·custom"

// rewriteClassChoices are the classes of the drop-down plus the free-text one.
func rewriteClassChoices() []choice {
	return append(classChoices(s3Classes...), choice{customClass, locales.RewriteOther()})
}

// encModes are the Encryption.Mode values in the order of the segments.
var encModes = []string{"none", "AES256", "aws:kms", "SSE-C"}

// encLabels are the segment labels in the order of encModes.
func encLabels() []string {
	return []string{locales.CommonNone(), "SSE-S3", "SSE-KMS", "SSE-C"}
}

const encSSEC = 3

var classNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,31}$`)

// classValue is the storage class the dialog would apply.
func (f *rewriteForm) classValue() string {
	if f.class == customClass {
		return strings.ToUpper(strings.TrimSpace(f.custom))
	}
	return f.class
}

// classError words what is wrong with the class; "" when it is fine or still
// being typed.
func (f *rewriteForm) classError() string {
	if f.class != customClass || strings.TrimSpace(f.custom) == "" {
		return ""
	}
	if !classNameRe.MatchString(f.classValue()) {
		return locales.RewriteClassInvalid()
	}
	return ""
}

// ssecReason says why SSE-C cannot be chosen; "" when it can.
func (a *app) ssecReason() string {
	if !endpointHTTPS(a.account()) {
		return locales.RewriteSsecHttps()
	}
	return ""
}

// rewriteValid reports whether the dialog's choice can be submitted.
func (a *app) rewriteValid() bool {
	f := &a.objOps.rw
	if !f.enc {
		return classNameRe.MatchString(f.classValue())
	}
	if f.mode == encSSEC {
		return a.ssecReason() == "" && f.keyRef != ""
	}
	return true
}

// openRewrite opens the dialog for scope; enc picks encryption over class.
func (a *app) openRewrite(enc bool, scope rewriteScope) {
	f := &a.objOps.rw
	f.est.stop()
	sig := ensureSig(&f.openSig, false)
	*f = rewriteForm{open: true, openSig: sig, enc: enc, scope: scope, class: "STANDARD", mode: 1}
	if refs := a.svc.SecretRefs(); len(refs) > 0 {
		f.keyRef = refs[0]
	}
	sig.Set(true)
	var known *core.Estimate
	if !scope.all {
		known = a.selectionEstimate(scope.keys)
	}
	a.countScope(&f.est, scope.selection(), known)
}

// openRewriteSelection opens it for the selected rows.
func (a *app) openRewriteSelection(enc bool) {
	keys := a.selectedKeys()
	if len(keys) == 0 || !a.browsing() {
		return
	}
	a.openRewrite(enc, rewriteScope{loc: a.scope, keys: keys})
}

func (a *app) closeRewrite() {
	f := &a.objOps.rw
	f.open = false
	dlgSyncOpen(false, &f.openSig)
	f.est.stop()
	a.notifyDlg()
}

// submitRewrite queues the task and follows it to its end.
func (a *app) submitRewrite() {
	f := &a.objOps.rw
	if f.busy || !f.open || !a.rewriteValid() {
		return
	}
	sel, loc, enc := f.scope.selection(), f.scope.loc, f.enc
	class := f.classValue()
	e := core.Encryption{Mode: encModes[f.mode]}
	switch e.Mode {
	case "aws:kms":
		e.KMSKeyID = strings.TrimSpace(f.kms)
	case "SSE-C":
		e.KeyRef = f.keyRef
	}
	f.busy, f.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		var id string
		var err error
		if enc {
			id, err = a.svc.SetEncryption(sel, e)
		} else {
			id, err = a.svc.SetStorageClass(sel, class)
		}
		return func() {
			f.busy = false
			if err != nil {
				f.err = humanError(err)
				a.notifyDlg()
				return
			}
			a.closeRewrite()
			a.setTransfersOpen(true)
			a.setTransTab(0)
			value := class
			if enc {
				value = encLabels()[max(0, slices.Index(encModes, e.Mode))]
			}
			a.follow(id, func(t Task) {
				sum := a.bulkSummary(t)
				a.toast(rewriteResult(enc, t, sum, value))
				a.headTouched(loc, sel.All, sel.Keys...) // read the new values
				a.reloadSame(loc)
			})
		}
	})
}

// rewriteResult is the toast that ends a rewrite task; value is the class or
// the encryption label that was applied.
func rewriteResult(enc bool, t Task, sum bulkSummary, value string) string {
	switch {
	case t.Status == core.StatusCanceled:
		if enc {
			return locales.RewriteEncCanceled()
		}
		return locales.RewriteClassCanceled()
	case sum.failed > 0 && sum.ok == 0:
		if enc {
			return locales.RewriteEncFailed(sum.firstErr)
		}
		return locales.RewriteClassFailed(sum.firstErr)
	case sum.failed > 0:
		if enc {
			return locales.RewriteEncPartial(sum.ok, sum.failed)
		}
		return locales.RewriteClassPartial(sum.ok, sum.failed)
	case sum.ok == 0 && sum.skipped > 0:
		return locales.RewriteNothing(sum.skipped)
	}
	if enc {
		return locales.RewriteEncDone(value, sum.ok)
	}
	return locales.RewriteClassDone(value, sum.ok)
}

// rewriteDialog draws whichever rewrite dialog is open.
func (a *app) rewriteDialog() {
	f := &a.objOps.rw
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, prev bool) {
		if !on && prev && f.open {
			a.closeRewrite()
		} else {
			f.open = on
		}
	})
	dialogW(openSig, func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		if f.enc {
			return locales.RewriteEncTitle()
		}
		return locales.RewriteClassTitle()
	}, 440, func() {
		classSig := ui.NewSignal(f.class)
		customSig := ui.NewSignal(f.custom)
		modeSig := ui.NewSignal(f.mode)
		kmsSig := ui.NewSignal(f.kms)
		keyRefSig := ui.NewSignal(f.keyRef)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			classSig.Set(f.class)
			customSig.Set(f.custom)
			modeSig.Set(f.mode)
			kmsSig.Set(f.kms)
			keyRefSig.Set(f.keyRef)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(style.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.CommonBucket(), f.scope.loc.Bucket, false)
				fieldRow(locales.RewriteScope(), f.scope.describe(), f.scope.loc.Prefix != "" && f.scope.all)
			})
			if len(f.scope.keys) > 1 { // one key is already the Scope row
				keyListBlock(f.scope.keys)
			}
		})
		ui.Show(func() bool {
			a.dlgRev.Get()
			return f.enc
		}, func() {
			a.encryptionControls(modeSig, kmsSig, keyRefSig)
		}, func() {
			a.classControls(classSig, customSig)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(style.Gap(2)).Children(func() {
				countRow(&f.est)
				if f.est.state == delFailed {
					mutedText(f.est.err)
				}
				mutedText(locales.RewriteNote())
			})
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				errorLine(f.err)
			}
			confirmButtons(primaryButton, locales.CommonApply(), f.busy || !a.rewriteValid(), a.closeRewrite, a.submitRewrite)
		})
	})
}

func (a *app) classControls(classSig, customSig *ui.Signal[string]) {
	f := &a.objOps.rw
	classErr := func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		return f.classError()
	}
	formFieldHelp(locales.RewriteClassLabel(), locales.RewriteClassHelp(), classErr, func() {
		selectBox(locales.RewriteClassLabel(), classSig, rewriteClassChoices(), 0).OnChange(func() {
			f.class = classSig.Peek()
			f.err = ""
			a.notifyDlg()
		})
		ui.Show(func() bool { return classSig.Get() == customClass }, func() {
			in := inputBox(customSig, locales.RewriteCustomClass(), locales.RewriteCustomPlaceholder(), inputOpts{
				focus:     true,
				mono:      true,
				invalidFn: func() bool { return classErr() != "" },
			})
			in.OnChange(func() {
				f.custom = customSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.submitRewrite()
			})
		})
	})
}

func (a *app) encryptionControls(modeSig *ui.Signal[int], kmsSig, keyRefSig *ui.Signal[string]) {
	f := &a.objOps.rw
	reason := a.ssecReason()
	formFieldHelp(locales.RewriteEncLabel(), locales.RewriteEncHelp(), "", func() {
		off := []bool{false, false, false, reason != ""}
		segmentedOff(modeSig, locales.RewriteEncLabel(), off, encLabels()...).OnChange(func() {
			f.mode = modeSig.Peek()
			f.err = ""
			a.notifyDlg()
		})
		if reason != "" {
			mutedText(reason)
		}
	})
	ui.Show(func() bool { return modeSig.Get() == 2 }, func() {
		formFieldHelp(locales.RewriteKmsKey(), locales.RewriteKmsKeyHelp(), "", func() {
			in := inputBox(kmsSig, locales.RewriteKmsKeyInput(), locales.RewriteKmsPlaceholder(), inputOpts{focus: true, mono: true})
			in.OnChange(func() {
				f.kms = kmsSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.submitRewrite()
			})
		})
	})
	ui.Show(func() bool { return modeSig.Get() == encSSEC }, func() {
		refs := a.svc.SecretRefs()
		formFieldHelp(locales.RewriteSsecKey(), locales.RewriteSsecKeyHelp(), "", func() {
			if len(refs) == 0 {
				mutedText(locales.RewriteNoSecrets())
				return
			}
			selectBox(locales.RewriteSecretRef(), keyRefSig, plainChoices(refs, ""), 0).OnChange(func() {
				f.keyRef = keyRefSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
		})
	})
}
