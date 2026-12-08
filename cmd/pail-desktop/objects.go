package main

import (
	"maps"
	"slices"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The object table's metrics. MyGo's table header is fixed at tableHeaderH
// (32px), while data rows are built at tableRowH (30px) under a theme whose
// Spacing is tableSpacing.
const (
	tableSpacing = 3.75
	tableHeaderH = 32
	tableRowH    = 8 * tableSpacing
	cellPadX     = 2.5 * tableSpacing
	cellPadY     = 1.5 * tableSpacing
	checkColW    = 32
)

// objectColumns are the table columns, without their titles (visibleColumns
// gives those it shows theirs). The check box column comes first and stays
// there: Fixed and Frozen, it is neither moved nor resized, and stays pinned
// under the select-all overlay when the table scrolls sideways. Its width
// comes out of the name's minimum, so that the three columns of the narrowest
// table still fit beside the inspector at 960.
func objectColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{ID: "check", Width: checkColW, Fixed: true, Frozen: true},
		{ID: "name", MinWidth: 180 - checkColW, Sortable: true},
		{ID: "size", Width: 96, MinWidth: 64, Align: style.End, Sortable: true},
		{ID: "type", Width: 110, MinWidth: 64, Sortable: true},
		{ID: "modified", Width: 140, MinWidth: 100, Sortable: true},
		{ID: "class", Width: 130, MinWidth: 90, Sortable: true},
	}
}

// columnTitle heads the column id in the language shown now.
func columnTitle(id string) string {
	switch id {
	case "name":
		return locales.CommonName()
	case "size":
		return locales.CommonSize()
	case "type":
		return locales.ObjectsColType()
	case "modified":
		return locales.ObjectsColModified()
	case "class":
		return locales.ObjectsColClass()
	}
	return ""
}

// The three-column table is what fits beside the sidebar and the inspector at
// the smallest window (960 wide: 390 left for the table). Size and Modified are
// as wide as their text needs, which leaves Name enough to show a name, and the
// last column still ends with a gap before the divider: the table must never
// scroll sideways there, which would clip the date.
const (
	narrowNameMin = 120
	narrowSizeW   = 76
	narrowModW    = 128 // a date and time (about 100) with the cell's padding and lastColInset
)

// visibleColumns drops the least important columns when the table is too
// narrow for all of them, so nothing runs off the right edge: Storage class
// first, then Type (the inspector still shows both). tier is
// layoutMetrics.colTier: 0 all, 1 four data columns, anything more three.
// Only the titles shown are said: the table shows each as it was said, which
// MyGo says again as the language changes.
func visibleColumns(tier int) []ui.TableColumn {
	all := objectColumns()
	var cols []ui.TableColumn
	switch {
	case tier <= 0:
		cols = all
	case tier == 1:
		cols = all[:5]
	default:
		cols = []ui.TableColumn{all[0], all[1], all[2], all[4]}
		cols[1].MinWidth = narrowNameMin
		cols[2].Width, cols[2].MinWidth = narrowSizeW, narrowSizeW
		cols[3].Width = narrowModW
	}
	for i := range cols {
		cols[i].Title = columnTitle(cols[i].ID)
	}
	return cols
}

func columnIDs(cols []ui.TableColumn) []string {
	ids := make([]string, len(cols))
	for i, c := range cols {
		ids[i] = c.ID
	}
	return ids
}

// projectTableLayout derives the layout for the currently visible columns from
// the canonical full layout. Narrow tier 2 keeps its own width budget so saved
// wide widths never force horizontal scrolling at 960px.
func projectTableLayout(full ui.TableLayout, cols []ui.TableColumn, tier int) ui.TableLayout {
	vis := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		vis[c.ID] = struct{}{}
	}
	var order []string
	if len(full.Order) > 0 {
		seen := make(map[string]struct{}, len(cols))
		for _, id := range full.Order {
			if _, ok := vis[id]; ok {
				if _, dup := seen[id]; !dup {
					seen[id] = struct{}{}
					order = append(order, id)
				}
			}
		}
	}
	var widths map[string]float32
	if tier < 2 && len(full.Widths) > 0 {
		for _, c := range cols {
			if c.Fixed {
				continue
			}
			if w, ok := full.Widths[c.ID]; ok {
				if widths == nil {
					widths = make(map[string]float32, len(cols))
				}
				widths[c.ID] = w
			}
		}
	}
	return ui.TableLayout{Order: order, Widths: widths}
}

