package main

import (
	"fmt"
	"math"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// taskGroup maps a task to the tab it shows in: 0 active (queued and
// running), 1 completed, 2 failed (failed, partly failed and canceled).
func taskGroup(t Task) int {
	switch t.Status {
	case core.StatusQueued, core.StatusRunning, core.StatusPaused:
		return 0
	case core.StatusSucceeded:
		return 1
	}
	return 2
}

// trAuto is what the panel remembers to open and close itself.
type trAuto struct {
	init          bool
	seen          int  // tasks at the last frame
	prevOpen      bool // panel state at the last frame
	userCollapsed bool // the user closed the panel while tasks existed
}

// autoTransfers runs once per frame before the layout: with no tasks at all
// the panel collapses to its header, and it opens again when a new task
// appears, unless the user collapsed it by hand since.
func (a *app) autoTransfers() {
	t := &a.tl.tr
	n := len(a.tasks)
	if !t.init {
		t.init = true
		if n == 0 {
			a.transfersOpen = false
		}
		t.seen, t.prevOpen = n, a.transfersOpen
		return
	}
	if a.transfersOpen != t.prevOpen && n > 0 {
		t.userCollapsed = !a.transfersOpen
	}
	switch {
	case n == 0 && t.seen > 0:
		a.transfersOpen, t.userCollapsed = false, false
	case n > t.seen && !t.userCollapsed:
		a.transfersOpen = true
	}
	t.seen, t.prevOpen = n, a.transfersOpen
}

// taskbarProgress is what the taskbar button shows of the active (queued,
// running and paused) work: the share of its bytes done, or of its files and
// items when none of it counts bytes, at steps of half a percent so that a
// transfer's ten reports a second do not each reach the system. A group of
// files counts as a whole through its progress (finished files with their
// whole size, queued ones with the size they were submitted with), so the
// share does not fall back when a file starts or finishes; a folder still
// being scanned can still grow its total. Tasks of a group are not counted
// again; other active tasks count their own bytes, or items. With active work
// and nothing counted yet it is indeterminate; with none, empty.
func taskbarProgress(ts []Task, gs []core.GroupProgress) mygo.ProgressBar {
	var bytes, bytesDone, items, itemsDone int64
	active := len(gs) > 0
	inGroup := make(map[string]bool, len(gs))
	for _, g := range gs {
		inGroup[g.ID] = true
		bytes, bytesDone = bytes+g.BytesTotal, bytesDone+g.BytesDone
		items, itemsDone = items+int64(g.Files), itemsDone+int64(g.FilesFinished())
	}
	for _, t := range ts {
		if taskGroup(t) != 0 {
			continue
		}
		active = true
		if inGroup[t.GroupID] && t.GroupID != "" && (t.Kind != core.KindOther || isScanTask(t)) {
			continue // the group's progress has it
		}
		bytes, bytesDone = bytes+t.BytesTotal, bytesDone+t.BytesDone
		items, itemsDone = items+int64(t.Items), itemsDone+int64(t.ItemsDone)
	}
	step := func(done, total int64) mygo.ProgressBar {
		v := math.Round(float64(done)/float64(total)*200) / 200
		return mygo.ProgressBar{State: mygo.ProgressNormal, Value: max(0, min(1, v))}
	}
	switch {
	case !active:
		return mygo.ProgressBar{}
	case bytes > 0:
		return step(bytesDone, bytes)
	case items > 0:
		return step(itemsDone, items)
	}
	return mygo.ProgressBar{State: mygo.ProgressIndeterminate}
}

// syncProgress runs after queued updates, even while the window is not drawing.
func (a *app) syncProgress() {
	if p := a.tv.progress; p != a.progressShown {
		a.progressShown = p
		a.progressSet(p)
	}
}

// transfersBar is the one-line strip shown when the panel is collapsed and the
// list has tasks; with no task at all it is not built (see view), and the
// status bar's transfer counts are the way to the panel.
func (a *app) transfersBar() {
	bar := ui.Row().Style(
		style.Height(collapsedBar), style.Padding(0, 16), style.Gap(8), style.Align(style.Center),
		style.BorderColor(style.Palette.Border), style.Background(style.Palette.Background), style.BorderWidth(1, 0, 0, 0),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	bar.Children(func() {
		ui.Icon(icons.Get("chevron-up")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
		ui.Text(func() string {
			a.langRev.Get()
			return locales.TransfersTitle()
		}).Style(style.FontWeight(600), style.FontSize(sizeBody), style.TextColor(style.Palette.Text))
		// Three counts, each its own text.
		summaryText := func(i int) func() string {
			return func() string {
				a.tasksRev.Get()
				a.langRev.Get()
				n := a.tv.n
				switch i {
				case 0:
					return locales.TransfersSummaryActive(fmt.Sprint(n[0]))
				case 1:
					return locales.TransfersSummaryCompleted(fmt.Sprint(n[1]))
				default:
					return locales.TransfersSummaryFailed(fmt.Sprint(n[2]))
				}
			}
		}
		for i := 0; i < 3; i++ {
			if i > 0 {
				ui.Text("·").Key(i).Style(style.FontSize(sizeSecondary), fgTok(func(k tokens) style.Color { return k.TextSubtle }))
			}
			countText("summary-"+fmt.Sprint(i), summaryText(i), style.Palette.TextMuted)
		}
	})
	bar.OnClick(func() {
		a.setTransfersOpen(true)
	})
}

// Column widths of a transfer row (transfers panel).
const (
	colProgress = 160
	colBytes    = 128
	colSpeed    = 112
	rowGap      = 12
	// groupRowH is a group's row: two lines of text in the number columns.
	groupRowH = 44
	// memberIndent moves a group's files in from the group's own row.
	memberIndent = 24
	// maxTaskRows bounds the rows built per frame; a folder upload can queue
	// thousands of files.
	maxTaskRows = 200
)

type trListItem struct {
	row  trRow
	lang uint64
}

// transfersPanel is the collapsible bottom panel: a 32px header with text
// filter tabs, then 32px rows.
func (a *app) transfersPanel() {
	rowsMemo := ui.NewMemoFunc(func() []trListItem {
		a.tasksRev.Get()
		lang := a.langRev.Get()
		tab := a.transTabSig.Get()
		var rows []trRow
		var more int
		if tab == 0 {
			rows, more = a.tv.active, a.tv.activeMore
		} else if tab-1 < len(a.tv.finished) {
			list := a.tv.finished[tab-1]
			more = a.tv.finishedMore[tab-1]
			rows = make([]trRow, len(list))
			for i, t := range list {
				rows[i] = trRow{kind: trTask, t: t}
			}
		}
		n := len(rows)
		if more > 0 {
			n++
		}
		out := make([]trListItem, 0, n)
		for _, r := range rows {
			out = append(out, trListItem{row: r, lang: lang})
		}
		if more > 0 {
			out = append(out, trListItem{row: trRow{kind: trMore, n: more}, lang: lang})
		}
		return out
	}, nil)
	hasRows := ui.NewMemo(func() bool { return len(rowsMemo.Get()) > 0 })

	ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0),
		style.Background(style.Palette.Background),
		style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Row().Style(style.Height(32), style.Padding(0, 8, 0, 16), style.Gap(16), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(func() string {
				a.langRev.Get()
				return locales.TransfersTitle()
			}).Style(style.FontWeight(600), style.FontSize(sizeBody), style.TextColor(style.Palette.Text))
			tabs := ui.TabsBase(a.transTabSig)
			line := newMarkGroup()
			tabs.List.Style(style.Height(32), style.Gap(16), style.Align(style.Center)).Children(func() {
				for i := 0; i < 3; i++ {
					idx := i
					labelFn := func() string {
						a.tasksRev.Get()
						a.langRev.Get()
						n := a.tv.n
						switch idx {
						case 0:
							return locales.TransfersTabActive(fmt.Sprint(n[0]))
						case 1:
							return locales.TransfersTabCompleted(fmt.Sprint(n[1]))
						default:
							return locales.TransfersTabFailed(fmt.Sprint(n[2]))
						}
					}
					on := func() bool { return a.transTabSig.Get() == idx }
					tab := tabs.Tab().Group().Label(labelFn).Style(
						style.Height(32), style.Align(style.Center), style.Justify(style.Center),
					)
					tab.Children(func() {
						ui.Text(labelFn).Style(
							style.FontSize(sizeSecondary), style.FontWeight(400),
							style.TextColor(style.Palette.TextMuted),
							style.GroupHover(style.TextColor(style.Palette.Text)),
							style.When(on, style.FontWeight(500), style.TextColor(style.Palette.Text)),
							style.SingleLine(true), style.FontFeatures("tnum"),
						)
						tabIndicator(line, idx, on, tab)
					})
				}
			})
			ui.Spacer()
			ui.Show(func() bool {
				a.tasksRev.Get()
				return a.transTabSig.Get() == 0 && a.tv.pausable
			}, func() {
				ui.DynamicOn(a.langRev.Get, func(uint64) {
					ghostButton(icons.Get("pause"), locales.TransfersPauseAll(), locales.TransfersPauseAll(), false).Style(style.Height(24)).OnClick(a.svc.PauseAll)
				})
			})
			ui.Show(func() bool {
				a.tasksRev.Get()
				return a.transTabSig.Get() == 0 && a.tv.paused
			}, func() {
				ui.DynamicOn(a.langRev.Get, func(uint64) {
					ghostButton(icons.Get("play"), locales.TransfersResumeAll(), locales.TransfersResumeAll(), false).Style(style.Height(24)).OnClick(a.svc.ResumeAll)
				})
			})
			ui.DynamicOn(a.langRev.Get, func(uint64) {
				ghostButton(nil, locales.TransfersClearFinished(), locales.TransfersClearFinished(), false).
					Disabled(func() bool {
						a.tasksRev.Get()
						return a.tv.n[1] == 0 && a.tv.n[2] == 0
					}).
					Style(style.Height(24)).
					OnClick(a.clearFinished)
				iconButton(icons.Get("chevron-down"), locales.TransfersCollapse()).OnClick(func() {
					a.setTransfersOpen(false)
				})
			})
		})
		hairline()
		// The Active tab is in queue order (running, then paused, then queued;
		// oldest first within each), the finished tabs newest first; all of it
		// was worked out when the tasks last changed (rebuildTransfers).
		ui.Show(hasRows, func() {
			paneScroll(func() {
				ui.For(rowsMemo, func(it trListItem) string { return it.row.key() }, func(it trListItem) {
					r := it.row
					switch r.kind {
					case trGroup:
						a.groupRow(r.g)
					case trQueued:
						a.memberLine(locales.TransfersGroupQueued(groupInt(r.n)))
					case trPaused:
						a.memberLine(locales.TransfersGroupPaused(groupInt(r.n)))
					case trMore:
						ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 16), style.Align(style.Center)).Children(func() {
							subtleText(locales.TransfersMore(groupInt(r.n)))
						})
					default:
						a.taskRow(r.t, r.member)
					}
				})
			})
		}, func() {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				mutedText(func() string {
					a.langRev.Get()
					return []string{locales.TransfersEmptyActive(), locales.TransfersEmptyCompleted(), locales.TransfersEmptyFailed()}[a.transTabSig.Get()]
				})
			})
		})
	})
}

