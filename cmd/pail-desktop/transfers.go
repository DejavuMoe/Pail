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
			a.setTransfersOpen(false)
		}
		t.seen, t.prevOpen = n, a.transfersOpenSig.Peek()
		return
	}
	if a.transfersOpenSig.Peek() != t.prevOpen && n > 0 {
		t.userCollapsed = !a.transfersOpenSig.Peek()
	}
	switch {
	case n == 0 && t.seen > 0:
		a.setTransfersOpen(false)
		t.userCollapsed = false
	case n > t.seen && !t.userCollapsed:
		a.setTransfersOpen(true)
	}
	t.seen, t.prevOpen = n, a.transfersOpenSig.Peek()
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
		ui.Text(locales.TransfersTitle).Style(style.FontWeight(600), style.FontSize(sizeBody), style.TextColor(style.Palette.Text))
		// Three counts, each its own text.
		says := [3]func(string) string{locales.TransfersSummaryActive, locales.TransfersSummaryCompleted, locales.TransfersSummaryFailed}
		for i := 0; i < 3; i++ {
			if i > 0 {
				ui.Text("·").Key(i).Style(style.FontSize(sizeSecondary), fgTok(func(k tokens) style.Color { return k.TextSubtle }))
			}
			n := a.tabCount(i)
			say := says[i]
			countText("summary-"+fmt.Sprint(i), func() string { return say(fmt.Sprint(n.Get())) }, style.Palette.TextMuted)
		}
	})
	bar.OnClick(func() {
		a.setTransfersOpen(true)
	})
}