// mergeTableLayout merges a visible-tier column reorder/resize back into the
// canonical full layout: reordered visible IDs fill only the slots previously
// occupied by visible movable columns, keeping hidden columns in their saved
// positions and preserving their saved widths.
func mergeTableLayout(full, visible ui.TableLayout, visibleIDs []string) ui.TableLayout {
	allCols := objectColumns()
	visSet := make(map[string]struct{}, len(visibleIDs))
	for _, id := range visibleIDs {
		visSet[id] = struct{}{}
	}

	var order []string
	if len(visible.Order) > 0 {
		fixed := make(map[string]bool, len(allCols))
		for _, c := range allCols {
			fixed[c.ID] = c.Fixed
		}
		movable := make([]string, 0, len(allCols))
		seen := make(map[string]struct{}, len(allCols))
		for _, id := range full.Order {
			if isFixed, ok := fixed[id]; ok && !isFixed {
				if _, dup := seen[id]; !dup {
					seen[id] = struct{}{}
					movable = append(movable, id)
				}
			}
		}
		for _, c := range allCols {
			if !c.Fixed {
				if _, dup := seen[c.ID]; !dup {
					seen[c.ID] = struct{}{}
					movable = append(movable, c.ID)
				}
			}
		}
		base := make([]string, 0, len(allCols))
		for _, c := range allCols {
			if c.Fixed {
				base = append(base, c.ID)
			} else {
				base = append(base, movable[0])
				movable = movable[1:]
			}
		}

		visMovable := make([]string, 0, len(visibleIDs))
		visSeen := make(map[string]struct{}, len(visibleIDs))
		for _, id := range visible.Order {
			if _, ok := visSet[id]; ok && !fixed[id] {
				if _, dup := visSeen[id]; !dup {
					visSeen[id] = struct{}{}
					visMovable = append(visMovable, id)
				}
			}
		}
		for _, id := range base {
			if _, ok := visSet[id]; ok && !fixed[id] {
				if _, dup := visSeen[id]; !dup {
					visSeen[id] = struct{}{}
					visMovable = append(visMovable, id)
				}
			}
		}

		order = make([]string, len(base))
		mi := 0
		for i, id := range base {
			if _, ok := visSet[id]; ok && !fixed[id] {
				order[i] = visMovable[mi]
				mi++
			} else {
				order[i] = id
			}
		}
	} else {
		order = slices.Clone(full.Order)
	}

	var widths map[string]float32
	if len(full.Widths) > 0 {
		widths = maps.Clone(full.Widths)
	}
	for _, id := range visibleIDs {
		if w, ok := visible.Widths[id]; ok {
			if widths == nil {
				widths = make(map[string]float32, len(visible.Widths))
			}
			widths[id] = w
		}
	}
	return ui.TableLayout{Order: order, Widths: widths}
}

// lastColInset is the room the right-most column keeps at its end, beside the
// cell's own padding, so that its text stays clear of the scroll bar's slot
// (scrollGutter).
const lastColInset = scrollGutter - cellPadX

type objectsViewMode uint8

const (
	objectsModeError objectsViewMode = iota
	objectsModeLoading
	objectsModeEmpty
	objectsModeTable
)

