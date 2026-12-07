package main

import (
	"strings"
	"sync"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type aboutState struct{ open bool }

type keysState struct{ open bool }

var (
	iconOnce   sync.Once
	iconBitmap *ui.Bitmap
)

// appIconBitmap decodes the embedded application icon once.
func appIconBitmap() *ui.Bitmap {
	iconOnce.Do(func() {
		if b, err := ui.DecodeBitmap(appIcon); err == nil {
			iconBitmap = b
		}
	})
	return iconBitmap
}

// aboutDialog shows the icon, the version, the license and the third-party
// notices of what ships inside the app. The header is two lines beside the
// icon: the name and the version, which opens its release notes (and from
// there the repository), then the author and license links.
func (a *app) aboutDialog() {
	dialog(a.aboutOpenSig, func() string {
		a.langRev.Get()
		return locales.AboutTitle()
	}, func() {
		ui.DynamicOn(a.langRev.Get, func(uint64) {
			ui.Row().Style(s.Gap(16), s.Align(s.Center)).Children(func() {
				if b := appIconBitmap(); b != nil {
					ui.Image(b).Style(s.Width(56), s.Height(56), s.Radius(RadiusAbout), s.NoShrink(true))
				} else {
					ui.Icon(icons.Get("database")).Style(s.FontSize(32), s.TextColor(s.Palette.TextMuted))
				}
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					// The version link's text starts 8px inside its hover fill, the
					// gap between it and the name.
					ui.Row().Style(s.Align(s.Baseline)).Children(func() {
						ui.Text("Pail").Style(s.FontSize(sizeTitle), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
						a.versionLink(locales.AboutVersion(version), true)
					})
					// A link's text starts 8px inside its hover fill: -8 puts the
					// first icon on the name's left edge.
					ui.Row().Style(s.Margin(0, 0, 0, -8), s.Align(s.Center)).Children(func() {
						a.authorLink(locales.AboutAuthorLink(authorName))
						a.licenseLink()
					})
				})
			})
			hairline()
			ui.Column().Style(s.Gap(4)).Children(func() {
				sectionLabel(strings.ToUpper(locales.AboutThirdParty()))
				// Each notice links the project and, at the right, its license
				// text; -8 at either end puts the text on the column's edges.
				notice := func(name, url, license, licenseURL string) {
					ui.Row().Key("notice:"+url).Style(s.Height(28), s.Gap(12), s.Align(s.Center)).Children(func() {
						a.link("github", name, locales.AboutOpenNotice(name), url).Style(s.Margin(0, 0, 0, -8), s.Shrink(1), s.MinWidth(0))
						ui.Spacer()
						linkButton(icons.Get("scale"), license, locales.AboutOpenLicense(), true).Style(s.Margin(0, -8, 0, 0), s.NoShrink(true)).
							OnClick(func() { a.openExternal(licenseURL) })
					})
				}
				ui.Column().Children(func() {
					notice(locales.AboutMygo(), mygoURL, locales.AboutLicense(), mygoLicenseURL)
					notice(locales.AboutLucide(), lucideURL, locales.AboutLicenseIsc(), lucideLicenseURL)
					notice(locales.AboutInter(), interURL, locales.AboutLicenseOfl(), interLicenseURL)
				})
			})
		})
	}, func() {
		ui.DynamicOn(a.langRev.Get, func(uint64) {
			buttonRow(func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() {
					a.setAboutOpen(false)
				})
			})
		})
	})
}

// Where the About links go: Pail's license, and each third-party project's
// repository and license file on its default branch.
const (
	licenseURL       = repoURL + "/blob/master/LICENSE"
	mygoURL          = "https://github.com/egoist/mygo"
	mygoLicenseURL   = mygoURL + "/blob/main/LICENSE"
	lucideURL        = "https://github.com/lucide-icons/lucide"
	lucideLicenseURL = lucideURL + "/blob/main/LICENSE"
	interURL         = "https://github.com/rsms/inter"
	interLicenseURL  = interURL + "/blob/master/LICENSE.txt"
)

