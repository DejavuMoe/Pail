package main

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Multipart uploads tool: the unfinished uploads under a bucket and prefix,
// with a multi-select Abort.

type mpState struct {
	bucket, prefix string
	loc            Scope // what the list shows
	items          []core.MultipartUpload
	loaded         bool
	loading        bool
	err            string
	gen            int
	sel            *ui.Set[string]

	// Reactive signals for MyGo 1.0 views.
	rev       *ui.Signal[uint64]
	bucketSig *ui.Signal[string]
	prefixSig *ui.Signal[string]
	itemsSig  *ui.Signal[[]core.MultipartUpload]
}

func (m *mpState) selSet() *ui.Set[string] {
	if m.sel == nil {
		m.sel = ui.NewSet[string]()
	}
	return m.sel
}

func (m *mpState) initSigs() {
	if m.rev == nil {
		m.rev = revSig()
	}
	if m.sel == nil {
		m.sel = ui.NewSet[string]()
	}
	ensureSig(&m.bucketSig, m.bucket)
	ensureSig(&m.prefixSig, m.prefix)
	if m.itemsSig == nil {
		m.itemsSig = ui.NewSignalFunc(m.items, nil)
	}
}

func (m *mpState) track() {
	if m.rev != nil {
		m.rev.Get()
	}
}

func (m *mpState) bump() {
	bumpRev(m.rev)
}

func mpColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: locales.CommonKey(), ID: "key", MinWidth: 160},
		{Title: locales.MultipartInitiated(), ID: "initiated", Width: 150, MinWidth: 100},
		{Title: locales.MultipartStorageClass(), ID: "class", Width: 130, MinWidth: 90},
		{Title: locales.MultipartInitiator(), ID: "initiator", Width: 130, MinWidth: 80},
		{Title: locales.MultipartUploadId(), ID: "id", Width: 110, MinWidth: 80},
	}
}

func (a *app) mpEnter() {
	m := &a.tl.mp
	*m = mpState{bucket: a.scope.Bucket, prefix: a.scope.Prefix, gen: m.gen + 1}
	// Fresh signals on enter (zero OwnedWrites if called during toolView mount).
	m.initSigs()
	if m.bucket != "" {
		a.mpLoadStart(false)
	}
}

// mpLoad lists the unfinished uploads of the bucket and prefix.
func (a *app) mpLoad() {
	a.mpLoadStart(true)
}

func (a *app) mpLoadStart(notify bool) {
	m := &a.tl.mp
	if m.bucket == "" {
		return
	}
	m.gen++
	gen := m.gen
	loc := Scope{AccountID: a.accountID, Bucket: m.bucket, Prefix: strings.TrimSpace(m.prefix)}
	m.loading, m.err = true, ""
	if notify {
		m.bump()
	}
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		items, err := a.svc.MultipartUploads(ctx, loc)
		return func() {
			if gen != m.gen || loc.AccountID != a.accountID {
				return
			}
			m.loading = false
			if err != nil {
				m.err = humanError(err)
				m.bump()
				return
			}
			slices.SortStableFunc(items, func(x, y core.MultipartUpload) int {
				if c := strings.Compare(x.Key, y.Key); c != 0 {
					return c
				}
				return x.Initiated.Compare(y.Initiated)
			})
			m.loc, m.items, m.loaded = loc, items, true
			sel := m.selSet()
			for _, id := range sel.PeekKeys() { // drop choices that are gone
				if !slices.ContainsFunc(items, func(u core.MultipartUpload) bool { return u.UploadID == id }) {
					sel.Delete(id)
				}
			}
			if m.itemsSig != nil {
				m.itemsSig.Set(items)
			}
			m.bump()
		}
	})
}

// mpSelected returns the chosen uploads in table order.
func (m *mpState) selected() []core.MultipartUpload {
	sel := m.selSet()
	var out []core.MultipartUpload
	for _, u := range m.items {
		if sel.PeekHas(u.UploadID) {
			out = append(out, u)
		}
	}
	return out
}

