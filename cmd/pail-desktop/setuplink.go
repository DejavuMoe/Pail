package main

import (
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
	share shareLinkForm
	paste pasteLinkForm
}

// shareLinkForm makes the link of the current account. The keys are for the
// recipient, typed here: the account's own are never put in a link.
type shareLinkForm struct {
	open      bool
	openSig   *ui.Signal[bool]
	accountID string
	name      string
	access    string
	secret    string
}

type pasteLinkForm struct {
	open    bool
	openSig *ui.Signal[bool]
	text    string
	err     string
	// seeded: the clipboard was looked at. A setup link on it fills the field
	// when the dialog opens, since the usual way here is to copy the link
	// from a chat first; other clipboard text is left alone.
	seeded bool
}

// openShareLink opens the share dialog for the current account.
func (a *app) openShareLink() {
	ac := a.account()
	if ac.ID == "" {
		return
	}
	sig := ensureSig(&a.links.share.openSig, false)
	a.links.share = shareLinkForm{open: true, openSig: sig, accountID: ac.ID, name: ac.Name}
	sig.Set(true)
	a.notifyDlg()
}

// openPasteLink opens the dialog that takes a pasted setup link.
func (a *app) openPasteLink() {
	sig := ensureSig(&a.links.paste.openSig, false)
	a.links.paste = pasteLinkForm{open: true, openSig: sig}
	sig.Set(true)
	a.notifyDlg()
}

// shareLink is the link the share dialog shows and copies.
func (a *app) shareLink() core.SetupLink {
	f := &a.links.share
	var ac core.Account
	for _, x := range a.accounts {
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
	if a.af.open && a.af.saving {
		a.toast(locales.LinkBusy())
		return
	}
	a.links.paste.open = false
	dlgSyncOpen(false, &a.links.paste.openSig)
	a.openAccountForm(false)
	a.af.applyLink(l)
	a.notifyDlg()
}

// applyLink fills in a new account form from a setup link. What the link
// does not carry keeps the form's default; the field errors show at once, so
// the person sees what is still to enter.
func (f *acctForm) applyLink(l core.SetupLink) {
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

// linkNotice is the line at the top of a form filled in from a link: where
// the keys go, which is what a link from a stranger could change.
func (a *app) linkNotice() {
	f := &a.af
	ac, _ := f.build()
	where := serviceLabel(ac, ac.Region)
	if f.linkKeys {
		warnNotice(locales.AcctFromLinkKeys(where))
		return
	}
	warnNotice(locales.AcctFromLink(where))
}

func (a *app) linkDialogs() {
	a.shareLinkDialog()
	a.pasteLinkDialog()
}

func (a *app) shareLinkDialog() {
	f := &a.links.share
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, _ bool) { f.open = on })
	ui.Watch(a.accountIDSig.Get, func(acctID, _ string) {
		if f.open && acctID != f.accountID {
			f.open = false
			openSig.Set(false)
			a.notifyDlg()
		}
	})
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.LinkShareTitle()
	}, 480, func() {
		nameSig := ui.NewSignal(f.name)
		accessSig := ui.NewSignal(f.access)
		secretSig := ui.NewSignal(f.secret)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			nameSig.Set(f.name)
			accessSig.Set(f.access)
			secretSig.Set(f.secret)
		})
		mutedText(func() string {
			a.langRev.Get()
			return locales.LinkShareIntro()
		})
		// The fields keep the account form's rhythm: 12 between fields, 4
		// between a label and its control.
		ui.Column().Style(s.Gap(12)).Children(func() {
			formField(locales.CommonName(), "", func() {
				inputBox(nameSig, locales.CommonName(), locales.AcctNamePlaceholder(), inputOpts{focus: true}).OnChange(func() {
					f.name = nameSig.Peek()
					a.notifyDlg()
				})
			})
			ui.Dynamic(func() {
				a.dlgRev.Get()
				a.langRev.Get()
				l := a.shareLink()
				ui.Column().Style(s.Gap(8)).Children(func() {
					fieldRow(locales.RemoteService(), serviceLabel(core.Account{Provider: l.Provider, Endpoint: l.Endpoint}, l.Region), false)
					fieldRow(locales.AcctCredentials(), credLabel(l.Credentials), false)
					if l.Profile != "" {
						fieldRow(locales.AcctProfile(), l.Profile, false)
					}
					if len(l.Buckets) > 0 {
						fieldRow(locales.AcctBuckets(), strings.Join(l.Buckets, ", "), true)
					}
				})
			})
			ui.Show(func() bool {
				a.dlgRev.Get()
				return a.shareLink().Credentials == core.CredStatic
			}, func() {
				// Labelled like the account form's own key fields, with its
				// placeholders: an example key ID, nothing for the secret.
				formField(locales.LinkShareAccess(), "", func() {
					inputBox(accessSig, locales.LinkShareAccess(), "AKIA…", inputOpts{mono: true}).OnChange(func() {
						f.access = accessSig.Peek()
						a.notifyDlg()
					})
				})
				formField(locales.LinkShareSecret(), "", func() {
					inputBox(secretSig, locales.LinkShareSecret(), "", inputOpts{password: true}).OnChange(func() {
						f.secret = secretSig.Peek()
						a.notifyDlg()
					})
				})
				ui.Show(func() bool {
					a.dlgRev.Get()
					return a.shareLink().HasKeys()
				}, func() {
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
						a.dlgRev.Get()
						// The secret is not shown, only copied.
						l := a.shareLink()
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
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			buttonRow(func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() {
					f.open = false
					openSig.Set(false)
					a.notifyDlg()
				})
				primaryButton(locales.LinkCopy(), false).Disabled(func() bool {
					a.dlgRev.Get()
					return strings.TrimSpace(f.name) == ""
				}).OnClick(func() {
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
	})
}

func (a *app) pasteLinkDialog() {
	c := ui.Current()
	f := &a.links.paste
	openSig := dlgOpenSig(f.open, &f.openSig)
	submit := func() {
		l, err := core.ParseSetupLink(f.text)
		if err != nil {
			f.err = locales.LinkNotSetup()
			a.notifyDlg()
			return
		}
		a.applySetupLink(l)
	}
	ui.Watch(openSig.Get, func(on, _ bool) {
		f.open = on
		if on && !f.seeded {
			f.seeded = true
			if clip := strings.TrimSpace(c.Clipboard().Text()); f.text == "" && clip != "" {
				if _, err := core.ParseSetupLink(clip); err == nil {
					f.text = clip
					a.notifyDlg()
				}
			}
		}
	})
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.LinkPasteTitle()
	}, 480, func() {
		textSig := ui.NewSignal(f.text)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			textSig.Set(f.text)
		})
		mutedText(func() string {
			a.langRev.Get()
			return locales.LinkPasteIntro()
		})
		errText := func() string {
			a.dlgRev.Get()
			return f.err
		}
		formField(locales.LinkPasteLabel(), errText, func() {
			in := inputBox(textSig, locales.LinkPasteLabel(), "pail://account?…", inputOpts{
				focus:     true,
				mono:      true,
				invalidFn: func() bool { return errText() != "" },
			})
			in.OnChange(func() {
				f.text = textSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				submit()
			})
		})
	}, func() {
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			confirmButtons(primaryButton, locales.LinkPasteContinue(), func() bool {
				a.dlgRev.Get()
				return strings.TrimSpace(f.text) == ""
			}, func() {
				f.open = false
				openSig.Set(false)
				a.notifyDlg()
			}, submit)
		})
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
