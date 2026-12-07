package main

import (
	"slices"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	statusBarH   = 24
	collapsedBar = 32
)

// view mounts the window's retained component tree once: sidebar | main |
// inspector above the transfers panel, then the status bar, and the dialogs
// over everything. Without an account the body is the welcome card.
func (a *app) view() {
	c := ui.Current()
	a.uiCtx = c
	a.uiCtxAtomic.Store(c)
	ui.OnCleanup(func() {
		if a.uiCtx == c {
			a.uiCtx = nil
		}
		a.uiCtxAtomic.CompareAndSwap(c, nil)
		a.layMemo = nil
		a.bodyHMemo = nil
	})
	if a.opts.still {
		c.DisableAnimations()
	}
	// A quiet post drains in the view's turn and asks for a frame only when
	// what it wrote shows; a window wakes loudly through Window.Update
	// (main.go), a test's tester through the same Post.
	quiet := func() { c.Post(a.uiTurn) }
	a.quietWake.Store(&quiet)
	if a.wake.Load() == nil {
		wake := func() { c.Post(a.uiTurn) }
		a.wake.Store(&wake)
		ui.OnCleanup(func() {
			a.wake.CompareAndSwap(&wake, nil)
		})
	}
	ui.OnCleanup(func() { a.quietWake.CompareAndSwap(&quiet, nil) })

	a.syncTheme()
	c.Post(a.uiTurn)

	// Sync multi-column sort changes from the table into listing state.
	sortInit := false
	ui.WatchFunc(a.sortBySig.Get, func(by, _ []ui.SortOrder) {
		if len(by) == 0 {
			by = []ui.SortOrder{{Column: "name"}}
		}
		a.sortBy = slices.Clone(by)
		a.sort = by[0]
		if !sortInit {
			sortInit = true
			return
		}
		a.rebuildRows()
		a.notifyListing()
	}, slices.Equal)

	// Persist object table column order and widths when the user changes them.
	layoutInit := false
	revertingLayout := false
	ui.WatchFunc(a.tableLayoutSig.Get, func(l, prev ui.TableLayout) {
		if !layoutInit {
			layoutInit = true
			return
		}
		if revertingLayout {
			revertingLayout = false
			return
		}
		saved := tableLayoutToSettings(l)
		a.applySetting("tableColumns", func(st *core.Settings) {
			st.TableColumns = saved
		}, func() {
			rollback := prev
			if curSaved := tableLayoutFromSettings(a.svc.Settings().TableColumns); !curSaved.Equal(l) {
				rollback = curSaved
			}
			if cur := a.tableLayoutSig.Peek(); !cur.Equal(rollback) {
				revertingLayout = true
				a.tableLayoutSig.Set(rollback)
			}
		})
	}, ui.TableLayout.Equal)

	// Load object details whenever the scope, single selection, inspector
	// visibility/tab, or listing changes.
	type headKey struct {
		scope   Scope
		sole    string
		inspOn  bool
		inspTab int
		listRev uint64
	}
	ui.Watch(func() headKey {
		sole := ""
		if a.selSet.Len() == 1 {
			if ks := a.selSet.Keys(); len(ks) == 1 {
				sole = ks[0]
			}
		}
		return headKey{
			scope:   a.scopeSig.Get(),
			sole:    sole,
			inspOn:  a.inspectorOpenSig.Get(),
			inspTab: a.inspTabSig.Get(),
			listRev: a.listingRev.Get(),
		}
	}, func(_, _ headKey) {
		a.ensureHead()
	})

	// Follow transfer updates to auto-open/collapse the panel and sync OS chrome.
	ui.Watch(a.tasksRev.Get, func(_, _ uint64) {
		a.autoTransfers()
		a.transfersOpenSig.Set(a.transfersOpen)
		a.listShowsProgress.Store(a.transfersOpen && a.transTab == 0)
		a.syncProgress()
		a.syncTray()
		a.syncMenu()
	})

	// Mirror signal-driven split/tab/pane changes back to plain fields.
	ui.Watch(a.transfersOpenSig.Get, func(on, _ bool) {
		a.transfersOpen = on
		a.listShowsProgress.Store(on && a.transTab == 0)
		a.autoTransfers()
		if a.transfersOpen != on {
			a.transfersOpenSig.Set(a.transfersOpen)
		}
	})
	ui.Watch(a.transTabSig.Get, func(tab, _ int) {
		a.transTab = tab
		a.listShowsProgress.Store(a.transfersOpen && tab == 0)
	})
	ui.Watch(a.inspTabSig.Get, func(tab, _ int) { a.inspTab = tab })
	ui.Watch(a.inspectorOpenSig.Get, func(on, _ bool) { a.inspectorOpen = on })
	ui.Watch(a.sidebarWSig.Get, func(w, _ float32) { a.sidebarW = w })
	ui.Watch(a.inspWSig.Get, func(w, _ float32) { a.inspW = w })
	ui.Watch(a.transHSig.Get, func(h, _ float32) { a.transH = h })
	ui.Watch(a.themeSig.Get, func(_, _ string) { a.syncTheme() })

	// Mirror ui.DialogBase Escape / backdrop closes back into dialog state.
	ui.Watch(a.delOpenSig.Get, func(on, prev bool) {
		if !on && prev && a.del.open {
			a.closeDelete()
		}
	})
	ui.Watch(a.newFolderSig.Get, func(on, prev bool) {
		if !on && prev && a.newFolder {
			a.closeNewFolder()
		}
	})
	ui.Watch(a.aliasOpenSig.Get, func(on, _ bool) { a.alias.open = on })
	ui.Watch(a.afOpenSig.Get, func(on, _ bool) { a.af.open = on })
	ui.Watch(a.confirmOpenSig.Get, func(on, _ bool) { a.confirm.open = on })
	ui.Watch(a.palOpenSig.Get, func(on, _ bool) { a.pal.open = on })
	ui.Watch(a.aboutOpenSig.Get, func(on, _ bool) { a.about.open = on })
	ui.Watch(a.keysOpenSig.Get, func(on, _ bool) { a.keys.open = on })
	ui.Watch(a.opsOpenSig.Get, func(on, _ bool) { a.opsOpen = on })
	ui.Watch(a.popupOpenSig.Get, func(on, _ bool) { a.popup.open = on })
	ui.Watch(a.syncDiscOpenSig.Get, func(on, _ bool) { a.tl.sync.dsc.open = on })

	// Follow locale changes driven by the platform or tester.
	localeInit := false
	ui.Watch(c.Locale, func(_, _ string) {
		if !localeInit {
			localeInit = true
			return
		}
		a.notifyLang()
	})

	// Register global in-window keyboard shortcuts once for the window's life.
	a.bindShortcuts()

	// Reactive layout metrics and body height.
	a.layMemo = ui.NewMemo(func() layoutMetrics {
		winW := c.Size().Get().Width
		barRight := c.TitleBar().Get().Right
		insp := a.inspectorOpenSig.Get() && a.toolSig.Get() == ""
		m := a.layMem.metrics(layoutIn{
			winW:      winW,
			sidebarW:  a.sidebarWSig.Get(),
			inspW:     a.inspWSig.Get(),
			inspector: insp,
			barRight:  barRight,
		})
		a.lay = m
		return m
	})
	a.bodyHMemo = ui.NewMemo(func() float32 {
		winH := c.Size().Get().Height
		h := winH - statusBarH - a.transfersExtentReactive()
		a.bodyH = h
		return h
	})
	ui.Effect(func() {
		a.layMemo.Get()
		a.bodyHMemo.Get()
	})

	hasAccountMemo := ui.NewMemo(func() bool {
		a.accountsSig.Get()
		a.accountIDSig.Get()
		return a.hasAccount()
	})
	hasTasksMemo := ui.NewMemo(func() bool {
		a.tasksRev.Get()
		return len(a.tasks) > 0
	})

	themedRoot(a.themeSig, a.opts.still, func() {
		root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background))
		root.Children(func() {
			ui.Show(hasAccountMemo, func() {
				ui.Show(a.transfersOpenSig, func() {
					// Through a.split like the other two dividers, so it takes their
					// neutral colours, not the Accent.
					a.split(&a.fxTrans, true, a.transHSig, func() { a.body() }, func() { a.transfersPanel() }).
						Second().
						Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 96})
				}, func() {
					ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() { a.body() })
					ui.Show(hasTasksMemo, func() {
						a.transfersBar()
					})
				})
			}, func() {
				ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Dynamic(func() {
						a.langRev.Get()
						a.topBarRow(locales.ShellWindow(), nil, func() { a.moreMenu() })
					})
					a.welcome()
				})
			})
			a.statusBar()
		})
		a.dialogs()
		a.menuLayer()   // above the dialogs, under the toasts
		toastViewport() // last, so a toast floats above the dialogs
	})
}

