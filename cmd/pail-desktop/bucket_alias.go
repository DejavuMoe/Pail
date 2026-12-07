package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A bucket alias is a name the app shows in place of the bucket's own: in the
// sidebar, the path bar and the command palette. It is kept per account in the
// configuration (Service.SetBucketAlias) and changes nothing on the storage
// service. Dialogs that act on a bucket (delete, empty, copy) and the transfer
// list keep the real name, so what is about to happen is never ambiguous.

// bucketLabel is what the app shows for a bucket of the open account: its alias
// when it has one, else its name.
func (a *app) bucketLabel(name string) string {
	if al := a.account().BucketAliases[name]; al != "" {
		return al
	}
	return name
}

// bucketTip is the tooltip of a bucket's label: the real name too when an alias
// stands in for it.
func (a *app) bucketTip(name string) string {
	if l := a.bucketLabel(name); l != name {
		return l + " · " + name
	}
	return name
}

// aliasState is the Set alias dialog. open is the flag A's setAliasOpen and
// the shell keep in step with the dialog's signal; the form is the store.
type aliasState struct {
	open bool
	form *ui.Store[aliasForm]
}

// aliasForm is one opening of the dialog.
type aliasForm struct {
	id     int
	acct   string // the account it opened on: a save after another was chosen is dropped
	bucket string
	text   string
	err    string // from the service
	busy   bool
}

// st is the dialog's form store (made on first use).
func (d *aliasState) st() *ui.Store[aliasForm] {
	if d.form == nil {
		d.form = ui.NewStore(aliasForm{})
	}
	return d.form
}

func (a *app) openAliasDialog(bucket string) {
	a.alias.st().Set(aliasForm{id: nextFormID(), acct: a.accountID, bucket: bucket, text: a.account().BucketAliases[bucket]})
	a.setAliasOpen(true)
}

// aliasError explains why text cannot be saved as the alias of the dialog's
// bucket; "" means it can (an empty text removes the alias).
func (a *app) aliasError(text string) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > core.MaxAliasRunes {
		return locales.BucketAliasTooLong(fmt.Sprint(core.MaxAliasRunes))
	}
	if text == "" {
		return ""
	}
	bucket := a.alias.st().Peek().bucket
	for other, al := range a.account().BucketAliases {
		if other != bucket && al == text {
			return locales.BucketAliasTaken(other)
		}
	}
	return ""
}

// saveAlias saves the dialog's alias and closes it; a failure is shown in the
// dialog, which stays open. The answer is the form's own: when the dialog was
// closed and opened again meanwhile, the alias is still saved and the new form
// is left as it is.
func (a *app) saveAlias() {
	st := a.alias.st()
	d := st.Peek()
	text := strings.TrimSpace(d.text)
	if d.busy || a.aliasError(text) != "" {
		return
	}
	if d.acct != a.accountID { // another account is selected than the one the dialog opened on
		a.setAliasOpen(false)
		return
	}
	acct, bucket, id := d.acct, d.bucket, d.id
	st.Update(func(f *aliasForm) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		err := a.svc.SetBucketAlias(acct, bucket, text)
		return func() {
			mine := st.Peek().id == id
			if err != nil {
				msg := locales.BucketAliasSaveFailed(humanError(err))
				if mine {
					st.Update(func(f *aliasForm) { f.busy, f.err = false, msg })
				} else {
					a.toast(msg)
				}
				return
			}
			if mine {
				st.Update(func(f *aliasForm) { f.busy = false })
				a.setAliasOpen(false)
			}
			a.refreshAccounts()
			if text == "" || text == bucket {
				a.toast(locales.BucketAliasRemoved(bucket))
			} else {
				a.toast(locales.BucketAliasSaved(bucket))
			}
		}
	})
}

// aliasDialog edits the alias of one bucket.
func (a *app) aliasDialog() {
	st := a.alias.st()
	text := st.Select(func(f *aliasForm) string { return f.text })
	busy := st.Select(func(f *aliasForm) bool { return f.busy })
	dialog(a.aliasOpenSig, func() string {
		return locales.BucketAliasTitle()
	}, func() {
		textSig := storeSig(st, func(f *aliasForm) *string { return &f.text })
		bucket := st.Select(func(f *aliasForm) string { return f.bucket })
		svcErr := st.Select(func(f *aliasForm) string { return f.err })
		// Both fields are a small label over their value, so that they line up.
		formField(locales.CommonBucket(), "", func() {
			mono(ui.Text(bucket.Get).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true)))
		})
		errText := func() string {
			if e := a.aliasError(textSig.Get()); e != "" {
				return e
			}
			return svcErr.Get()
		}
		formField(locales.BucketAliasLabel(), errText, func() {
			in := inputBox(textSig, locales.BucketAliasLabel(), locales.BucketAliasPlaceholder(), inputOpts{
				invalidFn: func() bool { return errText() != "" },
				focus:     true,
			})
			in.OnChange(storeSet(st, textSig, func(f *aliasForm) *string { return &f.text }, func(f *aliasForm) { f.err = "" }))
			in.OnSubmit(func() {
				a.saveAlias()
			})
		})
		mutedText(func() string {
			return locales.BucketAliasHelp()
		})
	}, func() {
		confirmButtons(primaryButton, locales.CommonSave(), func() bool {
			return a.aliasError(text.Get()) != "" || busy.Get()
		}, func() { a.setAliasOpen(false) }, a.saveAlias)
	})
}