// objects is the object table with its loading, error and empty states.
// Dropping OS files on it uploads them into the current prefix.
func (a *app) objects() {
	fileDragOver := ui.NewSignal(false)
	modeMemo := ui.NewMemo(func() objectsViewMode {
		err := a.listErrSig.Get()
		loading := a.loadingSig.Get()
		rows := a.rowsSig.Get()
		switch {
		case err != "" && len(rows) == 0:
			return objectsModeError
		case loading && a.rawSig.Get().n == 0:
			return objectsModeLoading
		case len(rows) == 0:
			return objectsModeEmpty
		default:
			return objectsModeTable
		}
	})
	zone := ui.Column().Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0)).
		OnFileDrop(func(files []string) {
			fileDragOver.Set(false)
			if len(files) > 0 {
				a.uploadPaths(files)
			}
		}).
		OnFileDragOver(func(over bool) {
			fileDragOver.Set(over)
		})
	zone.Children(func() {
		ui.DynamicOn(modeMemo.Get, func(mode objectsViewMode) {
			switch mode {
			case objectsModeError:
				a.listErrorBanner()
			case objectsModeLoading:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Children(func() {
					ui.Spinner().Style(style.Width(22), style.Height(22))
					mutedText(func() string {
						return locales.ObjectsLoading(a.bucketLabel(a.scopeSig.Get().Bucket))
					})
				})
			case objectsModeEmpty:
				a.emptyState()
			case objectsModeTable:
				ui.Show(func() bool { return a.listErrSig.Get() != "" }, func() {
					a.listErrorBanner() // a later page failed: keep what was loaded
				})
				a.table()
				ui.Show(func() bool {
					return !fileDragOver.Get() && a.dropHintShown()
				}, func() {
					a.dropHint()
				})
			}
		})
		ui.Show(fileDragOver, func() {
			ui.Column().Style(
				style.Position(style.Absolute), style.Top(4), style.Left(4), style.Right(4), style.Bottom(4),
				style.Align(style.Center), style.Justify(style.Center), style.Gap(8),
				style.Background(style.Palette.Selection.Alpha(0.5)),
				style.BorderWidth(1.5), style.BorderColor(style.Palette.Accent),
				style.Radius(RadiusPopover),
			).PassThrough(true).Children(func() {
				ui.Icon(icons.Get("upload")).Style(style.FontSize(24), style.TextColor(style.Palette.Accent))
				ui.Text(func() string {
					sc := a.scopeSig.Get()
					return locales.ObjectsDropToUpload(a.bucketLabel(sc.Bucket) + "/" + sc.Prefix)
				}).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text))
			})
		})
	})
}

