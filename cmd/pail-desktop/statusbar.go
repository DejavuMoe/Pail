package main

import (
	"fmt"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// statusBar is the one-line summary under the window.
func (a *app) statusBar() {
	ui.Row().Style(
		style.Height(statusBarH), style.Padding(0, 16), style.Gap(6),
		style.Align(style.Center), style.Overflow(style.Clip),
		bgTok(func(k tokens) style.Color { return k.Sidebar }),
		style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		dot := func() {
			ui.Text("·").Style(
				style.FontSize(sizeSecondary),
				fgTok(func(k tokens) style.Color { return k.TextSubtle }),
			)
		}
		// The left side is about the folder only: the account is in the sidebar's
		// switcher and the region in the inspector. Tool views leave it empty.
		ui.Show(func() bool { return a.toolSig.Get() == "" }, func() {
			a.statusBrowse(dot)
		})
		ui.Spacer()
		a.tookIndicator()
		a.lockIndicator()
		showTransfers := ui.NewMemo(func() bool {
			a.accountsSig.Get()
			a.accountIDSig.Get()
			a.tasksRev.Get()
			return a.hasAccount() || len(a.tasks) > 0
		})
		ui.Show(showTransfers, func() {
			a.transferCounts()
		})
	})
}

// transferCounts is the running uploads and downloads at the right end of the
// bar, as one small button that shows or hides the transfers panel (the
// "transfers" command). It is the way to the panel while no task shows its
// strip (transfersBar).
func (a *app) transferCounts() {
	cmd := a.cmd("transfers")
	b := ui.ButtonBase().Key("transfers").
		Label(func() string {
			a.langRev.Get()
			return cmd.text()
		}).
		Tooltip(func() string {
			a.langRev.Get()
			return cmd.tooltip()
		}).
		Expanded(a.transfersOpenSig).
		Style(
			style.Height(20), style.Padding(0, 6), style.Gap(6),
			style.Radius(RadiusKeycap), style.Align(style.Center),
			style.Hover(style.Background(style.Palette.SurfaceHover)),
			style.Pressed(style.Background(style.Palette.SurfacePressed)),
		)
	b.Children(func() {
		ui.Row().Key(0).Style(style.Gap(3), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Get("arrow-up")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			ui.Text(func() string {
				a.tasksRev.Get()
				return fmt.Sprint(a.tv.up)
			}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
		})
		ui.Row().Key(1).Style(style.Gap(3), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Get("arrow-down")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			ui.Text(func() string {
				a.tasksRev.Get()
				return fmt.Sprint(a.tv.down)
			}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
		})
	})
	b.OnClick(func() {
		a.run("transfers", "statusbar")
	})
}

// tookIndicator shows how long the last finished operation took, left of the
// transfer counts; hovering it says which operation that was, and clicking it
// opens the list of recent operations. Nothing shows before the first operation
// has finished. When only operations that failed or were canceled are on the
// list (the last success went with an account switch, or there was none), the
// timer shows without a time.
func (a *app) tookIndicator() {
	hasOps := ui.NewMemo(func() bool {
		a.opsRev.Get()
		return a.took.what != "" || len(a.ops) > 0
	})
	ui.Watch(hasOps.Get, func(on, _ bool) {
		if !on && a.opsOpen {
			a.setOpsOpen(false)
		}
	})
	ui.Show(hasOps, func() {
		tipMemo := ui.NewMemo(func() string {
			a.opsRev.Get()
			a.langRev.Get()
			if a.took.what != "" {
				return a.took.tip()
			}
			return locales.RecentOpsTitle()
		})
		textMemo := ui.NewMemo(func() string {
			a.opsRev.Get()
			if a.took.what != "" {
				return humanDuration(a.took.d)
			}
			return ""
		})
		b := ui.ButtonBase().Key("took").
			Label(tipMemo).
			Tooltip(func() string {
				a.langRev.Get()
				return tipMemo.Get() + " · " + locales.StatusbarRecentHint()
			}).
			Expanded(a.opsOpenSig).
			Style(
				style.Height(20), style.Padding(0, 6), style.Gap(3),
				style.Radius(RadiusKeycap), style.Align(style.Center),
				style.Hover(style.Background(style.Palette.SurfaceHover)),
				style.When(a.opsOpenSig, style.Background(style.Palette.SurfacePressed)),
			)
		b.Children(func() {
			ui.Icon(icons.Get("history")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			ui.Show(func() bool { return textMemo.Get() != "" }, func() {
				countText("took", textMemo, style.Palette.TextMuted)
			})
		})
		b.OnClick(func() {
			a.setOpsOpen(!a.opsOpen)
		})
		a.recentOpsPopover(b)
	})
}

func (a *app) statusBrowse(dot func()) {
	hasBucket := ui.NewMemo(func() bool {
		a.navRev.Get()
		a.scopeSig.Get()
		_, ok := a.bucket()
		return ok
	})
	ui.Show(hasBucket, func() {
		itemsMemo := ui.NewMemo(func() string {
			a.listingRev.Get()
			a.langRev.Get()
			items := locales.CommonItems(len(a.rows))
			if a.searchSig.Get() != "" {
				items = locales.StatusbarItemsOf(len(a.rows), groupInt(len(a.raw)))
			}
			if a.loadingSig.Get() {
				items = locales.StatusbarLoading(items)
			}
			return items
		})
		countText("items", itemsMemo, style.Palette.TextMuted)
		// Two or more chosen rows have the selection bar above, which says the
		// same; the status bar names a single choice only. A folder has no size
		// to give.
		selMemo := ui.NewMemo(func() string {
			a.langRev.Get()
			switch folders, files, bytes := a.selectedInfo(); {
			case files == 1 && folders == 0:
				return locales.StatusbarSelected("1", humanBytes(bytes))
			case folders == 1 && files == 0:
				return locales.SelbarSelected(1)
			default:
				return ""
			}
		})
		ui.Show(func() bool { return selMemo.Get() != "" }, func() {
			dot()
			countText("selected", selMemo, style.Palette.TextMuted)
		})
	})
}