// tabCount is the count of transfer tab i, waking only as it changes.
func (a *app) tabCount(i int) *ui.Memo[int] {
	return ui.NewMemo(func() int { return a.trShown.Get().n[i] })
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

// transfersPanel is the collapsible bottom panel: a 32px header with text
// filter tabs, then 32px rows. The rows are a ForStore over the tab's list
// (publishTransfers): a row is made once per task or group and follows it,
// and a progress event re-runs the bindings of the rows whose numbers moved.
func (a *app) transfersPanel() {
	rows := func() []trRow { return a.trLists[a.transTabSig.Get()].Get() }
	hasRows := ui.NewMemo(func() bool { return len(rows()) > 0 })

	ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0),
		style.Background(style.Palette.Background),
		style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Row().Style(style.Height(32), style.Padding(0, 8, 0, 16), style.Gap(16), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(locales.TransfersTitle).Style(style.FontWeight(600), style.FontSize(sizeBody), style.TextColor(style.Palette.Text))
			tabs := ui.TabsBase(a.transTabSig)
			line := newMarkGroup()
			says := [3]func(string) string{locales.TransfersTabActive, locales.TransfersTabCompleted, locales.TransfersTabFailed}
			// 6px of room in each tab for its focus ring, taken back from the gap and
			// the edges, so the labels stand where they did.
			tabs.List.Style(style.Height(32), style.Gap(4), style.Margin(0, -6), style.Align(style.Center)).Children(func() {
				for i := 0; i < 3; i++ {
					idx := i
					n := a.tabCount(idx)
					say := says[idx]
					labelFn := func() string { return say(fmt.Sprint(n.Get())) }
					on := func() bool { return a.transTabSig.Get() == idx }
					tab := tabs.Tab().Group().Label(labelFn).Style(
						style.Height(32), style.Padding(0, 6),
					)
					ringInside(tab)
					tab.Children(func() {
						face := ui.Box().Style(style.Height(32), style.Align(style.Center), style.Justify(style.Center))
						face.Children(func() {
							ui.Text(labelFn).Style(
								style.FontSize(sizeSecondary), style.FontWeight(400),
								style.TextColor(style.Palette.TextMuted),
								style.GroupHover(style.TextColor(style.Palette.Text)),
								style.When(on, style.FontWeight(500), style.TextColor(style.Palette.Text)),
								style.SingleLine(true), style.FontFeatures("tnum"),
							)
							tabIndicator(line, idx, on, face)
						})
					})
				}
			})
			ui.Spacer()
			ui.Show(func() bool { return a.transTabSig.Get() == 0 && a.trShown.Get().pausable }, func() {
				ghostButton(icons.Get("pause"), locales.TransfersPauseAll, locales.TransfersPauseAll, false).Style(style.Height(24)).OnClick(a.svc.PauseAll)
			})
			ui.Show(func() bool { return a.transTabSig.Get() == 0 && a.trShown.Get().paused }, func() {
				ghostButton(icons.Get("play"), locales.TransfersResumeAll, locales.TransfersResumeAll, false).Style(style.Height(24)).OnClick(a.svc.ResumeAll)
			})
			ghostButton(nil, locales.TransfersClearFinished, locales.TransfersClearFinished, false).
				Disabled(func() bool {
					n := a.trShown.Get().n
					return n[1] == 0 && n[2] == 0
				}).
				Style(style.Height(24)).
				OnClick(a.clearFinished)
			iconButton(icons.Get("chevron-down"), locales.TransfersCollapse).OnClick(func() {
				a.setTransfersOpen(false)
			})
		})
		hairline()
		// The Active tab is in queue order (running, then paused, then queued;
		// oldest first within each), the finished tabs newest first; all of it
		// was worked out when the tasks last changed (rebuildTransfers).
		ui.Show(hasRows, func() {
			paneScroll(func() {
				ui.ForStore(rows, trRow.key, func(r *ui.Store[trRow]) {
					switch r.Peek().kind { // the key says the kind, so it holds for the row's life
					case trGroup:
						a.groupRow(r)
					case trQueued:
						a.memberLine(r.Select(func(r *trRow) string { return locales.TransfersGroupQueued(groupInt(r.n)) }))
					case trPaused:
						a.memberLine(r.Select(func(r *trRow) string { return locales.TransfersGroupPaused(groupInt(r.n)) }))
					case trMore:
						ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 16), style.Align(style.Center)).Children(func() {
							subtleText(r.Select(func(r *trRow) string { return locales.TransfersMore(groupInt(r.n)) }))
						})
					default:
						a.taskRow(r)
					}
				})
			})
		}, func() {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				mutedText(func() string {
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
// view) at the display's rate for as long as a transfer runs. Given a
// function, the width is a binding: a report re-runs it, and builds nothing.
func progressBar[F float64 | func() float64](frac F, danger bool) {
	fill := style.Palette.Accent
	if danger {
		fill = style.Palette.Danger
	}
	width := func(f float64) float32 { return float32(math.Round(max(0, min(1, f)) * colProgress)) }
	var w style.Attr
	switch f := any(frac).(type) {
	case float64:
		w = style.Width(width(f))
	case func() float64:
		w = style.Width(func() float32 { return width(f()) })
	}
	ui.Box().Style(style.Width(colProgress), style.Height(4), style.Radius(RadiusBar), style.Background(style.Palette.Border), style.NoShrink(true), style.Overflow(style.Clip)).Children(func() {
		ui.Box().Style(style.Height(4), style.Radius(RadiusBar), w, style.Background(fill))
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

// taskShape is what a task row is built of: which tab it is on and which
// cells and buttons it has. A row is built anew only as its shape changes;
// its texts and its bar are bindings in them, which a progress event re-runs.
type taskShape struct {
	tab      int  // taskGroup
	waiting  bool // queued or paused, on the Active tab: a label instead of the bar
	paused   bool
	pausable bool
	canceled bool
	detail   bool
}

func shapeOf(r *trRow) taskShape {
	t := &r.t
	return taskShape{
		tab:      taskGroup(*t),
		waiting:  t.Status == core.StatusQueued || t.Status == core.StatusPaused,
		paused:   t.Status == core.StatusPaused,
		pausable: t.Pausable,
		canceled: t.Status == core.StatusCanceled,
		detail:   t.Detail != "",
	}
}

// taskRow is one task; a member is indented under its group's row.
func (a *app) taskRow(r *ui.Store[trRow]) {
	first := r.Peek()
	id, kind := first.t.ID, first.t.Kind
	direction := locales.TransfersTask
	icon := "layers"
	switch kind {
	case core.KindUpload:
		icon, direction = "arrow-up", locales.TransfersUpload
	case core.KindDownload:
		icon, direction = "arrow-down", locales.TransfersDownload
	}
	// The right padding leaves the scroll bar its own gutter, clear of the
	// cancel / retry buttons.
	left := float32(16)
	if first.member {
		left += memberIndent
	}
	text := func(fn func(t *Task) string) *ui.Memo[string] {
		return r.Select(func(r *trRow) string { return fn(&r.t) })
	}
	title := text(func(t *Task) string { return t.Title })
	detail := text(func(t *Task) string { return t.Detail })
	tip := text(func(t *Task) string {
		if t.Detail != "" {
			return t.Title + "  " + t.Detail
		}
		return t.Title
	})
	shape := r.Select(shapeOf)
	bytesCell := func(s *ui.Memo[string]) {
		ui.Text(s).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Width(colBytes), style.NoShrink(true), style.TextAlign(style.End))
	}
	speedCell := func(s *ui.Memo[string]) {
		ui.Text(s).Style(style.FontSize(sizeSecondary), fgTok(func(k tokens) style.Color { return k.TextSubtle }), style.SingleLine(true), style.Width(colSpeed), style.NoShrink(true))
	}
	blank := func() {
		ui.Box().Style(style.Width(colBytes), style.NoShrink(true))
	}
	gap := func() { ui.Box().Style(style.Width(colSpeed), style.NoShrink(true)) }
	row := ui.Row().Key("task:"+id).Style(
		style.Width(style.Fill), style.Height(32), style.Padding(0, scrollGutter+2, 0, left), style.Gap(rowGap), style.Align(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	row.Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true)).Tooltip(direction)
		tipIfCut(ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(120), style.Gap(8), style.Align(style.Center)), tip).Children(func() {
			ui.Text(title).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(style.Percent(70)))
			ui.Show(func() bool { return shape.Get().detail }, func() {
				ui.Text(detail).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0))
			})
		})
		ui.DynamicOn(shape.Get, func(sh taskShape) {
			switch sh.tab {
			case 0:
				if sh.waiting {
					ui.Row().Style(style.Width(colProgress), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
						label := locales.TransfersQueued
						if sh.paused {
							ui.Icon(icons.Get("pause")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
							label = locales.TransfersPaused
						}
						ui.Text(label).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
					})
					blank()
					gap()
				} else {
					frac := r.Select(func(r *trRow) float64 { f, _ := taskProgress(r.t); return f })
					progressBar(frac.Get, false)
					bytesCell(text(func(t *Task) string { _, s := taskProgress(*t); return s }))
					speedCell(text(func(t *Task) string {
						switch {
						case t.Phase != "":
							return phaseLabel(t.Phase) // no bytes move: say what happens instead
						case t.BytesTotal > 0:
							return formatSpeed(t.Speed) + " · " + formatETA(t.BytesDone, t.BytesTotal, t.Speed)
						}
						return ""
					}))
				}
				switch {
				case sh.paused:
					iconButton(icons.Get("play"), locales.TransfersResume).OnClick(func() {
						a.resumeTask(id)
					})
				case sh.pausable:
					iconButtonTip(icons.Get("pause"), locales.TransfersPause, locales.TransfersPauseTip).OnClick(func() {
						a.pauseTask(id)
					})
				default:
					ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true)) // keeps the cancel buttons in one column
				}
				iconButton(icons.Get("x"), locales.CommonCancel).OnClick(func() {
					a.cancelTask(id)
				})
			case 1:
				ui.Row().Style(style.Width(colProgress), style.NoShrink(true)).Children(func() {
					ui.Icon(icons.Get("check")).Style(style.FontSize(14), style.TextColor(style.Palette.Success))
				})
				bytesCell(text(func(t *Task) string {
					if t.BytesTotal > 0 {
						return humanBytes(t.BytesTotal)
					}
					return locales.CommonItems(t.Items)
				}))
				gap()
				ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true))
			default:
				// A cancel is the user's own doing, not an error: the recent
				// operations list draws it with an x in TextMuted, so does this.
				icon, col := "circle-alert", style.Palette.Danger
				if sh.canceled {
					icon, col = "x", style.Palette.TextMuted
				}
				label := text(func(t *Task) string {
					switch {
					case t.Status == core.StatusCanceled:
						return locales.TransfersCanceled()
					case t.Err != "":
						return t.Err
					case t.Status == core.StatusPartiallyFailed:
						return locales.TransfersItemsFailed(fmt.Sprint(t.ItemsFailed), fmt.Sprint(t.Items))
					}
					return locales.TransfersFailed()
				})
				tipIfCut(ui.Row().Style(style.Width(colProgress+colBytes+colSpeed+2*rowGap), style.NoShrink(true), style.Gap(6), style.Align(style.Center)), label).Children(func() {
					ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(col), style.NoShrink(true))
					ui.Text(label).Style(style.FontSize(sizeSecondary), style.TextColor(col), style.SingleLine(true), style.MinWidth(0))
				})
				iconButton(icons.Get("rotate-cw"), locales.CommonRetry).OnClick(func() {
					a.retryTask(id)
				})
			}
		})
	})
}

