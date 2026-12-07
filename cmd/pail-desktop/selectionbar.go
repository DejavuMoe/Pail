package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// selBarH is the height of the selection bar.
const selBarH = 36

// selBarCommands are the commands the selection bar offers, before its "more"
// menu, which is the table's context menu.
var selBarCommands = []string{"download", "copy", "cut", "delete"}

// selectionBar is the 36px bar under the object table while two or more rows
// are chosen: what is chosen, the commands that act on it and Clear selection.
// One chosen row has the toolbar and the inspector, so a click on a row never
// changes the table's height.
func (a *app) selectionBar() {
	shown := ui.NewMemo(func() bool {
		return a.selectedCount() >= 2
	})
	ui.Show(shown, func() {
		ui.Row().Key("selbar").Style(
			s.Height(selBarH), s.NoShrink(true), s.MinWidth(0), s.Padding(0, 12), s.Gap(6), s.Align(s.Center),
			s.Background(s.Palette.Background),
			s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0),
		).Label(func() string {
			a.langRev.Get()
			return locales.SelbarLabel()
		}).Children(func() {
			dot := func() {
				ui.Text("·").Style(
					s.FontSize(sizeSecondary),
					fgTok(func(k tokens) s.Color { return k.TextSubtle }),
					s.NoShrink(true),
				)
			}
			// The summary gives way to the buttons: its parts shorten with an
			// ellipsis, the buttons keep their size.
			ui.Row().Style(s.Gap(6), s.Shrink(1), s.MinWidth(0), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					a.langRev.Get()
					return locales.SelbarSelected(a.selectedCount())
				}).Key("n").Style(
					s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
				dot()
				ui.Text(func() string {
					_, _, bytes := a.selectedInfo()
					return humanBytes(bytes)
				}).Key("size").Style(
					s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
				ui.Show(func() bool {
					folders, _, _ := a.selectedInfo()
					return folders > 0
				}, func() {
					dot()
					mutedText(func() string {
						a.langRev.Get()
						folders, _, _ := a.selectedInfo()
						return locales.SelbarFolders(folders)
					}).Style(s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				})
				ui.Show(a.loadingSig, func() {
					dot()
					subtleText(func() string {
						a.langRev.Get()
						return locales.SelbarLoading()
					}).Style(s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				})
			})
			ui.Box().Style(s.Width(6), s.NoShrink(true))
			type barKey struct {
				named bool
				lang  uint64
			}
			// The commands show their names while the table has room for all its
			// columns; narrower, their icons alone, with the names as tooltips.
			ui.DynamicOn(func() barKey {
				return barKey{named: a.layout().colTier == 0, lang: a.langRev.Get()}
			}, func(bk barKey) {
				for _, id := range selBarCommands {
					a.commandButton(id, bk.named, "selbar").Style(s.NoShrink(true))
				}
				more := ghostButton(icons.Get("ellipsis"), "", locales.MenuObjectActions(), false).
					Label(locales.MenuObjectActions()).Style(s.NoShrink(true))
				a.buttonMenu(more, "selbar", locales.MenuObjectActions(), a.buildMenu)
			})
			ui.Spacer()
			ui.DynamicOn(func() barKey {
				return barKey{named: a.layout().colTier == 0, lang: a.langRev.Get()}
			}, func(bk barKey) {
				a.commandButton("selectnone", bk.named, "selbar").Style(s.NoShrink(true))
			})
		})
	})
}