func (a *app) table() {
	readTok := tokensReader()
	readTheme := themeReader()
	realTheme := ui.NewMemo(readTheme)

	// The rename, cut and deleted marks of the rows (mg.ren, mg.clip, mg.del):
	// a selector and a watch turn them into answers per key, so that a mark
	// that moves wakes the rows it is about rather than every row.
	renKey := a.mg.ren.Select(func(r *renameState) string { return r.key })
	renaming := ui.NewSelector[string](renKey)
	cut, deleted := ui.NewSet[string](), ui.NewSet[string]()
	// While no row is marked, as most of the time, a row asks only this: its
	// own answers are made once there is something to ask about.
	anyMark := ui.NewMemo(func() bool { return cut.Len() > 0 || deleted.Len() > 0 })
	ui.WatchFunc(func() rowMarks {
		return rowMarks{a.scopeSig.Get(), a.deletedModeSig.Get(), a.rawSig.Get(), a.mg.clip.Get()}
	}, func(_, _ rowMarks) { a.markRows(cut, deleted) }, sameMarks)

	type tableColsKey struct{ tier int }
	ui.DynamicOn(func() tableColsKey {
		return tableColsKey{tier: a.layout().colTier}
	}, func(ck tableColsKey) {
		cols := visibleColumns(ck.tier)
		visIDs := columnIDs(cols)
		inset := func(col int) float32 { return lastColInset * b2f(col == len(cols)-1) }

		// Scoped column layout for the visible tier: merges reorders/resizes
		// back into a.tableLayoutSig without losing hidden columns' positions
		// or saved widths, and keeps narrow tier 2 on its own width budget.
		viewLayoutSig := ui.NewSignalFunc(projectTableLayout(a.tableLayoutSig.Peek(), cols, ck.tier), ui.TableLayout.Equal)
		ui.WatchFunc(a.tableLayoutSig.Get, func(full, _ ui.TableLayout) {
			next := projectTableLayout(full, cols, ck.tier)
			if ck.tier >= 2 {
				next.Widths = viewLayoutSig.Peek().Widths
			}
			if !next.Equal(viewLayoutSig.Peek()) {
				viewLayoutSig.Set(next)
			}
		}, ui.TableLayout.Equal)
		viewLayoutInit := false
		ui.WatchFunc(viewLayoutSig.Get, func(vis, _ ui.TableLayout) {
			if !viewLayoutInit {
				viewLayoutInit = true
				return
			}
			if ck.tier >= 2 {
				vis.Widths = nil
			}
			full := a.tableLayoutSig.Peek()
			if vis.Equal(projectTableLayout(full, cols, ck.tier)) {
				return
			}
			merged := mergeTableLayout(full, vis, visIDs)
			if !merged.Equal(full) {
				a.tableLayoutSig.Set(merged)
			}
		}, ui.TableLayout.Equal)

		hoverKeySig := ui.NewSignal("")
		hoverSel := ui.NewSelector(hoverKeySig)
		dropKeySig := ui.NewSignal("")
		dropSel := ui.NewSelector(dropKeySig)
		everyBox := ui.NewMemo(func() bool { return a.selectedCount() >= 2 })

		nameEls := map[string]ui.Element{}
		checkEls := map[string]ui.Element{}

		// Keep a.cursor aligned with the active selection for Shift+F10 context menus.
		ui.Watch(a.selGen, func(_, _ uint64) {
			if a.cursor >= 0 && a.cursor < len(a.rowsSig.Peek()) && a.selSet.PeekHas(a.rowsSig.Peek()[a.cursor].Key) {
				return
			}
			a.cursor = -1
			if keys := a.selectedKeys(); len(keys) > 0 {
				if i, ok := a.byKey[keys[0]]; ok {
					a.cursor = i
				}
			}
		})

		syncBounds := func(tb *ui.TableElement[Entry, string]) {
			if tb == nil || !tb.Valid() {
				return
			}
			a.tblRect = tb.Bounds()
			for k, el := range nameEls {
				if b := el.Bounds(); b.H > 0 {
					a.rowRects[k] = b
				}
			}
			for k, el := range checkEls {
				if b := el.Bounds(); b.H > 0 {
					a.rowTops[k] = b.Y
				}
			}
		}

		rowCell := func(e Entry, col int) {
			// What a row says in no language (its size, its date) is made once;
			// what it says in the language shown is a binding, which says it again
			// as the language changes, and the cell stays.
			text := ui.Untrack(func() rowText { return a.rowTexts(&e) })
			switch cols[col].ID {
			case "check":
				a.rowCheck(e, everyBox, hoverSel, realTheme, func() string { return a.rowTexts(&e).label }, checkEls)
			case "name":
				deletedMemo := ui.NewMemo(func() bool { return anyMark.Get() && deleted.Has(e.Key) })
				fadedMemo := ui.NewMemo(func() bool { return anyMark.Get() && (deleted.Has(e.Key) || cut.Has(e.Key)) })
				renamingMemo := ui.NewMemo(func() bool { return renKey.Get() != "" && renaming.Is(e.Key) })
				cell := ui.Row().Key("name").Style(
					style.Height(18), style.Gap(8), style.MinWidth(0), style.Align(style.Center),
					style.When(func() bool { return dropSel.Is(e.Key) },
						style.Background(ldActiveFill), style.Radius(RadiusSmall)),
				)
				a.dropRow(cell, e, dropKeySig)
				nameEls[e.Key] = cell
				ui.OnCleanup(func() {
					if nameEls[e.Key] == cell {
						delete(nameEls, e.Key)
						delete(a.rowRects, e.Key)
					}
				})
				cell.Children(func() {
					ui.Icon(icons.ForKey(e.Key, e.Folder)).Style(
						style.FontSize(16),
						fgTok(func(k tokens) style.Color {
							if e.Folder && !fadedMemo.Get() {
								return k.FolderIcon
							}
							return k.TextSubtle
						}),
					)
					ui.Show(renamingMemo, func() {
						a.renameInput(e)
					}, func() {
						tipIfCut(ui.Text(e.Name).Style(
							style.FontSize(sizeBody),
							fgTok(func(k tokens) style.Color {
								if fadedMemo.Get() {
									return k.TextSubtle
								}
								return k.Text
							}),
							style.SingleLine(true), style.Grow(1), style.MinWidth(0),
						), e.Name)
						ui.Show(deletedMemo, func() {
							badge(locales.ObjectsDeleted())
						})
					})
				})
			case "size":
				if e.Folder {
					a.folderSizeCell(e, dropKeySig, realTheme)
				} else {
					a.dataCell(e, "size", text.size, true, style.End, 0, false, dropKeySig)
				}
			case "type":
				a.dataCell(e, "type", func() string { return a.rowTexts(&e).typ }, true, style.Start, inset(col), false, dropKeySig)
			case "modified":
				a.dataCell(e, "modified", text.mod, true, style.Start, inset(col), e.Folder, dropKeySig)
			case "class":
				if e.Folder {
					a.dataCell(e, "class", text.class, true, style.Start, inset(col), true, dropKeySig)
				} else {
					a.dataCell(e, "class", func() string { return a.rowTexts(&e).class }, true, style.Start, inset(col), false, dropKeySig)
				}
			}
		}

		// The table and, over the empty header of its check box column, the
		// select-all box and 1px header divider (siblings outside themedTable so
		// they keep real Border, Accent and AccentText).
		ui.Column().Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0)).Children(func() {
			var tb *ui.TableElement[Entry, string]
			themedTable(false, func() {
				tb = ui.Table(a.rowsSig, func(e Entry) string { return e.Key }, cols, rowCell).
					SelectMany(a.selSet).
					SortBy(a.sortBySig).
					Columns(viewLayoutSig).
					DragRows(func(rows []int) any {
						if a.deletedModeSig.Peek() || a.mg.ren.Peek().key != "" {
							return nil
						}
						keys := make([]string, 0, len(rows))
						for _, i := range rows {
							if i >= 0 && i < len(a.rowsSig.Peek()) {
								keys = append(keys, a.rowsSig.Peek()[i].Key)
							}
						}
						if len(keys) == 0 {
							return nil
						}
						return draggedRows{src: a.scopeSig.Peek(), keys: keys}
					}).
					DragLabel(func(rows []int) string {
						if len(rows) > 0 && rows[0] >= 0 && rows[0] < len(a.rowsSig.Peek()) {
							return a.rowsSig.Peek()[rows[0]].Name
						}
						return ""
					}).
					OnActivate(func(Entry) { a.openSelected() }).
					RowLabel(func(e Entry) string { return e.Name }).
					RowHeight(tableRowH).
					Label(func() string {
						return locales.ObjectsTable()
					}).
					Style(style.Grow(1), style.MinHeight(0))
			})

			quietRows(tb.Rows.Element)
			tb.HeaderCell(func(cell ui.Element, _ int) { ringInside(cell) })
			a.rowsTable = tb
			a.drag.syncBounds = func() { syncBounds(tb) }
			ui.OnCleanup(func() {
				a.stopDragScroll()
				if a.rowsTable == tb {
					a.rowsTable = nil
				}
				a.drag.syncBounds = nil
				a.mg.dropKey = ""
				clear(a.rowRects)
				clear(a.rowTops)
			})

			// Blank-space drag selection & click-to-clear on the scrollable rows body.
			tb.Rows.OnPointer(a.dragSelRowsPointer)

			// Track which row is under the pointer so its checkbox fades in.
			tb.Rows.OnPointerMove(func(x, y float32) {
				syncBounds(tb)
				_, wy := tb.Rows.LocalToWindow(x, y)
				key := a.rowKeyAtWindowY(wy)
				a.hoverKey = key
				hoverKeySig.Set(key)
			})
			tb.Rows.OnHover(func(in bool) {
				if !in {
					a.hoverKey = ""
					hoverKeySig.Set("")
				}
			})

			// Draw the rubber-band marquee box and keep live geometry synced for
			// keyboard context menus and tests.
			tb.DrawOver(func(p *ui.Painter, r ui.Rect) {
				a.tblRect = r
				for k, el := range nameEls {
					if b := el.Bounds(); b.H > 0 {
						a.rowRects[k] = b
					}
				}
				for k, el := range checkEls {
					if b := el.Bounds(); b.H > 0 {
						a.rowTops[k] = b.Y
					}
				}
				if box, ok := a.dragSelRect(r); ok {
					k := ui.Untrack(readTok)
					p.Fill(box, k.Selection.Alpha(0.5), 2)
					p.Border(box, k.Accent, 1, 2)
				}
			})

			// Esc gives up a drag selecting rows, or clears the choice.
			tb.Rows.OnShortcut(0, ui.KeyEscape, func() {
				if a.drag.on {
					a.dragSelCancel()
				} else if a.selSet.PeekLen() > 0 && a.mg.ren.Peek().key == "" {
					a.clearSelection()
				}
			})

			a.contextMenu(tb.Element, menuSpec{
				name:  locales.MenuObjectActions,
				keyAt: a.cursorCorner,
			}, a.buildMenu)

			a.selectAllBox()
			tableHeaderLine()
		})
	})
}

