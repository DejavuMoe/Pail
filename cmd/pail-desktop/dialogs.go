package main

import (
	"reflect"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) dialogs() {
	act := a.watchActionDialogs()
	a.mgFrame()
	a.deleteDialog(act.del)
	a.folderDialog(act.folder)
	a.accountDialog()
	a.linkDialogs()   // over the account form, whose "Fill in from a setup link…" opens the paste dialog
	a.bucketDialogs() // under the confirmation, which a bucket dialog can open
	a.objOpsDialogs()
	a.confirmDialog(act.confirm)
	a.syncDiscardDialog()
	a.vaultDialogs() // so the unlock dialog is above whatever asked for it
	a.keysDialog()
	a.aboutDialog()
	a.aliasDialog()   // a small dialog that opens nothing: only the palette is above it
	a.paletteDialog() // last: the palette is above everything
}

// Dialog geometry: the card is at most the window
// height minus dialogMargin; the title and the footer never scroll; the body
// scrolls between them with its scroll bar in a right-hand gutter.
const (
	dialogMargin = 64
	dialogPad    = 20
	// scrollGutter is the room the body keeps on its right: the bar (6) plus 6.
	scrollGutter = 12
	// scrollBarInset moves the bar in from the card edge, into that gutter.
	scrollBarInset = 2
)

// dialog shows one 440px card over the Scrim backdrop: a fixed title, a
// scrolling body and a fixed footer.
func dialog[T ui.StringValue](open *ui.Signal[bool], title T, body, footer func()) {
	dialogW(open, title, 440, body, footer)
}

// dialogW is dialog with a card width of 440 to 520.
//
// The footer holds the buttons (buttonRow) and any result line; it may be nil
// for a dialog that has none. Both dividers are 1px Border lines and appear
// only while the body can scroll; otherwise they are transparent so the layout
// does not jump.
func dialogW[T ui.StringValue](open *ui.Signal[bool], title T, width float32, body, footer func()) {
	dialogWHead(open, title, nil, width, body, footer)
}

// dialogWHead is dialogW whose title row also holds extra (dialogHeader),
// such as a headerAction at its right end.
func dialogWHead[T ui.StringValue](open *ui.Signal[bool], title T, extra func(), width float32, body, footer func()) {
	size := ui.Current().Size()
	if body == nil {
		body = func() {}
	}
	key := ui.Untrack(func() string { return readStringValue(title) })
	modalLayer(key, open, ldScrim, func(backdrop, panel ui.Element) {
		panel.TabStop(false).FocusRing(false)
		st := ui.NewScrollState()
		dialogFrame(panel, width, size.Peek().Height)
		panel.Style(s.MaxHeight(func() float32 { return max(240, size.Get().Height-dialogMargin) }))
		dialogHeader(title, extra)
		overflow := func() bool { return st.MaxY() > 0 }
		divider(overflow)
		ui.ScrollView().TrackScroll(st).Style(s.Shrink(1), s.MinHeight(0)).ScrollbarInsets(s.Pad(0, scrollBarInset, 0, 0)).Children(func() {
			// 12 + 8 under the title, 8 + 12 over the footer: the same 20 both ways.
			ui.Column().Style(s.Padding(8, dialogPad, 8, dialogPad), s.Gap(16)).Children(body)
		})
		divider(overflow)
		dialogFooter(footer)
	})
}

// dialogFrame styles the card: width, no padding (the parts pad themselves),
// a height cap of the window minus dialogMargin, and the overlayDialog
// surface (radius 10, shadow or outline from the tokens).
func dialogFrame(panel ui.Element, width, winH float32) {
	panel.Style(s.Width(width), s.MaxHeight(max(240, winH-dialogMargin)), s.Overflow(s.Clip))
	overlayPanel(panel, overlayDialog)
}

// dialogHeader is the fixed title row of a dialog; extra, when not nil, adds
// quiet text after the title (the bucket name in bucket settings). The row
// lines up its texts by their baselines: centred, a 12-13px text after the
// 15px title sat a pixel above the title's baseline.
func dialogHeader[T ui.StringValue](title T, extra func()) {
	ui.Row().Style(s.Padding(dialogPad, dialogPad, 12, dialogPad), s.Gap(8), s.Align(s.Baseline), s.NoShrink(true)).Children(func() {
		sectionTitle(title)
		if extra != nil {
			extra()
		}
	})
}