// progressBar is the fixed 160x4 bar; frac is 0..1, danger paints it Danger.
// The fill snaps to the whole pixel of each new fraction. It does not ease: a
// task reports about ten times a second and the bar is 160 px wide, so a
// report moves it by a pixel or two at most, while an ease that its next
// target interrupts never settles, and the window would draw (and rebuild its
// view) at the display's rate for as long as a transfer runs.
func progressBar(frac float64, danger bool) {
	fill := style.Palette.Accent
	if danger {
		fill = style.Palette.Danger
	}
	frac = max(0, min(1, frac))
	ui.Box().Style(style.Width(colProgress), style.Height(4), style.Radius(RadiusBar), style.Background(style.Palette.Border), style.NoShrink(true), style.Overflow(style.Clip)).Children(func() {
		ui.Box().Style(style.Height(4), style.Radius(RadiusBar), style.Width(float32(math.Round(frac*colProgress))), style.Background(fill))
	})
}

// taskProgress is the fraction done and the "x of y" text: bytes when the task
// moves bytes, items otherwise.
func taskProgress(t Task) (frac float64, text string) {
	switch {
	case t.BytesTotal > 0:
		return float64(t.BytesDone) / float64(t.BytesTotal), locales.TransfersBytesOf(humanBytes(t.BytesDone), humanBytes(t.BytesTotal))
	case t.Items > 0:
		return float64(t.ItemsDone) / float64(t.Items), locales.TransfersItemsOf(groupInt(t.ItemsDone), groupInt(t.Items))
	}
	return 0, "—"
}