// dropHintMinRoom is the empty room below the last row that a short list needs
// before it shows the drop hint.
const dropHintMinRoom = 120

// dropHintRoom is the height left empty below the last row, from the current
// layout: the body above the status bar and the transfers panel (shell.go) less
// the top bar, the path bar and, with two or more rows chosen, the selection
// bar, then the header and the rows.
func (a *app) dropHintRoom() float32 {
	bh := a.bodyH
	if a.bodyHMemo != nil {
		bh = a.bodyHMemo.Get()
	}
	rows := a.rowsSig.Peek()
	if a.rowsSig != nil {
		rows = a.rowsSig.Get()
	}
	room := bh - topBarH - pathBarH - tableBodyTop - float32(len(rows))*tableRowH
	if a.selectedCount() >= 2 {
		room -= selBarH
	}
	return room
}

// dropHintShown reports whether a plain listing is short enough to show the
// hint: nothing loading, no filter, no deleted view, a failed page leaves the
// banner in the way, and uploads possible here.
func (a *app) dropHintShown() bool {
	if a.loadingSig.Get() || a.searchSig.Get() != "" || a.deletedModeSig.Get() || a.listErrSig.Get() != "" || len(a.rowsSig.Get()) == 0 {
		return false
	}
	if cmd := a.cmd("upload.files"); cmd == nil || !a.cmdOn(cmd) {
		return false
	}
	return a.dropHintRoom() >= dropHintMinRoom
}