// groupShape is what a group's row is built of, as taskShape is a task's.
type groupShape struct {
	paused, pausable, detail bool
}

// groupRow is the summary row of a transfer of many files (or of one whose scan
// is not done): its name and destination, the progress over all bytes known so
// far, the files done of the files known, the summed speed, and the buttons
// that pause, resume and cancel the whole group. Its running and paused files
// follow as member rows.
func (a *app) groupRow(r *ui.Store[trRow]) {
	first := r.Peek().g
	id := first.ID
	icon, direction := "arrow-up", locales.TransfersUpload
	if first.Kind == core.KindDownload {
		icon, direction = "arrow-down", locales.TransfersDownload
	}
	text := func(fn func(g *core.GroupProgress) string) *ui.Memo[string] {
		return r.Select(func(r *trRow) string { return fn(&r.g) })
	}
	title := text(func(g *core.GroupProgress) string { return groupTitle(*g) })
	detail := text(func(g *core.GroupProgress) string { return g.Detail })
	tip := ui.NewMemo(func() string {
		if d := detail.Get(); d != "" {
			return title.Get() + "  " + d
		}
		return title.Get()
	})
	shape := r.Select(func(r *trRow) groupShape {
		return groupShape{paused: r.g.Paused, pausable: r.g.Pausable, detail: r.g.Detail != ""}
	})
	files := text(func(g *core.GroupProgress) string { return groupFilesText(*g) })
	bytes := text(func(g *core.GroupProgress) string {
		if g.BytesTotal > 0 {
			return locales.TransfersBytesOf(humanBytes(g.BytesDone), humanBytes(g.BytesTotal))
		}
		return ""
	})
	speed := text(func(g *core.GroupProgress) string {
		if !g.Paused && g.FilesRunning > 0 && g.BytesTotal > 0 {
			return formatSpeed(g.Speed) + " · " + formatETA(g.BytesDone, g.BytesTotal, g.Speed)
		}
		return ""
	})
	hint := text(func(g *core.GroupProgress) string {
		if g.Scanning && !g.Paused {
			return locales.TransfersScanning()
		}
		return ""
	})
	frac := r.Select(func(r *trRow) float64 {
		if r.g.BytesTotal > 0 {
			return float64(r.g.BytesDone) / float64(r.g.BytesTotal)
		}
		return 0
	})
	row := ui.Row().Key("group:"+id).Style(
		style.Width(style.Fill), style.Height(groupRowH), style.Padding(0, scrollGutter+2, 0, 16), style.Gap(rowGap), style.Align(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	// Two lines in the number columns: the files above the bytes, the speed
	// above the hint that the total still grows.
	cell := func(w float32, end bool, top, bottom *ui.Memo[string], topColor, bottomColor style.Attr) {
		line := func(i int, text *ui.Memo[string], colAttr style.Attr) {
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
	mutedAttr := style.TextColor(style.Palette.TextMuted)
	subtleAttr := fgTok(func(k tokens) style.Color { return k.TextSubtle })
	row.Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true)).Tooltip(direction)
		tipIfCut(ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(120), style.Gap(8), style.Align(style.Center)), tip).Children(func() {
			ui.Text(title).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text), style.SingleLine(true), style.NoShrink(true), style.MaxWidth(style.Percent(70)))
			ui.Show(func() bool { return shape.Get().detail }, func() {
				ui.Text(detail).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0))
			})
		})
		ui.DynamicOn(shape.Get, func(sh groupShape) {
			if sh.paused {
				ui.Row().Style(style.Width(colProgress), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Icon(icons.Get("pause")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					ui.Text(locales.TransfersPaused).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted))
				})
			} else {
				progressBar(frac.Get, false) // empty while nothing is known
			}
			cell(colBytes, true, files, bytes, mutedAttr, subtleAttr)
			cell(colSpeed, false, speed, hint, subtleAttr, subtleAttr)
			switch {
			case sh.paused:
				iconButton(icons.Get("play"), locales.TransfersResumeGroup).OnClick(func() {
					a.resumeGroup(id)
				})
			case sh.pausable:
				iconButtonTip(icons.Get("pause"), locales.TransfersPauseGroup, locales.TransfersPauseGroupTip).OnClick(func() {
					a.pauseGroup(id)
				})
			default:
				ui.Box().Style(style.Width(24), style.Height(24), style.NoShrink(true))
			}
			iconButton(icons.Get("x"), locales.TransfersCancelGroup).OnClick(func() {
				a.cancelGroup(id)
			})
		})
	})
}

// memberLine is a muted line under a group that counts files instead of
// listing them: those waiting for their turn, or paused with the group.
func (a *app) memberLine(text *ui.Memo[string]) {
	ui.Row().Style(style.Width(style.Fill), style.Height(24), style.Padding(0, scrollGutter+2, 0, 16+memberIndent+14+rowGap), style.Align(style.Center)).Children(func() {
		subtleText(text)
	})
}
