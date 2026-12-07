package main

import (
	"context"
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
// with a multi-select Abort. The tool's own state is one store; the list is a
// viewAsync read of the view, asked again by a key that changes (a bucket, a
// prefix, a reload), so that leaving the tool, switching buckets or the window
// going to the tray cancels the request and drops its answer.

// mpAt is what the list is asked for: the bucket and the trimmed prefix.
type mpAt struct{ bucket, prefix string }

// mpTool is what the tool keeps; the selection is the Set beside it.
type mpTool struct {
	at     mpAt  // what the list is asked for
	reload int   // asks the same list again (a refresh, an abort that finished)
	loc    Scope // what the list shows
	items  []core.MultipartUpload
	loaded bool // an answer landed for the bucket asked
	err    string
}

type mpState struct {
	st  *ui.Store[mpTool]
	sel *ui.Set[string]
}

// mpKey is the whole request of the list; mpAnswer is what comes back.
type mpKey struct {
	acct, bucket, prefix string
	reload               int
}

type mpAnswer struct {
	loc   Scope
	items []core.MultipartUpload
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
	at := mpAt{bucket: a.scopeSig.Peek().Bucket, prefix: strings.TrimSpace(a.scopeSig.Peek().Prefix)}
	a.tl.mp = mpState{st: ui.NewStore(mpTool{at: at}), sel: ui.NewSet[string]()}
}

// mpLoad lists the unfinished uploads again (while the view is mounted: the
// list is the view's).
func (a *app) mpLoad() {
	if st := a.tl.mp.st; st != nil {
		st.Update(func(t *mpTool) { t.reload++ })
	}
}

// shows reports whether the rows on show are the list of what is asked for now
// (this account, bucket and prefix) and not an older one or a failed read's: an
// action on the rows is only meant for them then.
func (t mpTool) shows(acct string) bool {
	return t.loaded && t.err == "" && t.loc.AccountID == acct && t.loc.Bucket == t.at.bucket && t.loc.Prefix == t.at.prefix
}

// selected returns the chosen uploads in table order.
func (m *mpState) selected() []core.MultipartUpload {
	var out []core.MultipartUpload
	for _, u := range m.st.Peek().items {
		if m.sel.PeekHas(u.UploadID) {
			out = append(out, u)
		}
	}
	return out
}

func (a *app) mpAskAbort() {
	m := &a.tl.mp
	// The tool's own state, taken now: a bucket chosen, or the tool opened again,
	// before the answer comes is another list and another choice.
	st, sel := m.st, m.sel
	t := st.Peek()
	if !t.shows(a.accountIDSig.Peek()) { // another list is on its way: these rows are not what Abort is for
		return
	}
	ups := m.selected()
	if len(ups) == 0 {
		return
	}
	loc := t.loc
	prefix := loc.Prefix
	if prefix == "" {
		prefix = locales.MultipartRoot()
	}
	a.askConfirm(confirmState{
		title:   locales.MultipartAbortTitle(len(ups)),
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
					for _, u := range ups { // only what was aborted, from the choice it was made in
						sel.Delete(u.UploadID)
					}
					a.setTransfersOpen(true)
					a.setTransTab(0)
					a.follow(id, a.mpAborted(loc))
				}
			})
		},
	})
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
		if m := &a.tl.mp; a.toolSig.Peek() == "multipart" && m.st != nil && m.st.Peek().loc == loc {
			a.mpLoad()
		}
	}
}