// dropHint is the one line in the empty area below a short list. It is
// pass-through: clicks, the rubber band and the context menu reach the table.
func (a *app) dropHint() {
	ui.Row().Key("drophint").Style(
		style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(0),
		style.Top(func() float32 {
			return tableBodyTop + float32(len(a.rowsSig.Get()))*tableRowH
		}),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(6),
	).PassThrough(true).Children(func() {
		ui.Icon(icons.Get("upload")).Style(
			style.FontSize(14),
			fgTok(func(k tokens) style.Color { return k.TextSubtle }),
		)
		ui.Text(func() string {
			return locales.ObjectsDropHint()
		}).Style(
			style.FontSize(sizeSecondary),
			fgTok(func(k tokens) style.Color { return k.TextSubtle }),
			style.SingleLine(true),
		)
	})
}

// rowCheck is the check box of row e, showing whether it is chosen. It shows
// on the row under the pointer, on chosen rows and, with everyBox, on all rows;
// elsewhere it is transparent and keeps its place. Its target is the whole
// cell, padding included.
func (a *app) rowCheck(e Entry, everyBox *ui.Memo[bool], hoverSel *ui.Selector[string], realTheme *ui.Memo[*ui.Theme], label func() string, checkEls map[string]ui.Element) {
	hit := ui.Row().Key("check").Group().Style(
		style.Width(checkColW), style.Height(tableRowH), style.Margin(0, -10),
		style.Align(style.Center), style.Justify(style.Center),
	).Role(ui.RoleCheckBox).Checked(func() bool { return a.selSet.Has(e.Key) }).Label(label)
	checkEls[e.Key] = hit
	ui.OnCleanup(func() {
		if checkEls[e.Key] == hit {
			delete(checkEls, e.Key)
			delete(a.rowTops, e.Key)
		}
	})
	hit.OnPointer(func(ev ui.PointerEvent) {
		a.dragSelCheckPointer(e.Key, ev)
	})
	// Assistive-technology click (mouse clicks are handled on PointerRelease in
	// dragSelCheckPointer, which sets skipClick so OnClick does not double-fire).
	hit.OnClick(func() {
		if a.drag.skipClick {
			a.drag.skipClick = false
			return
		}
		a.toggleCheckRow(e.Key, ui.Current().Modifiers())
	})
	hit.Children(func() {
		ui.Themed(realTheme).Style(style.Background(style.Transparent)).Children(func() {
			box := checkBox(func() checkState {
				if a.selSet.Has(e.Key) {
					return checkOn
				}
				return checkOff
			}, ui.Element{})
			// Shown while chosen, while any row is, or under the pointer. The
			// pointer crosses rows all the time: LiveOpacity sets the opacity at
			// paint, where a When of Opacity restyles the box at each crossing
			// (271 against about 880 bytes a hovered frame,
			// BenchmarkObjectTableFrame/hover, for the same time).
			box.Style(ui.LiveOpacity(func() float32 {
				if a.selSet.Has(e.Key) || everyBox.Get() || hoverSel.Is(e.Key) {
					return 1
				}
				return 0
			}))
		})
	})
}

// selectAllBox is the select-all check box over the header of the check box
// column: checked when every row shown is chosen, mixed when some are. A
// click chooses every row shown, as Ctrl/Cmd+A does, or none when all are.
func (a *app) selectAllBox() {
	cmd := a.cmd("selectall")
	stMemo := ui.NewMemo(func() checkState {
		return selectAllState(a.selectedCount(), len(a.rowsSig.Get()))
	})
	box := ui.Row().Key("selectall").Group().Style(
		style.Position(style.Absolute), style.Top(0), style.Left(0),
		style.Width(checkColW), style.Height(tableHeaderH),
		style.Align(style.Center), style.Justify(style.Center),
	).Role(ui.RoleCheckBox).
		Checked(func() bool { return stMemo.Get() == checkOn }).
		AccessMixed(func() bool { return stMemo.Get() == checkMixed }).
		Label(func() string {
			return cmd.text()
		}).
		Tooltip(func() string {
			return cmd.tooltip()
		})
	box.OnClick(func() {
		if stMemo.Peek() == checkOn {
			a.clearSelection()
		} else {
			a.selectAll()
		}
		if a.rowsTable != nil {
			a.rowsTable.Rows.Focus()
		}
	})
	box.Children(func() {
		checkBox(stMemo.Get, ui.Element{})
	})
}