func (a *app) mpAskAbort() {
	m := &a.tl.mp
	ups := m.selected()
	if len(ups) == 0 {
		return
	}
	loc := m.loc
	prefix := loc.Prefix
	if prefix == "" {
		prefix = locales.MultipartRoot()
	}
	a.confirm = confirmState{
		open: true, title: locales.MultipartAbortTitle(len(ups)),
		rows:    []KV{{locales.CommonAccount(), a.account().Name}, {locales.CommonBucket(), loc.Bucket}, {locales.CommonPrefix(), prefix}},
		message: locales.MultipartAbortMessage(len(ups)),
		action:  locales.MultipartAbortAction(len(ups)), danger: true,
		run: func() {
			a.bg(func() func() {
				id, err := a.svc.AbortMultipartUploads(loc, ups)
				return func() {
					if err != nil {
						a.toast(locales.MultipartAbortFailed(humanError(err)))
						return
					}
					m.selSet().Clear()
					a.setTransfersOpen(true)
					a.setTransTab(0)
					a.follow(id, a.mpAborted(loc))
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

// mpAborted is what follows the abort task of the uploads of loc, run by the
// follow machinery in the turn the task finishes (also while the tool is not
// open or the window is hidden): it says how it ended and, if the list of that
// bucket is on screen, lists it again.
func (a *app) mpAborted(loc Scope) func(Task) {
	return func(t Task) {
		sum := a.bulkSummary(t)
		done := t.ItemsDone - t.ItemsFailed - t.ItemsSkipped
		failed := sum.failed > 0 || t.Status == core.StatusFailed || t.Status == core.StatusPartiallyFailed
		switch {
		case t.Status == core.StatusCanceled:
			a.toast(locales.MultipartAbortCanceled(done))
		case failed:
			msg := locales.MultipartAbortFailed(sum.firstErr)
			if done > 0 {
				msg = locales.MultipartAborted(done) + " · " + msg
			}
			a.toast(msg)
		default:
			a.toast(locales.MultipartAborted(done))
		}
		if m := &a.tl.mp; a.tool == "multipart" && m.loc == loc {
			a.mpLoad()
		}
	}
}

func (a *app) mpView() {
	m := &a.tl.mp
	m.initSigs()
	sel := m.selSet()

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Height(48), s.Padding(0, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				bs := a.bucketsSig.Get()
				names := make([]string, len(bs))
				for i, b := range bs {
					names[i] = b.Name
				}
				if opts := plainChoices(names, m.bucketSig.Peek()); len(opts) > 0 {
					selectBox(locales.CommonBucket(), m.bucketSig, opts, 220).OnChange(func() {
						m.bucket = m.bucketSig.Peek()
						m.loaded, m.items = false, nil
						m.itemsSig.Set(nil)
						sel.Clear()
						a.mpLoad()
					})
				}
			})
			ui.Box().Style(s.Width(220), s.NoShrink(true)).Children(func() {
				in := inputBox(m.prefixSig, locales.CommonPrefix(), locales.CommonPrefix(), inputOpts{mono: true})
				in.OnSubmit(func() {
					m.prefix = m.prefixSig.Peek()
					a.mpLoad()
				})
				in.OnChange(func() {
					m.prefix = m.prefixSig.Peek()
				})
			})
			ghostButton(icons.Get("refresh-cw"), locales.CommonRefresh(), locales.CommonRefresh(), false).
				Disabled(func() bool { m.track(); return m.bucket == "" || m.loading }).
				OnClick(func() { a.mpLoad() })
			ui.Show(func() bool { m.track(); return m.loading }, func() {
				ui.Spinner().Style(s.Width(14), s.Height(14))
			})
			ui.Spacer()
			helpIcon(locales.MultipartHelp())
			ui.Show(func() bool { return sel.Len() > 0 }, func() {
				ui.Text(func() string {
					return locales.MultipartSelected(strconv.Itoa(sel.Len()))
				}).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted))
			})
			secondaryButton(locales.MultipartAbort(), false).
				Disabled(func() bool { return sel.Len() == 0 }).
				OnClick(func() { a.mpAskAbort() })
		})
		hairline()
		ui.DynamicOn(func() int {
			m.track()
			switch {
			case m.bucket == "":
				return 1
			case m.err != "":
				return 2
			case m.loading && !m.loaded:
				return 3
			case len(m.items) == 0:
				return 4
			default:
				return 5
			}
		}, func(state int) {
			switch state {
			case 1:
				emptyBlock("layers", locales.MultipartChoose(), "", 0)
			case 2:
				errorBanner(nil, func() string { m.track(); return locales.MultipartListFailed(m.err) }, false, a.mpLoad)
			case 3:
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Spinner().Style(s.Width(22), s.Height(22))
					mutedText(locales.CommonLoading())
				})
			case 4:
				emptyBlock("layers", locales.MultipartNone(), "", 0)
			default:
				toolTable(m.itemsSig, func(u core.MultipartUpload) string { return u.UploadID }, mpColumns(), func(u core.MultipartUpload, col int) {
					switch col {
					case 0:
						mono(tipIfCut(ui.Text(u.Key).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).TruncateStart(), u.Key))
					case 1:
						secondaryCell(formatTime(u.Initiated), true, s.Start)
					case 2:
						secondaryCell(storageLabel(u.StorageClass), true, s.Start)
					case 3:
						secondaryCell(u.Initiator, u.Initiator != "", s.Start)
					case 4:
						mono(ui.Text(shortID(u.UploadID)).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(u.UploadID))
					}
				}).SelectMany(sel).RowLabel(func(u core.MultipartUpload) string { return u.Key }).Label(locales.MultipartTableLabel())
			}
		})
	})
}

// shortID shortens an upload ID to its first characters.
func shortID(id string) string {
	if len(id) <= 10 {
		return id
	}
	return id[:10] + "…"
}