func (a *app) mpView() {
	m := &a.tl.mp
	st, sel := m.st, m.sel

	at := st.Select(func(t *mpTool) mpAt { return t.at })
	reload := st.Select(func(t *mpTool) int { return t.reload })
	read := viewAsync(a, 60*time.Second, func() mpKey {
		k := at.Get()
		return mpKey{acct: a.accountIDSig.Get(), bucket: k.bucket, prefix: k.prefix, reload: reload.Get()}
	}, func(ctx context.Context, k mpKey) (mpAnswer, error) {
		if k.bucket == "" {
			return mpAnswer{}, nil
		}
		loc := Scope{AccountID: k.acct, Bucket: k.bucket, Prefix: k.prefix}
		items, err := a.svc.MultipartUploads(ctx, loc)
		slices.SortStableFunc(items, func(x, y core.MultipartUpload) int {
			if c := strings.Compare(x.Key, y.Key); c != 0 {
				return c
			}
			return x.Initiated.Compare(y.Initiated)
		})
		return mpAnswer{loc: loc, items: items}, err
	})
	onAnswer(read, func(ans mpAnswer, err error) {
		if err != nil {
			st.Update(func(t *mpTool) { t.loaded, t.err = true, humanError(err) })
			return
		}
		st.Update(func(t *mpTool) {
			t.loaded, t.err = true, ""
			t.loc, t.items = ans.loc, ans.items
		})
		for _, id := range sel.PeekKeys() { // drop choices that are gone
			if !slices.ContainsFunc(ans.items, func(u core.MultipartUpload) bool { return u.UploadID == id }) {
				sel.Delete(id)
			}
		}
	})

	noBucket := st.Select(func(t *mpTool) bool { return t.at.bucket == "" })
	loaded := st.Select(func(t *mpTool) bool { return t.loaded })
	abortable := st.Select(func(t *mpTool) bool { return t.shows(a.accountIDSig.Get()) })
	loading := func() bool { return !loaded.Get() || fetching(read) }
	state := st.Select(func(t *mpTool) int {
		switch {
		case t.at.bucket == "":
			return 1
		case t.err != "":
			return 2
		case !t.loaded:
			return 3
		case len(t.items) == 0:
			return 4
		}
		return 5
	})
	items := st.SelectFunc(func(t *mpTool) []core.MultipartUpload { return t.items }, sameSlice)
	errText := st.Select(func(t *mpTool) string { return locales.MultipartListFailed(t.err) })

	bucketSig := ui.NewSignal(st.Peek().at.bucket)
	prefixSig := ui.NewSignal(st.Peek().at.prefix)

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Height(48), s.Padding(0, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				bs := a.bucketsSig.Get()
				names := make([]string, len(bs))
				for i, b := range bs {
					names[i] = b.Name
				}
				if opts := plainChoices(names, bucketSig.Peek()); len(opts) > 0 {
					selectBox(locales.CommonBucket(), bucketSig, opts, 220).OnChange(func() {
						sel.Clear()
						st.Update(func(t *mpTool) {
							t.at.bucket = bucketSig.Peek()
							t.reload++
							t.loaded, t.items, t.err = false, nil, ""
						})
					})
				}
			})
			ui.Box().Style(s.Width(220), s.NoShrink(true)).Children(func() {
				label := locales.CommonPrefix() // said once, shown twice: both follow the language
				inputBox(prefixSig, label, label, inputOpts{mono: true}).OnSubmit(func() {
					sel.Clear() // the rows of the old prefix are not the new one's
					st.Update(func(t *mpTool) {
						t.at.prefix = strings.TrimSpace(prefixSig.Peek())
						t.reload++
					})
				})
			})
			ghostButton(icons.Get("refresh-cw"), locales.CommonRefresh, locales.CommonRefresh, false).
				Disabled(func() bool { return noBucket.Get() || loading() }).
				OnClick(func() { a.mpLoad() })
			ui.Show(func() bool { return !noBucket.Get() && loading() }, func() {
				ui.Spinner().Style(s.Width(14), s.Height(14))
			})
			ui.Spacer()
			helpIcon(locales.MultipartHelp())
			ui.Show(func() bool { return sel.Len() > 0 }, func() {
				ui.Text(func() string {
					return locales.MultipartSelected(strconv.Itoa(sel.Len()))
				}).Style(secondaryText)
			})
			secondaryButton(locales.MultipartAbort(), false).
				Disabled(func() bool { return sel.Len() == 0 || !abortable.Get() }).
				OnClick(func() { a.mpAskAbort() })
		})
		hairline()
		ui.DynamicOn(state.Get, func(state int) {
			switch state {
			case 1:
				emptyBlock("layers", locales.MultipartChoose(), "", 0)
			case 2:
				errorBanner(nil, errText.Get, false, a.mpLoad)
			case 3:
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Spinner().Style(s.Width(22), s.Height(22))
					mutedText(locales.CommonLoading())
				})
			case 4:
				emptyBlock("layers", locales.MultipartNone(), "", 0)
			default:
				toolTable(items, func(u core.MultipartUpload) string { return u.UploadID }, mpColumns(), func(u core.MultipartUpload, col int) {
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
						mono(ui.Text(shortID(u.UploadID)).Style(secondaryText, s.SingleLine(true)).Tooltip(u.UploadID))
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
