package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The list of recent operations:
// clicking the time in the status bar opens it above the bar. Each line is one
// operation the user started (loading the buckets, opening a folder, an upload,
// a download, a delete) with how it ended and how long it took. It is not the
// diagnostic log: it keeps no request details, lives in memory only, and is
// gone when Pail quits. How many lines it keeps, and whether it survives a
// change of account, are settings (optime.go has the recording).

const (
	opsPanelW = 400 // the popover's width
	opsHeadH  = 36  // its title row
	opsRowH   = 44  // one operation: two lines of text
	opsMaxH   = 360 // the most it grows to before its lines scroll
	opsEmptyH = 96  // the body of an empty list
)

// name says what the operation was, in the language shown now.
func (e opEntry) name() string {
	switch e.what {
	case tookBuckets:
		return locales.RecentOpsBuckets()
	case tookUpload:
		return locales.RecentOpsUpload()
	case tookDownload:
		return locales.RecentOpsDownload()
	case tookDelete:
		return locales.RecentOpsDelete()
	}
	return locales.RecentOpsList()
}

// stateText says how it ended.
func (e opEntry) stateText() string {
	switch e.state {
	case opFailed:
		return locales.RecentOpsStateFailed()
	case opCanceled:
		return locales.RecentOpsStateCanceled()
	}
	return locales.RecentOpsStateDone()
}

// took is how long it took; "—" for one that never ran.
func (e opEntry) took() string {
	if !e.ran {
		return "—"
	}
	return humanDuration(e.d)
}

// label is the line as assistive technology reads it.
func (e opEntry) label() string {
	if !e.ran {
		return locales.RecentOpsRowNoTime(e.name(), e.stateText())
	}
	return locales.RecentOpsRow(e.name(), e.stateText(), e.took())
}

// detail is the second line: how it ended when that is not plainly a success,
// what it did to how many items, where, and (with several accounts in the
// list) for which account. A failure that counted its failed items says so in
// that count; one that did not says "Failed" and why.
func (e opEntry) detail(withAccount bool) string {
	var parts []string
	if e.state == opCanceled {
		parts = append(parts, locales.RecentOpsStateCanceled())
	}
	if e.state == opFailed && e.bad == 0 {
		parts = append(parts, locales.RecentOpsStateFailed())
	}
	switch e.what {
	case tookList:
		if e.state == opDone {
			parts = append(parts, locales.CommonItems(e.n))
		}
	case tookUpload, tookDownload:
		if e.n > 0 {
			parts = append(parts, locales.CommonFiles(e.n))
		}
	case tookDelete:
		if e.n > 0 {
			parts = append(parts, locales.CommonObjects(e.n))
		}
	}
	if e.bad > 0 {
		parts = append(parts, locales.RecentOpsFailedN(strconv.Itoa(e.bad)))
	}
	if e.state == opFailed && e.err != "" {
		parts = append(parts, oneLine(e.err))
	}
	if e.where != "" {
		parts = append(parts, e.where)
	}
	if withAccount && e.accountName != "" {
		parts = append(parts, e.accountName)
	}
	return strings.Join(parts, " · ")
}

// oneLine folds the line breaks of an error into spaces, so that it reads as
// one line under a name.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clock is when it ended: the time today, the date and time on another day.
func (e opEntry) clock(now time.Time) string {
	t := e.at.Local()
	if y, m, d := t.Date(); now.Local().Year() == y && now.Local().Month() == m && now.Local().Day() == d {
		return t.Format("15:04:05")
	}
	return t.Format("01-02 15:04")
}

// opIcon is the icon and colour of how an operation ended: three shapes, so
// that the colour is not the only cue.
func opIcon(st opState) (name string, col style.Color) {
	switch st {
	case opFailed:
		return "circle-alert", style.Palette.Danger
	case opCanceled:
		return "x", style.Palette.TextMuted
	}
	return "circle-check", style.Palette.Success
}

// severalAccounts reports whether the list holds operations of more than one
// account, which is when each line names its account.
func severalAccounts(ops []opEntry) bool {
	for _, e := range ops {
		if e.account != ops[0].account {
			return true
		}
	}
	return false
}

// capOps is ops capped to the RecentOps setting, newest kept, without changing
// the list: a lowered limit shows at once, and the next record trims it.
func (a *app) capOps(ops []opEntry) []opEntry {
	if over := len(ops) - a.opsLimit(); over > 0 {
		ops = ops[over:]
	}
	return ops
}

