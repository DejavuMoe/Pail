package main

import (
	"strconv"
	"strings"
	"time"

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
	f := &a.sf.proxy
	f.tried, f.err = true, ""
	if f.busy || f.problem() != core.ProxyOK {
		a.notifyTool()
		return
	}
	p := f.settings()
	var pw *string
	if f.pass != "" {
		v := f.pass
		pw = &v
	}
	f.busy = true
	a.notifyTool()
	a.bg(func() func() {
		err := a.svc.SaveProxy(p, pw)
		return func() {
			f := &a.sf.proxy
			f.busy = false
			if err != nil {
				f.err = locales.SettingsErrSave(humanError(err))
				a.notifyTool()
				return
			}
			*f = proxyFormOf(a.svc.Settings().Proxy) // the cleaned form that was saved
			if a.sf.saved == nil {
				a.sf.saved = map[string]time.Time{}
			}
			a.sf.saved["proxy"] = time.Now()
			a.notifyTool()
		}
	})
}

// networkSection is the Network section: protocol, host and port, and the
// optional user name and password.
func (a *app) networkSection() {
	http2Sig := ensureSig(&a.sf.http2Sig, a.sf.http2)
	a.settingsGroup("network", func() {
		a.settingsCard(func() { a.proxyRows() })
		a.settingsCard(func() {
			a.settingsRowHelp(locales.SettingsHttp2(), locales.SettingsHttp2Help(), func() string {
				a.toolRev.Get()
				return a.sf.errs["http2"]
			}, func() {
				a.savedMark("http2")
				switchControl(http2Sig, locales.SettingsHttp2()).OnChange(func() {
					on := http2Sig.Peek()
					a.sf.http2 = on
					a.setHTTP2(on)
				})
			})
		})
	})
}

// proxyRows are the rows of the Network card.
func (a *app) proxyRows() {
	init := a.sf.proxy
	schemeSig := ui.NewSignal(init.scheme)
	hostSig := ui.NewSignal(init.host)
	portSig := ui.NewSignal(init.port)
	userSig := ui.NewSignal(init.user)
	passSig := ui.NewSignal(init.pass)
	proxyRev := revSig()

	ui.Watch(a.toolRev.Get, func(_, _ uint64) {
		f := &a.sf.proxy
		schemeSig.Set(f.scheme)
		hostSig.Set(f.host)
		portSig.Set(f.port)
		userSig.Set(f.user)
		passSig.Set(f.pass)
		bumpRev(proxyRev)
	})

	problemMemo := ui.NewMemo(func() core.ProxyProblem {
		proxyRev.Get()
		a.toolRev.Get()
		if !a.sf.proxy.tried {
			return core.ProxyOK
		}
		return a.sf.proxy.problem()
	})
	differsMemo := ui.NewMemo(func() bool {
		proxyRev.Get()
		a.toolRev.Get()
		return a.sf.proxy.differs(a.svc.Settings().Proxy)
	})
	addrErrFn := func() string {
		a.langRev.Get()
		pr := problemMemo.Get()
		switch pr {
		case core.ProxyHostMissing, core.ProxyHostInvalid, core.ProxyPortInvalid:
			return proxyProblemText(pr)
		}
		return ""
	}
	userErrFn := func() string {
		a.langRev.Get()
		pr := problemMemo.Get()
		switch pr {
		case core.ProxyUserMissing, core.ProxyUserInvalid:
			return proxyProblemText(pr)
		}
		return ""
	}

	a.settingsRowHelp(locales.SettingsProxy(), locales.SettingsProxyHelp(), "", func() {
		a.savedMark("proxy")
		selectBox(locales.SettingsProxyProtocol(), schemeSig, proxyChoices(), settingsSelW).OnChange(func() {
			a.sf.proxy.scheme = schemeSig.Peek()
			a.sf.proxy.tried, a.sf.proxy.err = false, ""
			bumpRev(proxyRev)
		})
	})

	ui.Show(func() bool { return schemeSig.Get() != "" }, func() {
		a.settingsRow(locales.SettingsProxyAddress(), addrErrFn, func() {
			ui.Box().Style(s.Basis(settingsWideW-96-8), s.Shrink(1), s.MinWidth(120)).Children(func() {
				in := inputBox(hostSig, locales.SettingsProxyHost(), locales.SettingsProxyHost(), inputOpts{
					invalidFn: func() bool {
						pr := problemMemo.Get()
						return pr == core.ProxyHostMissing || pr == core.ProxyHostInvalid
					},
				})
				in.OnChange(func() {
					a.sf.proxy.host = hostSig.Peek()
					bumpRev(proxyRev)
				})
				in.OnSubmit(func() { a.applyProxy() })
				in.Style(s.When(func() bool { return hostSig.Get() != "" }, s.Font("monospace")))
			})
			in := inputBox(portSig, locales.SettingsProxyPort(), locales.SettingsProxyPort(), inputOpts{
				width: 96,
				invalidFn: func() bool {
					return problemMemo.Get() == core.ProxyPortInvalid
				},
			})
			in.OnChange(func() {
				a.sf.proxy.port = portSig.Peek()
				bumpRev(proxyRev)
			})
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
			in.OnChange(func() {
				a.sf.proxy.user = userSig.Peek()
				bumpRev(proxyRev)
			})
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
				a.toolRev.Get()
				a.langRev.Get()
				saved := a.svc.Settings().Proxy
				if saved.HasPassword && passSig.Get() == "" && strings.TrimSpace(userSig.Get()) == saved.Username {
					return locales.SettingsProxyPasswordSaved()
				}
				return ""
			})
			in.OnChange(func() {
				a.sf.proxy.pass = passSig.Peek()
				bumpRev(proxyRev)
			})
			in.OnSubmit(func() { a.applyProxy() })
		})
	})

	ui.Show(differsMemo, func() {
		a.settingsActions("proxy-apply", func() {
			primaryButton(locales.SettingsProxyApply(), false).
				Disabled(func() bool {
					a.toolRev.Get()
					return a.sf.proxy.busy
				}).
				OnClick(func() {
					a.applyProxy()
				})
			ui.Show(func() bool {
				a.toolRev.Get()
				return a.sf.proxy.err != ""
			}, func() {
				ui.Text(func() string {
					a.toolRev.Get()
					return a.sf.proxy.err
				}).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			})
		})
	})
}