// selectAllState is the select-all box with chosen of n rows shown chosen.
func selectAllState(chosen, n int) checkState {
	switch {
	case chosen == 0:
		return checkOff
	case chosen >= n:
		return checkOn
	}
	return checkMixed
}

// openSelected is double click / Enter: folders open, objects show details.
func (a *app) openSelected() {
	keys := a.selectedKeys()
	if len(keys) != 1 {
		return
	}
	if key := keys[0]; key[len(key)-1] == '/' {
		a.openPrefix(key)
	} else {
		a.setInspectorOpen(true)
		a.setInspTab(0)
	}
}

func (a *app) listErrorBanner() {
	errorBanner(nil, func() string {
		return locales.ObjectsListFailed(a.scopeSig.Get().Bucket, a.listErrSig.Get())
	}, a.loadingSig, a.reload)
}

func (a *app) emptyState() {
	ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(4)).Children(func() {
		ui.Dynamic(func() {
			del := a.deletedModeSig.Get()
			search := a.searchSig.Get()
			name, title, sub := "folder-open", locales.ObjectsEmptyTitle(), locales.ObjectsEmptySub()
			if del {
				name, title, sub = "trash-2", locales.ObjectsNoDeletedTitle(), locales.ObjectsNoDeletedSub()
			}
			if search != "" {
				name, title, sub = "search", locales.ObjectsNoMatchesTitle(), locales.ObjectsNoMatchesSub(search)
			}
			emptyLines(name, title, sub)
			if search != "" {
				ghostButton(nil, locales.ObjectsClearFilter, locales.ObjectsClearFilter, false).
					Style(style.Margin(12, 0, 0, 0)).
					OnClick(func() {
						a.setSearch("")
						a.rebuildRows()
					})
			}
		})
	})
}

// dropDest is the folder rows dropped on e move into; false for anything that
// is not a folder.
func (a *app) dropDest(e *Entry) (Scope, bool) {
	if !e.Folder || a.deletedModeSig.Peek() {
		return Scope{}, false
	}
	return a.folderScope(e.Key), true
}

// dropRow wires drag-over and drop handlers on a cell of a folder row.
func (a *app) dropRow(cell ui.Element, e Entry, dropKeySig *ui.Signal[string]) {
	if !e.Folder {
		return
	}
	cell.OnDragOver(func(_ draggedRows, over bool) {
		if _, ok := a.dropDest(&e); !ok {
			return
		}
		if over {
			a.mg.dropKey = e.Key
			dropKeySig.Set(e.Key)
		} else if dropKeySig.Peek() == e.Key {
			a.mg.dropKey = ""
			dropKeySig.Set("")
		}
	})
	cell.OnDrop(func(v draggedRows, _ ui.Point) {
		if dropKeySig.Peek() == e.Key {
			a.mg.dropKey = ""
			dropKeySig.Set("")
		}
		if dest, ok := a.dropDest(&e); ok {
			a.dropMoveKeys(v.src, v.keys, dest)
		}
	})
}

// dataCell is a secondary table cell that, like the name, takes rows dropped
// on its row. tail is extra room kept at its end (lastColInset in the last
// column).
func (a *app) dataCell[T ui.StringValue](e Entry, id string, text T, show bool, align style.Alignment, tail float32, dash bool, dropKeySig *ui.Signal[string]) {
	justify := style.Start
	if align == style.End {
		justify = style.End
	}
	box := ui.Row().Key(id).Style(
		style.Width(style.Fill), style.Height(18),
		style.Padding(0, tail, 0, 0), style.Align(style.Center), style.Justify(justify),
	)
	a.dropRow(box, e, dropKeySig)
	box.Children(func() {
		if dash {
			subtleText(text).Style(style.SingleLine(true)) // a folder has no value here
			return
		}
		secondaryCell(text, show, align)
	})
}

