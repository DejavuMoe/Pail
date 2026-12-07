package main

import (
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The Network section of Settings: the proxy server. Its fields only mean
// something together (a protocol without a host is no proxy), so unlike the
// other settings they are saved by one Apply button, not as each changes.
// Choosing "From environment" and applying removes the proxy and its password.

// proxyForm is what the Network section edits: text fields, so that a
// half-typed port never snaps back, and the state of the last Apply.
type proxyForm struct {
	scheme, host, port, user, pass string
	tried                          bool   // Apply was pressed: the problems show
	busy                           bool   // the save is running
	err                            string // the save failed: why
}

func proxyFormOf(p core.ProxySettings) proxyForm {
	f := proxyForm{scheme: p.Scheme, host: p.Host, user: p.Username}
	if p.Port > 0 {
		f.port = strconv.Itoa(p.Port)
	}
	return f
}

// settings is the proxy the fields describe. A port that is not a number is 0,
// which Problem reports.
func (f *proxyForm) settings() core.ProxySettings {
	port, _ := strconv.Atoi(strings.TrimSpace(f.port))
	return core.ProxySettings{Scheme: f.scheme, Host: f.host, Port: port, Username: f.user}
}

// problem is what keeps the fields from being applied.
func (f *proxyForm) problem() core.ProxyProblem { return f.settings().Problem(f.pass != "") }

// differs reports whether Apply would change something: another proxy than the
// saved one, or a password typed.
func (f *proxyForm) differs(saved core.ProxySettings) bool {
	if f.scheme == "" {
		return saved.Scheme != ""
	}
	d := f.settings()
	return d.Scheme != saved.Scheme || strings.Trim(strings.TrimSpace(d.Host), "[]") != saved.Host ||
		d.Port != saved.Port || strings.TrimSpace(d.Username) != saved.Username || f.pass != ""
}

// proxyChoices are the protocols; "" follows the environment. HTTP, HTTPS and
// SOCKS5 are protocol names and stay as they are in every language.
func proxyChoices() []choice {
	return []choice{
		{"", locales.SettingsProxyEnv()},
		{core.ProxyHTTP, "HTTP"},
		{core.ProxyHTTPS, "HTTPS"},
		{core.ProxySOCKS5, "SOCKS5"},
	}
}

// proxyProblemText says a problem in the language shown now.
func proxyProblemText(p core.ProxyProblem) string {
	switch p {
	case core.ProxyHostMissing:
		return locales.SettingsProxyErrHostMissing()
	case core.ProxyHostInvalid:
		return locales.SettingsProxyErrHost()
	case core.ProxyPortInvalid:
		return locales.SettingsProxyErrPort()
	case core.ProxyUserMissing:
		return locales.SettingsProxyErrUser()
	case core.ProxyUserInvalid:
		return locales.SettingsProxyErrUserChars()
	}
	return ""
}

// applyProxy saves the fields. A problem shows under its field and nothing is
// written; a failed save is explained under the button and the fields stay.
func (a *app) applyProxy() {
	st := a.sf.st()
	st.Update(func(s *settingsState) { s.proxy.tried, s.proxy.err = true, "" })
	f := st.Peek().proxy
	if f.busy || f.problem() != core.ProxyOK {
		return
	}
	p := f.settings()
	var pw *string
	if f.pass != "" {
		v := f.pass
		pw = &v
	}
	st.Update(func(s *settingsState) { s.proxy.busy = true })
	a.bg(func() func() {
		err := a.svc.SaveProxy(p, pw)
		return func() {
			if err != nil {
				msg := locales.SettingsErrSave(humanError(err))
				st.Update(func(s *settingsState) { s.proxy.busy, s.proxy.err = false, msg })
				return
			}
			saved := a.svc.Settings().Proxy
			st.Update(func(s *settingsState) {
				s.proxy = proxyFormOf(saved) // the cleaned form that was saved
				s.savedProxy = saved
				s.markSaved("proxy")
			})
		}
	})
}

// networkSection is the Network section: protocol, host and port, and the
// optional user name and password.
func (a *app) networkSection() {
	st := a.sf.st()
	http2Sig := storeSig(st, func(s *settingsState) *bool { return &s.http2 })
	a.settingsGroup("network", func() {
		a.settingsCard(func() { a.proxyRows() })
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsHttp2(), locales.SettingsHttp2Help(), a.sfErr("http2"), func() {
				a.savedMark("http2")
				switchControl(http2Sig, locales.SettingsHttp2()).OnChange(func() {
					a.setHTTP2(http2Sig.Peek())
				})
			})
		})
	})
}