// dialogFooter is the fixed bottom row of a dialog (its buttons and any result
// line); a nil footer draws nothing.
func dialogFooter(footer func()) {
	if footer != nil {
		ui.Column().Style(s.Padding(12, dialogPad, dialogPad, dialogPad), s.Gap(8), s.NoShrink(true)).Children(footer)
	}
}

// divider is a 1px full-width separator that is only drawn when on.
func divider[B s.BoolValue](on B) {
	ui.Box().Style(s.Height(1), s.NoShrink(true), s.When(on, s.Background(s.Palette.Border)))
}

// fieldRow is one line of the scope grid: 12px subtle label, 13px value.
func fieldRow(label, value string, monospace bool) {
	fieldRowC(label, value, monospace, false)
}

// fieldRowC is fieldRow with the value optionally in the Danger color.
func fieldRowC(label, value string, monospace, danger bool) {
	ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(secondaryText, s.Width(64), s.NoShrink(true))
		col := s.Palette.Text
		if danger {
			col = s.Palette.Danger
		}
		sz := sizeBody
		if monospace {
			sz = sizeSecondary
		}
		v := tipIfCut(ui.Text(value).Style(s.FontSize(sz), s.TextColor(col), s.Grow(1), s.MinWidth(0), s.SingleLine(true)), value)
		if monospace {
			mono(v)
		}
	})
}

// The delete, new folder and confirm dialogs show state that actions.go keeps
// in plain fields (a.del, a.folderDlg, a.confirm) and refreshes through
// notifyDlg. watchActionDialogs reads that state into stores of their own, in
// one watch on the revision, and writes a store only when its snapshot
// differs; the views read the stores. The watch is the one tracked read of
// the revision left in this file: it goes when actions.go has stores.

// delView is what the delete dialog shows of a.del.
type delView struct {
	keys  []string
	loc   Scope
	acct  string
	state int
	est   core.Estimate
	err   string
}

// folderView is what the new folder dialog shows of a.folderDlg.
type folderView struct {
	name string
	err  string
	busy bool
}

// confirmView is what the confirm dialog shows of a.confirm.
type confirmView struct {
	title      string
	rows       []KV
	message    string
	action     string
	danger     bool
	dangerRows []string
}

// actionDialogs are the stores of the three dialogs.
type actionDialogs struct {
	del     *ui.Store[delView]
	folder  *ui.Store[folderView]
	confirm *ui.Store[confirmView]
}

// snapshots reads the plain state.
func (a *app) snapshotDelete() delView {
	d := &a.del
	return delView{keys: d.keys, loc: d.loc, acct: a.account().Name, state: d.state, est: d.est, err: d.err}
}

func (a *app) snapshotFolder() folderView {
	return folderView{name: a.folderDlg.name, err: a.folderDlg.err, busy: a.folderDlg.busy}
}

func (a *app) snapshotConfirm() confirmView {
	c := &a.confirm
	return confirmView{title: c.title, rows: c.rows, message: c.message, action: c.action, danger: c.danger, dangerRows: c.dangerRows}
}

// setIfChanged writes v into st when it differs from what st holds.
func setIfChanged[T any](st *ui.Store[T], v T) {
	if !reflect.DeepEqual(st.Peek(), v) {
		st.Set(v)
	}
}

func (a *app) watchActionDialogs() actionDialogs {
	m := actionDialogs{
		del:     ui.NewStore(a.snapshotDelete()),
		folder:  ui.NewStore(a.snapshotFolder()),
		confirm: ui.NewStore(a.snapshotConfirm()),
	}
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		setIfChanged(m.del, a.snapshotDelete())
		setIfChanged(m.folder, a.snapshotFolder())
		setIfChanged(m.confirm, a.snapshotConfirm())
	})
	return m
}