// transfersExtentReactive is the height of the transfers panel: the height the
// user gave it (a.transHSig) while open, the collapsed bar's while closed with
// tasks on the list, nothing while closed with none (the strip has nothing to
// say then).
func (a *app) transfersExtentReactive() float32 {
	if a.transfersOpenSig.Get() {
		return a.transHSig.Get()
	}
	a.tasksRev.Get()
	if len(a.tasks) > 0 {
		return collapsedBar
	}
	return 0
}

// welcome is the empty state shown until the first account exists. There is
// no sidebar yet, so the account menu's "Add account from link…" is here too:
// a first install that was sent a setup link starts from it.
func (a *app) welcome() {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
		ui.Dynamic(func() {
			a.langRev.Get()
			emptyLines("database", locales.ShellWelcomeTitle(), locales.ShellWelcomeSub())
			ui.Row().Style(s.Gap(8), s.Margin(12, 0, 0, 0)).Children(func() {
				primaryButton(locales.ShellAddAccount(), false).OnClick(func() { a.openAccountForm(false) })
				secondaryButton(locales.ShellAddFromLink(), false).OnClick(a.openPasteLink)
			})
		})
	})
}

// body is sidebar | main | inspector.
func (a *app) body() {
	a.split(&a.fxSide, false, a.sidebarWSig, func() { a.sidebar() }, func() { a.mainColumn() })
}

// mainColumn is everything right of the sidebar: the full-width top bar, and
// below it the center column next to the inspector.
func (a *app) mainColumn() {
	inspShown := ui.NewMemo(func() bool {
		return a.layout().inspW > 0
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		a.topBar()
		ui.Show(inspShown, func() {
			a.split(&a.fxInsp, false, a.inspWSig, func() { a.mainArea() }, func() { a.inspector() }).
				Second().
				Limits(ui.SplitLimits{SecondMin: 260, SecondMax: 520})
		}, func() {
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() { a.mainArea() })
		})
	})
}

// mainArea is the path bar, the object table and the selection bar, or a
// tool view.
func (a *app) mainArea() {
	toolActive := ui.NewMemo(func() bool {
		return a.toolSig.Get() != ""
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		ui.Show(toolActive, func() {
			a.toolView()
		}, func() {
			a.pathBar()
			a.objects()
			a.selectionBar()
		})
	})
}