// releaseURL is the release page of the running version; a build without a
// version stamp ("dev") has none and gets the list of releases.
func releaseURL() string {
	if version == "" || version == "dev" {
		return repoURL + "/releases"
	}
	return repoURL + "/releases/tag/v" + strings.TrimPrefix(version, "v")
}

// link is a text button that opens url in the browser. The Lucide icon says
// what is behind it (a website, a repository, a release, a license) rather
// than repeating that it opens externally; the tooltip says where it goes.
func (a *app) link(icon, text, tip, url string) ui.Element {
	return linkButton(icons.Get(icon), text, tip, false).OnClick(func() { a.openExternal(url) })
}

// versionLink is the button that opens the release notes of this version;
// quiet draws it as secondary text, beside the name in the About dialog.
func (a *app) versionLink(text string, quiet bool) ui.Element {
	return linkButton(icons.Get("tag"), text, locales.AboutOpenRelease(), quiet).OnClick(func() { a.openExternal(releaseURL()) })
}

// authorLink is the button that opens the author's website; text is what it shows.
func (a *app) authorLink(text string) ui.Element {
	return a.link("globe", text, locales.AboutOpenAuthor(), authorURL).Label(authorName)
}

// repoLink is the button that opens the repository.
func (a *app) repoLink() ui.Element {
	return a.link("github", strings.TrimPrefix(repoURL, "https://"), locales.AboutOpenProject(), repoURL).
		Label(locales.AboutProjectPage())
}

// licenseLink is the button that opens the license text.
func (a *app) licenseLink() ui.Element {
	return a.link("scale", locales.AboutLicense(), locales.AboutOpenLicense(), licenseURL)
}

// aboutSection is the "About" block at the end of Settings: version, author,
// repository and license, each a link: the release of this version, the
// author's website, the repository and the license text.
func (a *app) aboutSection() {
	// A ghost button's text starts and ends 8px inside its hover fill: the
	// negative margin puts it on the edge the other rows' values end on.
	a.settingsGroup("about", func() {
		a.settingsCard(func() {
			a.settingsRow(locales.AboutVersionLabel(), "", func() {
				a.versionLink(version, false).Style(s.Margin(0, -8, 0, 0))
			})
			a.settingsRow(locales.AboutAuthor(), "", func() {
				a.authorLink(authorName).Style(s.Margin(0, -8, 0, 0))
			})
			a.settingsRow(locales.AboutRepository(), "", func() {
				a.repoLink().Style(s.Margin(0, -8, 0, 0))
			})
			a.settingsRow(locales.AboutLicenseLabel(), "", func() {
				a.licenseLink().Style(s.Margin(0, -8, 0, 0))
			})
		})
	})
}

// keysDialog lists the shortcuts of the command table by heading.
func (a *app) keysDialog() {
	dialogW(a.keysOpenSig, func() string {
		a.langRev.Get()
		return locales.KeysTitle()
	}, 480, func() {
		ui.DynamicOn(a.langRev.Get, func(uint64) {
			for _, g := range paletteGroups {
				var rows []*command
				for i := range a.commands {
					if cmd := &a.commands[i]; cmd.Group == g && len(cmd.Chords) > 0 {
						rows = append(rows, cmd)
					}
				}
				if len(rows) == 0 {
					continue
				}
				ui.Column().Key("keys:" + g).Style(s.Gap(6)).Children(func() {
					sectionLabel(strings.ToUpper(groupName(locales.In(i18n.Locale()), g)))
					hairline()
					for _, cmd := range rows {
						var names []string
						for _, ch := range cmd.Chords {
							names = append(names, ch.String())
						}
						ui.Row().Key(cmd.ID).Style(s.Height(24), s.Gap(12), s.Align(s.Center)).Children(func() {
							ui.Text(strings.TrimSuffix(cmd.text(), "…")).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							ui.Text(strings.Join(names, "  ·  ")).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
						})
					}
				})
			}
		})
	}, func() {
		ui.DynamicOn(a.langRev.Get, func(uint64) {
			buttonRow(func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() {
					a.setKeysOpen(false)
				})
			})
		})
	})
}