// proxyRows are the rows of the Network card.
func (a *app) proxyRows() {
	st := a.sf.st()
	scheme := func(s *settingsState) *string { return &s.proxy.scheme }
	host := func(s *settingsState) *string { return &s.proxy.host }
	port := func(s *settingsState) *string { return &s.proxy.port }
	user := func(s *settingsState) *string { return &s.proxy.user }
	pass := func(s *settingsState) *string { return &s.proxy.pass }
	schemeSig, hostSig, portSig := storeSig(st, scheme), storeSig(st, host), storeSig(st, port)
	userSig, passSig := storeSig(st, user), storeSig(st, pass)

	problemMemo := st.Select(func(s *settingsState) core.ProxyProblem {
		if !s.proxy.tried {
			return core.ProxyOK
		}
		return s.proxy.problem()
	})
	differsMemo := st.Select(func(s *settingsState) bool { return s.proxy.differs(s.savedProxy) })
	// The placeholder says a password is saved while the user name is the one it
	// was saved for and none is typed.
	savedPass := st.Select(func(s *settingsState) bool {
		return s.savedProxy.HasPassword && s.proxy.pass == "" && strings.TrimSpace(s.proxy.user) == s.savedProxy.Username
	})
	busy := st.Select(func(s *settingsState) bool { return s.proxy.busy })
	applyErr := st.Select(func(s *settingsState) string { return s.proxy.err })
	addrErrFn := func() string {
		pr := problemMemo.Get()
		switch pr {
		case core.ProxyHostMissing, core.ProxyHostInvalid, core.ProxyPortInvalid:
			return proxyProblemText(pr)
		}
		return ""
	}
	userErrFn := func() string {
		pr := problemMemo.Get()
		switch pr {
		case core.ProxyUserMissing, core.ProxyUserInvalid:
			return proxyProblemText(pr)
		}
		return ""
	}

	a.settingsRowHelp(locales.SettingsProxy(), locales.SettingsProxyHelp(), "", func() {
		a.savedMark("proxy")
		selectBox(locales.SettingsProxyProtocol(), schemeSig, proxyChoices(), settingsSelW).OnChange(
			storeSet(st, schemeSig, scheme, func(s *settingsState) { s.proxy.tried, s.proxy.err = false, "" }))
	})

	ui.Show(func() bool { return schemeSig.Get() != "" }, func() {
		a.settingsRow(locales.SettingsProxyAddress(), addrErrFn, func() {
			ui.Box().Style(s.Basis(settingsWideW-96-8), s.Shrink(1), s.MinWidth(120)).Children(func() {
				label := locales.SettingsProxyHost() // said once, shown twice: both follow the language
				in := inputBox(hostSig, label, label, inputOpts{
					invalidFn: func() bool {
						pr := problemMemo.Get()
						return pr == core.ProxyHostMissing || pr == core.ProxyHostInvalid
					},
				})
				in.OnChange(storeSet(st, hostSig, host, nil))
				in.OnSubmit(func() { a.applyProxy() })
				in.Style(s.When(func() bool { return hostSig.Get() != "" }, s.Font("monospace")))
			})
			label := locales.SettingsProxyPort() // said once, shown twice: both follow the language
			in := inputBox(portSig, label, label, inputOpts{
				width: 96,
				invalidFn: func() bool {
					return problemMemo.Get() == core.ProxyPortInvalid
				},
			})
			in.OnChange(storeSet(st, portSig, port, nil))
			in.OnSubmit(func() { a.applyProxy() })
			in.Style(s.When(func() bool { return portSig.Get() != "" }, s.Font("monospace")))
		})
		a.settingsRow(locales.SettingsProxyUser(), userErrFn, func() {
			in := inputBox(userSig, locales.SettingsProxyUser(), "", inputOpts{
				width: settingsSelW,
				invalidFn: func() bool {
					return problemMemo.Get() == core.ProxyUserInvalid
				},
			})
			in.OnChange(storeSet(st, userSig, user, nil))
			in.OnSubmit(func() { a.applyProxy() })
		})
		a.settingsRow(locales.SettingsProxyPassword(), "", func() {
			in := inputBox(passSig, locales.SettingsProxyPassword(), "", inputOpts{
				width:    settingsSelW,
				password: true,
				invalidFn: func() bool {
					return problemMemo.Get() == core.ProxyUserMissing
				},
			})
			in.Placeholder(func() string {
				if savedPass.Get() {
					return locales.SettingsProxyPasswordSaved()
				}
				return ""
			})
			in.OnChange(storeSet(st, passSig, pass, nil))
			in.OnSubmit(func() { a.applyProxy() })
		})
	})

	ui.Show(differsMemo, func() {
		a.settingsActions("proxy-apply", func() {
			primaryButton(locales.SettingsProxyApply(), false).
				Disabled(busy.Get).
				OnClick(func() {
					a.applyProxy()
				})
			ui.Show(func() bool { return applyErr.Get() != "" }, func() {
				ui.Text(applyErr.Get).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			})
		})
	})
}