// recentOpsPopover shows the list over the status bar while a.opsOpenSig is
// set, anchored to the time (anchor), newest operation first. Clicking outside
// it or pressing Escape closes it.
func (a *app) recentOpsPopover(anchor ui.Element) {
	c := ui.Current()
	winSize := c.Size()
	ui.Watch(a.opsOpenSig.Get, func(on, _ bool) {
		if on {
			a.trimOps() // a lowered limit shows at once
		}
	})
	ui.PopoverBase(anchor, a.opsOpenSig, func(panel ui.Element) {
		opsMemo := ui.NewMemoFunc(func() []opEntry {
			ops := a.opsSig.Get()
			a.toolRev.Get() // the RecentOps setting, which Settings announces through notifyTool
			return a.capOps(ops)
		}, sameSlice[opEntry])
		count := ui.NewMemo(func() int { return len(opsMemo.Get()) })
		hasOps := ui.NewMemo(func() bool { return count.Get() > 0 })
		multi := ui.NewMemo(func() bool { return severalAccounts(opsMemo.Get()) })
		tall := ui.NewMemo(func() bool {
			maxH := min(opsMaxH, winSize.Get().Height-statusBarH-16)
			return opsHeadH+1+float32(count.Get())*opsRowH+8 > maxH
		})
		panelH := ui.NewMemo(func() float32 {
			body := float32(opsEmptyH)
			if n := count.Get(); n > 0 {
				body = float32(n)*opsRowH + 8
			}
			maxH := min(opsMaxH, winSize.Get().Height-statusBarH-16)
			return min(opsHeadH+1+body, maxH)
		})
		panel.Style(
			style.Width(func() float32 { return min(opsPanelW, winSize.Get().Width-16) }),
			style.Height(panelH),
			style.Margin(4, 0, 0, 0),
		).Label(func() string {
			return locales.RecentOpsTitle()
		})
		overlayPanel(panel, overlayPopover)
		fadeIn(panel)

		ui.Row().Key("ops-head").Style(style.Height(opsHeadH), style.Padding(0, 8, 0, 12), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(func() string {
				return locales.RecentOpsTitle()
			}).Style(style.FontSize(sizeBody), style.FontWeight(600), style.TextColor(style.Palette.Text), style.SingleLine(true))
			ui.Show(hasOps, func() {
				ui.Text(func() string { return groupInt(count.Get()) }).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
			})
			ui.Spacer()
			ui.Show(hasOps, func() {
				ghostButton(nil, locales.RecentOpsClear, locales.RecentOpsClearTip, false).Style(style.Height(24)).OnClick(a.clearOps)
			})
		})
		hairline().Style(style.NoShrink(true))
		ui.Show(hasOps, func() {
			// The newest on top. The entries never change once recorded, so a row
			// is made once per operation; only its texts follow the language.
			newestFirst := func() []opEntry {
				ops := opsMemo.Get()
				out := make([]opEntry, len(ops))
				for i, e := range ops {
					out[len(ops)-1-i] = e
				}
				return out
			}
			list := ui.ScrollView().Key("ops-list").Style(style.Shrink(1), style.MinHeight(0)).
				ScrollbarInsets(style.Pad(0, scrollBarInset, 0, 0))
			list.Children(func() {
				ui.Column().Style(style.Padding(4, 4, 4, 4), style.PaddingRight(func() float32 {
					if tall.Get() {
						return scrollGutter
					}
					return 4
				})).Children(func() {
					ui.For(newestFirst, func(e opEntry) uint64 { return e.seq }, func(e opEntry) {
						a.opRow(e, multi)
					})
				})
			})
		}, func() {
			emptyBlock("history", locales.RecentOpsEmpty, "", 0)
		})
	})
}

// opRow is one operation of the list: how it ended (an icon), what it was and
// the details under it, how long it took and when it ended. withAccount says
// whether the list holds several accounts, when each line names its own.
func (a *app) opRow(e opEntry, withAccount *ui.Memo[bool]) {
	detail := func() string { return e.detail(withAccount.Get()) }
	icon, col := opIcon(e.state)
	ui.Row().Key("op:"+strconv.FormatUint(e.seq, 10)).Style(style.Height(opsRowH), style.Padding(0, 8), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).
		Label(e.label).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(col), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(e.name).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.SingleLine(true))
			ui.Show(func() bool { return detail() != "" }, func() {
				tipIfCut(ui.Text(detail).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)), detail)
			})
		})
		ui.Column().Style(style.NoShrink(true), style.Align(style.End), style.Gap(2)).Children(func() {
			ui.Text(e.took).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.FontFeatures("tnum"))
			ui.Text(e.clock(time.Now())).Style(style.FontSize(sizeSecondary), fgTok(func(k tokens) style.Color { return k.TextSubtle }), style.SingleLine(true), style.FontFeatures("tnum"))
		})
	})
}
