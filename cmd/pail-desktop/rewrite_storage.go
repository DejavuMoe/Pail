package main

import (
	"regexp"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/i18n"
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

// rewriteData is the form of the dialog.
type rewriteData struct {
	enc   bool // false: storage class, true: encryption
	scope rewriteScope
	est   estState

	class  string // a name of rewriteClassChoices, or customClass
	custom string // the free-text class
	mode   int    // index into encModes
	kms    string
	keyRef string

	busy bool
	err  string
}

// rewriteGate is what decides whether the dialog may submit.
type rewriteGate struct {
	enc           bool
	class, custom string
	mode          int
	keyRef        string
	busy          bool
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
func (f rewriteData) classValue() string {
	if f.class == customClass {
		return strings.ToUpper(strings.TrimSpace(f.custom))
	}
	return f.class
}

// classError words what is wrong with the class; "" when it is fine or still
// being typed.
func (f rewriteData) classError() string {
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

// valid reports whether the form's choice can be submitted; ssec says whether
// SSE-C can be chosen at all.
func (g rewriteGate) valid(ssec bool) bool {
	f := rewriteData{enc: g.enc, class: g.class, custom: g.custom}
	if !g.enc {
		return classNameRe.MatchString(f.classValue())
	}
	if g.mode == encSSEC {
		return ssec && g.keyRef != ""
	}
	return true
}

// rewriteValid reports whether the dialog's choice can be submitted.
func (a *app) rewriteValid() bool {
	f := a.objOps.rw.data()
	return rewriteGate{f.enc, f.class, f.custom, f.mode, f.keyRef, f.busy}.valid(a.ssecReason() == "")
}

// openRewrite opens the dialog for scope; enc picks encryption over class.
func (a *app) openRewrite(enc bool, scope rewriteScope) {
	d := &a.objOps.rw
	d.init()
	d.est.stop()
	form := rewriteData{enc: enc, scope: scope, class: "STANDARD", mode: 1}
	if refs := a.svc.SecretRefs(); len(refs) > 0 {
		form.keyRef = refs[0]
	}
	id := d.show(form)
	var known *core.Estimate
	if !scope.all {
		known = a.selectionEstimate(scope.keys)
	}
	a.countScope(&d.est, scope.selection(), known, func(e estState) {
		if d.current(id) {
			d.update(func(f *rewriteData) { f.est = e })
		}
	})
}

// openRewriteSelection opens it for the selected rows.
func (a *app) openRewriteSelection(enc bool) {
	keys := a.selectedKeys()
	if len(keys) == 0 || !a.browsing() {
		return
	}
	a.openRewrite(enc, rewriteScope{loc: a.scopeSig.Peek(), keys: keys})
}

func (a *app) closeRewrite() { a.objOps.rw.close() }

// submitRewrite queues the task and follows it to its end.
func (a *app) submitRewrite() {
	d := &a.objOps.rw
	f := d.data()
	if f.busy || !d.isOpen() || !a.rewriteValid() {
		return
	}
	formID := d.formID
	sel, loc, enc := f.scope.selection(), f.scope.loc, f.enc
	class := f.classValue()
	e := core.Encryption{Mode: encModes[f.mode]}
	switch e.Mode {
	case "aws:kms":
		e.KMSKeyID = strings.TrimSpace(f.kms)
	case "SSE-C":
		e.KeyRef = f.keyRef
	}
	d.update(func(f *rewriteData) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		var id string
		var err error
		if enc {
			id, err = a.svc.SetEncryption(sel, e)
		} else {
			id, err = a.svc.SetStorageClass(sel, class)
		}
		return func() {
			// A completion is for the opening that sent it: another form, opened
			// since, is neither busy nor closed by it.
			mine := d.current(formID)
			if mine {
				d.update(func(f *rewriteData) { f.busy = false })
			}
			if err != nil {
				if mine {
					d.update(func(f *rewriteData) { f.err = humanError(err) })
				} else if enc {
					a.toast(locales.RewriteEncFailed(humanError(err)))
				} else {
					a.toast(locales.RewriteClassFailed(humanError(err)))
				}
				return
			}
			if mine {
				a.closeRewrite()
			}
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
	d := &a.objOps.rw
	d.init()
	ui.Watch(d.open.Get, func(on, prev bool) {
		if !on && prev {
			d.est.stop() // closed by Escape or a click outside
		}
	})
	encOf := formSel(d, func(f *rewriteData) bool { return f.enc })
	dialogW(d.open, func() string {
		if encOf() {
			return locales.RewriteEncTitle()
		}
		return locales.RewriteClassTitle()
	}, 440, func() {
		cur := d.data()
		classSig := ui.NewSignal(cur.class)
		customSig := ui.NewSignal(cur.custom)
		modeSig := ui.NewSignal(cur.mode)
		kmsSig := ui.NewSignal(cur.kms)
		keyRefSig := ui.NewSignal(cur.keyRef)
		scope := cur.scope
		est := formSel(d, func(f *rewriteData) estState { return f.est })
		ui.Column().Style(style.Gap(8)).Children(func() {
			boundFieldRow(locales.CommonAccount, a.account().Name, false)
			boundFieldRow(locales.CommonBucket, scope.loc.Bucket, false)
			boundFieldRow(locales.RewriteScope, scope.describe(), scope.loc.Prefix != "" && scope.all)
		})
		if len(scope.keys) > 1 { // one key is already the Scope row
			keyListBlock(scope.keys)
		}
		if cur.enc {
			a.encryptionControls(modeSig, kmsSig, keyRefSig)
		} else {
			a.classControls(classSig, customSig)
		}
		ui.Column().Style(style.Gap(2)).Children(func() {
			countRow(est)
			ui.Show(func() bool { return est().state == delFailed }, func() {
				mutedText(func() string { return est().err })
			})
			mutedText(locales.RewriteNote)
		})
	}, func() {
		errOf := formSel(d, func(f *rewriteData) string { return f.err })
		ui.Show(func() bool { return errOf() != "" }, func() { errorLine(errOf) })
		gate := formSel(d, func(f *rewriteData) rewriteGate {
			return rewriteGate{f.enc, f.class, f.custom, f.mode, f.keyRef, f.busy}
		})
		boundConfirm(primaryButton, locales.CommonApply, func() bool {
			g := gate()
			return g.busy || !g.valid(a.ssecReason() == "")
		}, a.closeRewrite, a.submitRewrite)
	})
}

func (a *app) classControls(classSig, customSig *ui.Signal[string]) {
	d := &a.objOps.rw
	classErr := func() string {
		g := d.st.Select(func(f *rewriteData) rewriteGate { return rewriteGate{class: f.class, custom: f.custom} }).Get()
		return rewriteData{class: g.class, custom: g.custom}.classError()
	}
	boundField(locales.RewriteClassLabel, locales.RewriteClassHelp, classErr, func() {
		ui.DynamicOn(i18n.Locale, func(string) {
			selectBox(locales.RewriteClassLabel(), classSig, rewriteClassChoices(), 0).OnChange(func() {
				d.update(func(f *rewriteData) { f.class, f.err = classSig.Peek(), "" })
			})
		})
		ui.Show(func() bool { return classSig.Get() == customClass }, func() {
			in := inputBox(customSig, locales.RewriteCustomClass(), locales.RewriteCustomPlaceholder(), inputOpts{
				focus:     true,
				mono:      true,
				invalidFn: func() bool { return classErr() != "" },
			})
			in.Label(locales.RewriteCustomClass)
			in.OnChange(func() {
				d.update(func(f *rewriteData) { f.custom, f.err = customSig.Peek(), "" })
			})
			in.OnSubmit(func() {
				a.submitRewrite()
			})
		})
	})
}

func (a *app) encryptionControls(modeSig *ui.Signal[int], kmsSig, keyRefSig *ui.Signal[string]) {
	d := &a.objOps.rw
	reason := a.ssecReason
	boundField(locales.RewriteEncLabel, locales.RewriteEncHelp, nil, func() {
		ui.DynamicOn(i18n.Locale, func(string) {
			off := []bool{false, false, false, reason() != ""}
			segmentedOff(modeSig, locales.RewriteEncLabel(), off, encLabels()...).OnChange(func() {
				d.update(func(f *rewriteData) { f.mode, f.err = modeSig.Peek(), "" })
			})
		})
		ui.Show(func() bool { return reason() != "" }, func() {
			mutedText(reason)
		})
	})
	ui.Show(func() bool { return modeSig.Get() == 2 }, func() {
		boundField(locales.RewriteKmsKey, locales.RewriteKmsKeyHelp, nil, func() {
			in := inputBox(kmsSig, locales.RewriteKmsKeyInput(), locales.RewriteKmsPlaceholder(), inputOpts{focus: true, mono: true})
			in.Label(locales.RewriteKmsKeyInput)
			in.OnChange(func() {
				d.update(func(f *rewriteData) { f.kms, f.err = kmsSig.Peek(), "" })
			})
			in.OnSubmit(func() {
				a.submitRewrite()
			})
		})
	})
	ui.Show(func() bool { return modeSig.Get() == encSSEC }, func() {
		refs := a.svc.SecretRefs()
		boundField(locales.RewriteSsecKey, locales.RewriteSsecKeyHelp, nil, func() {
			if len(refs) == 0 {
				mutedText(locales.RewriteNoSecrets)
				return
			}
			ui.DynamicOn(i18n.Locale, func(string) {
				selectBox(locales.RewriteSecretRef(), keyRefSig, plainChoices(refs, ""), 0).OnChange(func() {
					d.update(func(f *rewriteData) { f.keyRef, f.err = keyRefSig.Peek(), "" })
				})
			})
		})
	})
}