// taskRow is one task; member indents it under its group's row.
func (a *app) taskRow(t Task, member bool) {
	var icon, direction string
	switch t.Kind {
	case core.KindUpload:
		icon, direction = "arrow-up", locales.TransfersUpload()
	case core.KindDownload:
		icon, direction = "arrow-down", locales.TransfersDownload()
	default:
		icon, direction = "layers", locales.TransfersTask()
	}
	// The right padding leaves the scroll bar its own gutter, clear of the
	// cancel / retry buttons.
	left := float32(16)
	if member {
		left += memberIndent
	}
	row := ui.Row().Key("task:"+t.ID).Style(
		style.Width(style.Fill), style.Height(32), style.Padding(0, scrollGutter+2, 0, left), style.Gap(rowGap), style.Align(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	frac, progress := taskProgress(t)
	bytesCell := func(s string) {
		ui.Text(s).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Width(colBytes), style.NoShrink(true), style.TextAlign(style.End))
	}
	speedCell := func(s string) {
		ui.Text(s).Style(style.FontSize(sizeSecondary), fgTok(func(k tokens) style.Color { return k.TextSubtle }), style.SingleLine(true), style.Width(colSpeed), style.NoShrink(true))
	}
	tip := t.Title
	if t.Detail != "" {
		tip += "  " + t.Detail
	}
	row.Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true)).Tooltip(direction)
		tipIfCut(ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(120), style.Gap(8), style.Align(style.Center)), tip).Children(func() {
			ui.Text(t.Title).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(style.Percent(70)))
			if t.Detail != "" {
				ui.Text(t.Detail).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0))
			}
		})
		switch taskGroup(t) {
		case 0:
			switch t.Status {
			case core.StatusQueued, core.StatusPaused:
				label := locales.TransfersQueued()
				if t.Status == core.StatusPaused {
					label = locales.TransfersPaused()
				}
				ui.Row().Style(style.Width(colProgress), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
					if t.Status == core.StatusPaused {
						ui.Icon(icons.Get("pause")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					}
					ui.Text(label).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
				})
				bytesCell("")
				speedCell("")
			default:
				progressBar(frac, false)
				bytesCell(progress)
				switch {
				case t.Phase != "":
					speedCell(phaseLabel(t.Phase)) // no bytes move: say what happens instead
				case t.BytesTotal > 0:
					speedCell(formatSpeed(t.Speed) + " · " + formatETA(t.BytesDone, t.BytesTotal, t.Speed))
				default:
					speedCell("")
				}
			}
			switch {
			case t.Status == core.StatusPaused:
				iconButton(icons.Get("play"), locales.TransfersResume()).OnClick(func() {
					a.resumeTask(t.ID)
				})
			case t.Pausable:
				iconButtonTip(icons.Get("pause"), locales.TransfersPause(), locales.TransfersPauseTip()).OnClick(func() {
					a.pauseTask(t.ID)
				})
			default:
				ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true)) // keeps the cancel buttons in one column
			}
			iconButton(icons.Get("x"), locales.CommonCancel()).OnClick(func() {
				a.cancelTask(t.ID)
			})
		case 1:
			ui.Row().Style(style.Width(colProgress), style.NoShrink(true)).Children(func() {
				ui.Icon(icons.Get("check")).Style(style.FontSize(14), style.TextColor(style.Palette.Success))
			})
			if t.BytesTotal > 0 {
				bytesCell(humanBytes(t.BytesTotal))
			} else {
				bytesCell(locales.CommonItems(t.Items))
			}
			speedCell("")
			ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true))
		default:
			label := t.Err
			// A cancel is the user's own doing, not an error: the recent
			// operations list draws it with an x in TextMuted, so does this.
			icon, col := "circle-alert", style.Palette.Danger
			switch {
			case t.Status == core.StatusCanceled:
				label, icon, col = locales.TransfersCanceled(), "x", style.Palette.TextMuted
			case label == "" && t.Status == core.StatusPartiallyFailed:
				label = locales.TransfersItemsFailed(fmt.Sprint(t.ItemsFailed), fmt.Sprint(t.Items))
			case label == "":
				label = locales.TransfersFailed()
			}
			tipIfCut(ui.Row().Style(style.Width(colProgress+colBytes+colSpeed+2*rowGap), style.NoShrink(true), style.Gap(6), style.Align(style.Center)), label).Children(func() {
				ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(col), style.NoShrink(true))
				ui.Text(label).Style(style.FontSize(sizeSecondary), style.TextColor(col), style.SingleLine(true), style.MinWidth(0))
			})
			iconButton(icons.Get("rotate-cw"), locales.CommonRetry()).OnClick(func() {
				a.retryTask(t.ID)
			})
		}
	})
}

