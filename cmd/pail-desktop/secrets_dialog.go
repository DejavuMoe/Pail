package main

import (
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// secretsState is the "Manage secrets" dialog: the references that upload
// rules use for SSE-C keys and ZIP passwords. Values go to the keyring and are
// never shown again.
type secretsState struct {
	open        bool
	openSig     *ui.Signal[bool]
	name, value string
	err         string
	busy        bool
}

func (a *app) openSecrets() {
	sig := ensureSig(&a.tl.secrets.openSig, false)
	a.tl.secrets = secretsState{open: true, openSig: sig}
	sig.Set(true)
	a.notifyDlg()
}

func (a *app) secretAdd() {
	s := &a.tl.secrets
	name := strings.TrimSpace(s.name)
	switch {
	case s.busy:
		return
	case name == "":
		s.err = locales.SecretsEnterName()
		a.notifyDlg()
		return
	case s.value == "":
		s.err = locales.SecretsEnterValue()
		a.notifyDlg()
		return
	}
	value := s.value
	s.busy, s.err = true, ""
	a.notifyDlg()
	a.bg(func() func() {
		err := a.svc.SetSecret(name, value)
		return func() {
			s.busy = false
			if err != nil {
				s.err = a.noteErr(err, "secret", func() {
					if s.open && s.name == name && s.value == value {
						a.secretAdd()
					}
				})
				a.notifyDlg()
				return
			}
			s.name, s.value = "", ""
			a.notifyDlg()
			a.toast(locales.SecretsSaved(name))
		}
	})
}

func (a *app) secretAskDelete(name string) {
	a.confirm = confirmState{
		open: true, title: locales.SecretsDeleteTitle(),
		rows:    []KV{{locales.SecretsRowSecret(), name}},
		message: locales.SecretsDeleteMessage(),
		action:  locales.CommonDelete(), danger: true,
		run: func() {
			s := &a.tl.secrets
			a.bg(func() func() {
				err := a.svc.DeleteSecret(name)
				return func() {
					if err != nil {
						s.err = humanError(err)
						a.notifyDlg()
						return
					}
					a.notifyDlg()
					a.toast(locales.SecretsDeleted(name))
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

func (a *app) secretsDialog() {
	s := &a.tl.secrets
	openSig := dlgOpenSig(s.open, &s.openSig)
	ui.Watch(openSig.Get, func(on, _ bool) { s.open = on })
	dialog(openSig, func() string {
		a.langRev.Get()
		return locales.SecretsTitle()
	}, func() {
		nameSig := ui.NewSignal(s.name)
		valSig := ui.NewSignal(s.value)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			nameSig.Set(s.name)
			valSig.Set(s.value)
		})
		well(ui.Column().Style(style.Gap(2), style.Padding(8, 10), style.MaxHeight(168))).Children(func() {
			ui.Dynamic(func() {
				a.dlgRev.Get()
				a.langRev.Get()
				refs := a.svc.SecretRefs()
				if len(refs) == 0 {
					ui.Text(locales.SecretsNone()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
					return
				}
				ui.ScrollView().Style(style.MaxHeight(152)).ScrollbarInsets(style.Pad(0, 0, 0, 0)).Children(func() {
					ui.Column().Style(style.Padding(0, scrollGutter, 0, 0)).Children(func() {
						for i, r := range refs {
							ref := r
							ui.Row().Key("sref:"+strconv.Itoa(i)).Style(style.Height(controlH), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Icon(icons.Get("key-round")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
								mono(ui.Text(ref).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)))
								iconButton(icons.Get("trash-2"), locales.SecretsDeleteLabel(ref)).OnClick(func() {
									a.secretAskDelete(ref)
								})
							})
						}
					})
				})
			})
		})
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
					in := inputBox(nameSig, locales.SecretsNameLabel(), locales.CommonName(), inputOpts{
						mono: true,
						invalidFn: func() bool {
							a.dlgRev.Get()
							return s.err != "" && strings.TrimSpace(nameSig.Get()) == ""
						},
					})
					in.OnChange(func() {
						s.name = nameSig.Peek()
						s.err = ""
						a.notifyDlg()
					})
				})
				ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
					in := inputBox(valSig, locales.SecretsValueLabel(), locales.CommonValue(), inputOpts{password: true})
					in.OnChange(func() {
						s.value = valSig.Peek()
						s.err = ""
						a.notifyDlg()
					})
					in.OnSubmit(func() {
						a.secretAdd()
					})
				})
				secondaryButton(locales.CommonAdd(), false).Disabled(func() bool {
					a.dlgRev.Get()
					return s.busy
				}).OnClick(func() {
					a.secretAdd()
				})
			})
			ui.Show(func() bool {
				a.dlgRev.Get()
				return s.err != ""
			}, func() {
				ui.Text(func() string {
					a.dlgRev.Get()
					return s.err
				}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
			})
		})
	}, func() {
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			buttonRow(func() {
				primaryButton(locales.CommonDone(), false).OnClick(func() {
					s.open = false
					openSig.Set(false)
					a.notifyDlg()
				})
			})
		})
	})
}