// deleteDialog confirms deleting the selection: scope grid, key list,
// summary line and a Danger button.
func (a *app) deleteDialog(st *ui.Store[delView]) {
	count := st.Select(func(v *delView) int { return len(v.keys) })
	counting := st.Select(func(v *delView) bool { return v.state == delCounting })
	dialog(a.delOpenSig, func() string {
		return locales.DialogsDeleteTitle(locales.CommonItems(count.Get()))
	}, func() {
		ui.Dynamic(func() {
			v := st.Get()
			ui.Column().Style(s.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), v.acct, false)
				fieldRow(locales.CommonBucket(), v.loc.Bucket, false)
				prefix := v.loc.Prefix
				if prefix == "" {
					prefix = locales.DialogsBucketRoot()
				}
				fieldRow(locales.CommonPrefix(), prefix, v.loc.Prefix != "")
			})
			well(ui.Column().Style(s.Gap(2), s.Padding(8, 10))).Children(func() {
				for i, key := range v.keys {
					if i == 5 {
						ui.Text(locales.DialogsMore(groupInt(len(v.keys) - 5))).Style(secondaryText)
						break
					}
					mono(tipIfCut(ui.Text(key).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true)).TruncateStart(), key))
				}
			})
			ui.Column().Style(s.Gap(2)).Children(func() {
				countLine(v.state == delCounting, (&deleteState{state: v.state, est: v.est}).summary())
				if v.state == delFailed {
					mutedText(v.err)
				}
				mutedText(locales.CommonUndoneWarning())
			})
		})
	}, func() {
		ui.Dynamic(func() {
			confirmButtons(dangerButton, locales.DialogsDeleteButton(locales.CommonItems(count.Get())), counting.Get, a.closeDelete, a.confirmDelete)
		})
	})
}

// folderDialog creates a folder with inline validation.
func (a *app) folderDialog(st *ui.Store[folderView]) {
	invalid := st.Select(func(v *folderView) bool {
		return strings.TrimSpace(v.name) == "" || a.folderError(strings.TrimSpace(v.name)) != "" || v.busy
	})
	dialog(a.newFolderSig, func() string {
		return locales.DialogsNewFolder()
	}, func() {
		nameSig := ui.NewSignal(st.Peek().name)
		ui.Watch(func() string { return st.Get().name }, func(v, _ string) {
			if nameSig.Peek() != v {
				nameSig.Set(v)
			}
		})
		ui.Dynamic(func() {
			sc := a.scopeSig.Get()
			fieldRow(locales.DialogsIn(), sc.Bucket+"/"+sc.Prefix, true)
		})
		errText := func() string {
			v := st.Get()
			name := strings.TrimSpace(nameSig.Get())
			if name != "" {
				if e := a.folderError(name); e != "" {
					return e
				}
			}
			return v.err
		}
		ui.Column().Style(s.Gap(4)).Children(func() {
			in := inputBox(nameSig, locales.DialogsFolderName(), locales.DialogsFolderName(), inputOpts{
				focus:     true,
				invalidFn: func() bool { return errText() != "" },
			})
			in.OnChange(func() {
				a.folderDlg.name = nameSig.Peek()
				a.folderDlg.err = ""
				st.Update(func(v *folderView) { v.name, v.err = a.folderDlg.name, "" })
			})
			in.OnSubmit(func() {
				a.confirmNewFolder()
			})
			ui.Text(errText).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger), s.Height(16))
		})
	}, func() {
		confirmButtons(primaryButton, locales.CommonCreate(), invalid.Get, a.closeNewFolder, a.confirmNewFolder)
	})
}

// confirmDialog is the generic confirmation: scope grid, a message and a
// Danger (or primary) button.
func (a *app) confirmDialog(st *ui.Store[confirmView]) {
	title := st.Select(func(v *confirmView) string { return v.title })
	dialog(a.confirmOpenSig, title.Get, func() {
		ui.Dynamic(func() {
			v := st.Get()
			if len(v.rows) > 0 {
				ui.Column().Style(s.Gap(8)).Children(func() {
					for _, r := range v.rows {
						fieldRowC(r.Key, r.Value, false, slices.Contains(v.dangerRows, r.Key))
					}
				})
			}
			if v.message != "" {
				ui.Text(v.message).Style(secondaryText)
			}
		})
	}, func() {
		ui.Dynamic(func() {
			v := st.Get()
			solid := primaryButton
			if v.danger {
				solid = dangerButton
			}
			confirmButtons(solid, v.action, false, func() { a.setConfirmOpen(false) }, func() {
				run := a.confirm.run
				a.setConfirmOpen(false)
				if run != nil {
					run()
				}
			})
		})
	})
}