// folderDash is the text of a data cell a folder has no value for: "–".
func folderDash(e *Entry, text string) string {
	if e.Folder {
		return "–"
	}
	return text
}

// secondaryCell is a 12px muted table cell, empty when show is false.
func secondaryCell[T ui.StringValue](s T, show bool, align style.Alignment) {
	if !show {
		return
	}
	t := ui.Text(s).Style(
		style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted),
		style.SingleLine(true),
	)
	if align == style.End {
		t.Style(style.TextAlign(style.End))
	}
}

// rowKeyAtWindowY returns the key of the mounted row whose vertical span
// contains window coordinate wy, or "" if over blank space or the header.
func (a *app) rowKeyAtWindowY(wy float32) string {
	for key, r := range a.rowRects {
		if wy >= r.Y && wy < r.Y+r.H {
			return key
		}
	}
	return ""
}

// b2f is 1 for true and 0 for false.
func b2f(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// rowMarks is what the cut and deleted marks of the rows follow: the deleted
// view's keys come with its listing (raw).
type rowMarks struct {
	scope   Scope
	deleted bool
	raw     rawShown
	clip    clipData
}

func sameMarks(x, y rowMarks) bool {
	return x.scope == y.scope && x.deleted == y.deleted && x.raw == y.raw && sameClip(x.clip, y.clip)
}

// markRows makes cut the rows of the open folder that wait to be moved and
// deleted those the deleted view marks: Replace wakes the rows that came or
// went alone.
func (a *app) markRows(cut, deleted *ui.Set[string]) {
	var keys []string
	if c := a.mg.clip.Peek(); c.cut && c.loc == a.scopeSig.Peek() {
		keys = c.keys
	}
	cut.Replace(keys...)
	keys = keys[:0:0]
	if a.deletedModeSig.Peek() {
		for k, on := range a.mg.del.keys {
			if on {
				keys = append(keys, k)
			}
		}
	}
	deleted.Replace(keys...)
}

// clipIndex is the clipboard's keys as a set (inClip), for the slice it was
// made from: the clipboard is written by clipboard.go, so the set is made
// again when the slice is another.
type clipIndex struct {
	keys []string
	set  map[string]struct{}
}

// inClip reports whether key is on the in-app clipboard. The set is made once
// per clipboard so cut-row checks stay O(1).
func (a *app) inClip(key string) bool {
	keys := a.mg.clip.Peek().keys
	c := &a.clipIdx
	if len(keys) == 0 {
		return false
	}
	if !sameSlice(keys, c.keys) {
		a.vc.builds.clip++
		set := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			set[k] = struct{}{}
		}
		c.keys, c.set = keys, set
	}
	_, ok := c.set[key]
	return ok
}

// rowText is what the cells of a row of the object table say.
type rowText struct {
	label string // the check box's, for assistive technology
	size  string // "" for a folder, whose Size cell is its own (folderSizeCell)
	typ   string
	mod   string
	class string
}

// rowTexts keeps the texts of the rows made: scrolling back to a row, or the
// table making it again after a tier change, formats nothing. It is kept
// for the rows (rowsGen) and the language it was made for, and bounded.
type rowTexts struct {
	by   map[string]rowText
	rows uint64
	lang string
}

// rowTextMax bounds the rows whose texts are kept: scrolling a long listing
// formats each row as it comes into view, and the set starts over past this.
const rowTextMax = 2048

// syncRowTexts drops the texts kept when the rows or the language changed.
func (a *app) syncRowTexts() {
	c := &a.texts
	lang := i18n.Locale()
	if c.by != nil && c.rows == a.rowsGen && c.lang == lang && len(c.by) < rowTextMax {
		return
	}
	if c.by == nil {
		c.by = make(map[string]rowText, 64)
	} else {
		clear(c.by)
	}
	c.rows, c.lang = a.rowsGen, lang
}

// rowTexts returns the formatted cell texts for e, caching per row key until
// the rows or language change.
func (a *app) rowTexts(e *Entry) rowText {
	a.syncRowTexts()
	c := &a.texts
	if t, ok := c.by[e.Key]; ok {
		return t
	}
	a.vc.builds.rowText++
	t := rowText{
		label: locales.ObjectsSelectRow(e.Name),
		typ:   typeLabel(*e),
		mod:   folderDash(e, formatTime(e.Modified)),
		class: folderDash(e, storageLabel(e.StorageClass)),
	}
	if !e.Folder {
		t.size = humanBytes(e.Size)
	}
	c.by[e.Key] = t
	return t
}
