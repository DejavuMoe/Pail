package main

import (
	"reflect"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Setup links (core.SetupLink) carry the settings of an account as a
// pail://account URL. Opening one, or pasting it into "Add account from
// link…", fills in the add-account form; nothing is saved until the person
// chooses Save, and the form checks the fields as it always does, so a link
// without keys cannot be saved until they are entered.

// linkDialogs are the two setup link dialogs.
type linkDialogs struct {
	share shareLinkState
	paste pasteLinkState
}

// shareLinkState is the dialog that makes the link of the current account; the
// form is its store.
type shareLinkState struct {
	openFlag
	form *ui.Store[shareForm]
}

// shareForm makes the link of the current account. The keys are for the
// recipient, typed here: the account's own are never put in a link.
type shareForm struct {
	id        int
	accountID string
	name      string
	access    string
	secret    string
}

func (d *shareLinkState) st() *ui.Store[shareForm] {
	if d.form == nil {
		d.form = ui.NewStore(shareForm{})
	}
	return d.form
}

// pasteLinkState is the dialog that takes a pasted setup link.
type pasteLinkState struct {
	openFlag
	form *ui.Store[pasteForm]
}

type pasteForm struct {
	id   int
	text string
	err  string
	// seeded: the clipboard was looked at. A setup link on it fills the field
	// when the dialog opens, since the usual way here is to copy the link
	// from a chat first; other clipboard text is left alone.
	seeded bool
}

func (d *pasteLinkState) st() *ui.Store[pasteForm] {
	if d.form == nil {
		d.form = ui.NewStore(pasteForm{})
	}
	return d.form
}

// openShareLink opens the share dialog for the current account.
func (a *app) openShareLink() {
	ac := a.account()
	if ac.ID == "" {
		return
	}
	a.links.share.st().Set(shareForm{id: nextFormID(), accountID: ac.ID, name: ac.Name})
	a.links.share.setOpen(true)
}

// openPasteLink opens the dialog that takes a pasted setup link.
func (a *app) openPasteLink() {
	a.links.paste.st().Set(pasteForm{id: nextFormID()})
	a.links.paste.setOpen(true)
}

// shareLink is the link the share dialog shows and copies.
func (a *app) shareLink() core.SetupLink {
	return shareLinkOf(a.links.share.st().Peek(), a.accountsSig.Peek())
}

// shareLinkOf is the link of form f for the account of accounts that it names.
func shareLinkOf(f shareForm, accounts []Account) core.SetupLink {
	var ac core.Account
	for _, x := range accounts {
		if x.ID == f.accountID {
			ac = x
		}
	}
	l := core.SetupLinkFrom(ac)
	l.Name = strings.TrimSpace(f.name)
	if l.Credentials == core.CredStatic {
		l.AccessKeyID, l.SecretAccessKey = strings.TrimSpace(f.access), f.secret
	}
	return l
}

// openSetupLink handles a link that reached the app (a click on it, or the
// command line). One that is not a setup link only says so.
func (a *app) openSetupLink(raw string) {
	l, err := core.ParseSetupLink(raw)
	if err != nil {
		a.toast(locales.LinkNotSetup())
		return
	}
	a.applySetupLink(l)
}

// applySetupLink opens the add-account form filled in from l. A form that is
// saving is left alone: the link would replace what is being saved.
func (a *app) applySetupLink(l core.SetupLink) {
	if a.af.open && a.af.now().saving {
		a.toast(locales.LinkBusy())
		return
	}
	a.links.paste.setOpen(false)
	a.openAccountForm(false)
	a.af.update(func(f *acctState) { f.applyLink(l) })
}

// applyLink fills in a new account form from a setup link. What the link
// does not carry keeps the form's default; the field errors show at once, so
// the person sees what is still to enter.
func (f *acctState) applyLink(l core.SetupLink) {
	f.fromLink, f.linkKeys = true, l.HasKeys()
	f.name = l.Name
	if l.Provider == core.ProviderS3 {
		f.provider, f.endpoint, f.path = 1, l.Endpoint, l.PathStyle
	}
	if l.Credentials != "" {
		f.creds = l.Credentials
	}
	f.profile = l.Profile
	f.access, f.secret = l.AccessKeyID, l.SecretAccessKey
	switch {
	case l.Region != "":
		f.region, f.regionEdited = l.Region, true
	case f.creds == core.CredProfile || f.creds == core.CredDefault:
		f.region = "" // the profile's region applies
	}
	f.buckets = strings.Join(l.Buckets, ", ")
	f.cdnURL, f.cdnBuckets = l.CDNURL, strings.Join(l.CDNBuckets, ", ")
	f.roleARN, f.externalID, f.roleName = l.RoleARN, l.ExternalID, l.RoleSessionName
	if l.ChecksumMode != "" {
		f.checksum = l.ChecksumMode
	}
	f.reqPays = l.RequesterPays
	f.advanced = f.roleARN != "" || f.externalID != "" || f.roleName != "" || f.checksum != "auto" || f.reqPays
	f.syncProfilePick()
	f.tried = true
}

// linkNoticeText is the line at the top of a form filled in from a link: where
// the keys go, which is what a link from a stranger could change.
func linkNoticeText(f acctState) string {
	ac, _ := f.build()
	where := serviceLabel(ac, ac.Region)
	if f.linkKeys {
		return locales.AcctFromLinkKeys(where)
	}
	return locales.AcctFromLink(where)
}

func (a *app) linkDialogs() {
	a.shareLinkDialog()
	a.pasteLinkDialog()
}

// shareSummary is the part of the link the dialog lists in rows: what changes
// as the account does, not as the name and the keys are typed.
type shareSummary struct {
	service, creds, profile, buckets string
}

func (a *app) shareLinkDialog() {
	d := &a.links.share
	st := d.st()
	openSig := d.sig()
	ui.Watch(openSig.Get, func(on, _ bool) { d.open = on })
	ui.Watch(a.accountIDSig.Get, func(acctID, _ string) {
		if d.open && acctID != st.Peek().accountID {
			d.setOpen(false)
		}
	})
	link := ui.NewMemoFunc(func() core.SetupLink {
		return shareLinkOf(st.Get(), a.accountsSig.Get())
	}, func(x, y core.SetupLink) bool { return reflect.DeepEqual(x, y) })
	summary := ui.NewMemo(func() shareSummary {
		l := link.Get()
		return shareSummary{
			service: serviceLabel(core.Account{Provider: l.Provider, Endpoint: l.Endpoint}, l.Region),
			creds:   credLabel(l.Credentials),
			profile: l.Profile,
			buckets: strings.Join(l.Buckets, ", "),
		}
	})
	isStatic := ui.NewMemo(func() bool { return link.Get().Credentials == core.CredStatic })
	hasKeys := ui.NewMemo(func() bool { return link.Get().HasKeys() })
	nameBlank := st.Select(func(f *shareForm) bool { return strings.TrimSpace(f.name) == "" })
	dialogW(openSig, func() string {
		return locales.LinkShareTitle()
	}, 480, func() {
		nameSig := storeSig(st, func(f *shareForm) *string { return &f.name })
		accessSig := storeSig(st, func(f *shareForm) *string { return &f.access })
		secretSig := storeSig(st, func(f *shareForm) *string { return &f.secret })
		mutedText(func() string {
			return locales.LinkShareIntro()
		})
		// The fields keep the account form's rhythm: 12 between fields, 4
		// between a label and its control.
		ui.Column().Style(s.Gap(12)).Children(func() {
			formField(locales.CommonName(), "", func() {
				inputBox(nameSig, locales.CommonName(), locales.AcctNamePlaceholder(), inputOpts{focus: true}).OnChange(
					storeSet(st, nameSig, func(f *shareForm) *string { return &f.name }, nil))
			})
			ui.Dynamic(func() {
				sum := summary.Get()
				ui.Column().Style(s.Gap(8)).Children(func() {
					fieldRow(locales.RemoteService(), sum.service, false)
					fieldRow(locales.AcctCredentials(), sum.creds, false)
					if sum.profile != "" {
						fieldRow(locales.AcctProfile(), sum.profile, false)
					}
					if sum.buckets != "" {
						fieldRow(locales.AcctBuckets(), sum.buckets, true)
					}
				})
			})
			ui.Show(isStatic, func() {
				// Labelled like the account form's own key fields, with its
				// placeholders: an example key ID, nothing for the secret.
				formField(locales.LinkShareAccess(), "", func() {
					inputBox(accessSig, locales.LinkShareAccess(), "AKIA…", inputOpts{mono: true}).OnChange(
						storeSet(st, accessSig, func(f *shareForm) *string { return &f.access }, nil))
				})
				formField(locales.LinkShareSecret(), "", func() {
					inputBox(secretSig, locales.LinkShareSecret(), "", inputOpts{password: true}).OnChange(
						storeSet(st, secretSig, func(f *shareForm) *string { return &f.secret }, nil))
				})
				ui.Show(hasKeys, func() {
					warnNotice(locales.LinkShareKeysWarning())
				}, func() {
					mutedText(locales.LinkShareKeysHelp())
				})
			})
			formField(locales.LinkShareLink(), "", func() {
				// Read-only, so a well (Border, not the inputs' BorderStrong),
				// but with an input's height and insets: its text starts where
				// the text of the fields above does.
				well(ui.Row().Style(s.Height(28), s.Padding(0, 8), s.Align(s.Center))).Children(func() {
					mono(ui.Text(func() string {
						// The secret is not shown, only copied.
						l := link.Get()
						shown := l
						shown.SecretAccessKey = ""
						text := shown.URL()
						if l.SecretAccessKey != "" {
							text += "&sk=••••••"
						}
						return text
					}).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)))
				})
			})
		})
	}, func() {
		buttonRow(func() {
			secondaryButton(locales.CommonClose(), false).OnClick(func() {
				d.setOpen(false)
			})
			primaryButton(locales.LinkCopy(), false).Disabled(nameBlank.Get).OnClick(func() {
				l := a.shareLink()
				if l.HasKeys() {
					a.copySecret(l.URL()) // kept out of clipboard histories
				} else {
					a.copyText(l.URL())
				}
				a.toast(locales.LinkCopied())
			})
		})
	})
}

