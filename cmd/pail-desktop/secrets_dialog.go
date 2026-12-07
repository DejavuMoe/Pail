package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// secretsState is the "Manage secrets" dialog: the references that upload
// rules use for SSE-C keys and ZIP passwords. Values go to the keyring and are
// never shown again. open and openSig are what mgmt.go keeps in step with the
// dialog flags; the form is the store.
type secretsState struct {
	openFlag
	form *ui.Store[secretsForm]
}

// secretsForm is one opening of the dialog.
type secretsForm struct {
	id          int
	refs        []string // the references the keyring holds
	name, value string
	err         string
	busy        bool
}

// st is the dialog's form store (made on first use).
func (s *secretsState) st() *ui.Store[secretsForm] {
	if s.form == nil {
		s.form = ui.NewStore(secretsForm{})
	}
	return s.form
}

func (a *app) openSecrets() {
	s := &a.tl.secrets
	s.st().Set(secretsForm{id: nextFormID(), refs: a.svc.SecretRefs()})
	s.setOpen(true)
}

// secretsRefresh reads the references again, after one was added or removed.
func (a *app) secretsRefresh() {
	refs := a.svc.SecretRefs()
	a.tl.secrets.st().Update(func(f *secretsForm) { f.refs = refs })
}

func (a *app) secretAdd() {
	st := a.tl.secrets.st()
	f := st.Peek()
	name := strings.TrimSpace(f.name)
	fail := func(msg string) { st.Update(func(f *secretsForm) { f.err = msg }) }
	switch {
	case f.busy:
		return
	case name == "":
		fail(locales.SecretsEnterName())
		return
	case f.value == "":
		fail(locales.SecretsEnterValue())
		return
	}
	id, value := f.id, f.value
	st.Update(func(f *secretsForm) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		err := a.svc.SetSecret(name, value)
		return func() {
			// The keyring took the secret (or refused it) whichever form is up;
			// only the form that asked is told, and the dialog's list is read
			// again either way.
			mine := st.Peek().id == id
			if err != nil {
				msg := a.noteErr(err, "secret", func() {
					cur := st.Peek()
					if a.tl.secrets.open && cur.id == id && cur.name == f.name && cur.value == value {
						a.secretAdd()
					}
				})
				if mine {
					st.Update(func(f *secretsForm) { f.busy, f.err = false, msg })
				} else {
					a.toast(msg)
				}
				return
			}
			a.secretsRefresh()
			if mine {
				st.Update(func(f *secretsForm) { f.busy, f.name, f.value = false, "", "" })
			}
			a.toast(locales.SecretsSaved(name))
		}
	})
}

func (a *app) secretAskDelete(name string) {
	id := a.tl.secrets.st().Peek().id
	a.confirm = confirmState{
		open: true, title: locales.SecretsDeleteTitle(),
		rows:    []KV{{locales.SecretsRowSecret(), name}},
		message: locales.SecretsDeleteMessage(),
		action:  locales.CommonDelete(), danger: true,
		run: func() {
			st := a.tl.secrets.st()
			a.bg(func() func() {
				err := a.svc.DeleteSecret(name)
				return func() {
					if err != nil {
						if st.Peek().id == id {
							msg := humanError(err)
							st.Update(func(f *secretsForm) { f.err = msg })
						} else {
							a.toast(humanError(err))
						}
						return
					}
					a.secretsRefresh()
					a.toast(locales.SecretsDeleted(name))
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

func (a *app) secretsDialog() {
	s := &a.tl.secrets
	st := s.st()
	openSig := s.sig()
	ui.Watch(openSig.Get, func(on, _ bool) { s.open = on })
	dialog(openSig, func() string {
		return locales.SecretsTitle()
	}, func() {
		nameSig := storeSig(st, func(f *secretsForm) *string { return &f.name })
		valSig := storeSig(st, func(f *secretsForm) *string { return &f.value })
		refs := st.SelectFunc(func(f *secretsForm) []string { return f.refs }, slices.Equal)
		errMsg := st.Select(func(f *secretsForm) string { return f.err })
		busy := st.Select(func(f *secretsForm) bool { return f.busy })
		well(ui.Column().Style(style.Gap(2), style.Padding(8, 10), style.MaxHeight(168))).Children(func() {
			ui.Dynamic(func() {
				refs := refs.Get()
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
							return errMsg.Get() != "" && strings.TrimSpace(nameSig.Get()) == ""
						},
					})
					in.OnChange(storeSet(st, nameSig, func(f *secretsForm) *string { return &f.name }, func(f *secretsForm) { f.err = "" }))
				})
				ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
					in := inputBox(valSig, locales.SecretsValueLabel(), locales.CommonValue(), inputOpts{password: true})
					in.OnChange(storeSet(st, valSig, func(f *secretsForm) *string { return &f.value }, func(f *secretsForm) { f.err = "" }))
					in.OnSubmit(func() {
						a.secretAdd()
					})
				})
				secondaryButton(locales.CommonAdd(), false).Disabled(busy.Get).OnClick(func() {
					a.secretAdd()
				})
			})
			ui.Show(func() bool { return errMsg.Get() != "" }, func() {
				ui.Text(errMsg.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Danger))
			})
		})
	}, func() {
		buttonRow(func() {
			primaryButton(locales.CommonDone(), false).OnClick(func() {
				s.setOpen(false)
			})
		})
	})
}