// groupRow is the summary row of a transfer of many files (or of one whose scan
// is not done): its name and destination, the progress over all bytes known so
// far, the files done of the files known, the summed speed, and the buttons
// that pause, resume and cancel the whole group. Its running and paused files
// follow as member rows.
func (a *app) groupRow(g core.GroupProgress) {
	icon, direction := "arrow-up", locales.TransfersUpload()
	if g.Kind == core.KindDownload {
		icon, direction = "arrow-down", locales.TransfersDownload()
	}
	title := groupTitle(g)
	tip := title
	if g.Detail != "" {
		tip += "  " + g.Detail
	}
	row := ui.Row().Key("group:"+g.ID).Style(
		style.Width(style.Fill), style.Height(groupRowH), style.Padding(0, scrollGutter+2, 0, 16), style.Gap(rowGap), style.Align(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	// Two lines in the number columns: the files above the bytes, the speed
	// above the hint that the total still grows.
	cell := func(w float32, end bool, top, bottom string, topColor, bottomColor style.Attr) {
		line := func(i int, text string, colAttr style.Attr) {
			attrs := []style.Attr{style.FontSize(sizeSecondary), colAttr, style.SingleLine(true), style.MinWidth(0)}
			if end {
				attrs = append(attrs, style.TextAlign(style.End))
			}
			ui.Text(text).Key(i).Style(attrs...)
		}
		ui.Column().Style(style.Width(w), style.NoShrink(true)).Children(func() {
			line(0, top, topColor)
			line(1, bottom, bottomColor)
		})
	}
	var frac float64
	bytes := ""
	if g.BytesTotal > 0 {
		frac = float64(g.BytesDone) / float64(g.BytesTotal)
		bytes = locales.TransfersBytesOf(humanBytes(g.BytesDone), humanBytes(g.BytesTotal))
	}
	speed, hint := "", ""
	if g.Scanning && !g.Paused {
		hint = locales.TransfersScanning()
	}
	if !g.Paused && g.FilesRunning > 0 && g.BytesTotal > 0 {
		speed = formatSpeed(g.Speed) + " · " + formatETA(g.BytesDone, g.BytesTotal, g.Speed)
	}
	mutedAttr := style.TextColor(style.Palette.TextMuted)
	subtleAttr := fgTok(func(k tokens) style.Color { return k.TextSubtle })
	row.Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true)).Tooltip(direction)
		tipIfCut(ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(120), style.Gap(8), style.Align(style.Center)), tip).Children(func() {
			ui.Text(title).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(style.Percent(70)))
			if g.Detail != "" {
				ui.Text(g.Detail).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0))
			}
		})
		if g.Paused {
			ui.Row().Style(style.Width(colProgress), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Get("pause")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
				ui.Text(locales.TransfersPaused()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
			})
		} else {
			progressBar(frac, false) // empty while nothing is known
		}
		cell(colBytes, true, groupFilesText(g), bytes, mutedAttr, subtleAttr)
		cell(colSpeed, false, speed, hint, subtleAttr, subtleAttr)
		switch {
		case g.Paused:
			iconButton(icons.Get("play"), locales.TransfersResumeGroup()).OnClick(func() {
				a.resumeGroup(g.ID)
			})
		case g.Pausable:
			iconButtonTip(icons.Get("pause"), locales.TransfersPauseGroup(), locales.TransfersPauseGroupTip()).OnClick(func() {
				a.pauseGroup(g.ID)
			})
		default:
			ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true))
		}
		iconButton(icons.Get("x"), locales.TransfersCancelGroup()).OnClick(func() {
			a.cancelGroup(g.ID)
		})
	})
}

// memberLine is a muted line under a group that counts files instead of
// listing them: those waiting for their turn, or paused with the group.
func (a *app) memberLine(text string) {
	ui.Row().Style(style.Width(style.Fill), style.Height(24), style.Padding(0, scrollGutter+2, 0, 16+memberIndent+14+rowGap), style.Align(style.Center)).Children(func() {
		subtleText(text)
	})
}