func (a *app) pasteLinkDialog() {
	c := ui.Current()
	d := &a.links.paste
	st := d.st()
	openSig := d.sig()
	blank := st.Select(func(f *pasteForm) bool { return strings.TrimSpace(f.text) == "" })
	submit := func() {
		l, err := core.ParseSetupLink(st.Peek().text)
		if err != nil {
			msg := locales.LinkNotSetup()
			st.Update(func(f *pasteForm) { f.err = msg })
			return
		}
		a.applySetupLink(l)
	}
	ui.Watch(openSig.Get, func(on, _ bool) {
		d.open = on
		if f := st.Peek(); on && !f.seeded {
			clip := strings.TrimSpace(c.Clipboard().Text())
			seed := false
			if _, err := core.ParseSetupLink(clip); f.text == "" && clip != "" && err == nil {
				seed = true
			}
			st.Update(func(f *pasteForm) {
				f.seeded = true
				if seed {
					f.text = clip
				}
			})
		}
	})
	dialogW(openSig, func() string {
		return locales.LinkPasteTitle()
	}, 480, func() {
		textSig := storeSig(st, func(f *pasteForm) *string { return &f.text })
		errMsg := st.Select(func(f *pasteForm) string { return f.err })
		mutedText(func() string {
			return locales.LinkPasteIntro()
		})
		formField(locales.LinkPasteLabel(), errMsg.Get, func() {
			in := inputBox(textSig, locales.LinkPasteLabel(), "pail://account?…", inputOpts{
				focus:     true,
				mono:      true,
				invalidFn: func() bool { return errMsg.Get() != "" },
			})
			in.OnChange(storeSet(st, textSig, func(f *pasteForm) *string { return &f.text }, func(f *pasteForm) { f.err = "" }))
			in.OnSubmit(func() {
				submit()
			})
		})
	}, func() {
		confirmButtons(primaryButton, locales.LinkPasteContinue(), blank.Get, func() {
			d.setOpen(false)
		}, submit)
	})
}

// credLabel is the name of a kind of credentials, as the account form says it.
func credLabel(cred string) string {
	for _, ch := range credChoices() {
		if ch.Value == cred {
			return ch.Label
		}
	}
	return locales.AcctCredAccessKeys()
}
