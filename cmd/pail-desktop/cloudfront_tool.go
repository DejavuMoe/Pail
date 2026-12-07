package main

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/cloud"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CloudFront tool (AWS accounts only): distributions, the invalidations of the
// chosen one, and a dialog that submits a new invalidation. What the tool
// keeps is one store; what the service says comes through the view's reads
// (viewAsync), so the requests and the poll of a running invalidation belong
// to the mounted view: leaving the tool, choosing another distribution or the
// window going to the tray cancels them.

// cfAPI is the part of the Service this view uses; tests substitute a fake.
type cfAPI interface {
	Distributions(ctx context.Context, accountID string) ([]cloud.Distribution, error)
	DistributionsForBucket(ctx context.Context, accountID, bucket string) ([]cloud.Distribution, error)
	Invalidate(ctx context.Context, accountID, distID string, paths []string) (cloud.Invalidation, error)
	Invalidations(ctx context.Context, accountID, distID string) ([]cloud.Invalidation, error)
	SetDistributionEnabled(ctx context.Context, accountID, distID string, enabled bool) (cloud.Distribution, error)
}

// cfPollEvery is how often the invalidations of the chosen distribution are
// refreshed while one of them is in progress.
var cfPollEvery = 10 * time.Second

// cfDlg is the invalidation dialog's form; its paths are the box beside it
// (cfState.paths), its open state cfState.open.
type cfDlg struct {
	id        int // which opening of the dialog this is
	busy      bool
	err       string
	result    *cloud.Invalidation
	forBucket map[string]bool // distributions that serve the current bucket
	bucket    string
}

type cfTool struct {
	acct   string // the account the tool was opened for
	dists  []cloud.Distribution
	loaded bool
	err    string
	reload int // asks the distributions again

	invFor    string // the distribution invs belong to
	invs      []cloud.Invalidation
	invReady  bool // an answer for the chosen distribution landed
	invErr    string
	invReload int // asks the invalidations again

	dlg          cfDlg
	pending      bool   // the dialog to open once a distribution is chosen
	pendingPaths string // ...and the paths to offer in it
}

// cfState is the tool's store and the controls whose state is their own: the
// chosen distribution (the table's selection), the dialog and its paths.
type cfState struct {
	api   cfAPI
	st    *ui.Store[cfTool]
	sel   *ui.Signal[string]
	open  *ui.Signal[bool]
	paths *ui.Signal[string]
	// refresh asks the invalidations again quietly; the view sets it, and
	// unsets it as it goes.
	refresh func()
}

// cfDistKey, cfInvKey and cfBucketKey are the whole requests of the reads.
type (
	cfDistKey struct {
		acct   string
		reload int
	}
	cfInvKey struct {
		acct, dist string
		reload     int
	}
	cfBucketKey struct {
		acct, bucket string
		id           int
	}
	cfInvAnswer struct {
		dist string
		list []cloud.Invalidation
	}
)

func (t cfTool) dist(id string) (cloud.Distribution, bool) {
	for _, d := range t.dists {
		if d.ID == id && id != "" {
			return d, true
		}
	}
	return cloud.Distribution{}, false
}

func distColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: "ID", ID: "id", Width: 130, MinWidth: 100},
		{Title: locales.CloudfrontDomain(), ID: "domain", MinWidth: 140},
		{Title: locales.CloudfrontAliases(), ID: "aliases", Width: 180, MinWidth: 100},
		{Title: locales.CommonStatus(), ID: "status", Width: 110, MinWidth: 80},
		{Title: locales.CommonEnabled(), ID: "enabled", Width: 90, MinWidth: 70},
	}
}

func invColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: "ID", ID: "id", Width: 190, MinWidth: 100},
		{Title: locales.CommonStatus(), ID: "status", Width: 130, MinWidth: 80},
		{Title: locales.CloudfrontCreated(), ID: "created", MinWidth: 140},
	}
}

func (a *app) cfService() cfAPI {
	if a.tl.cf.api != nil {
		return a.tl.cf.api
	}
	return a.svc
}

func (a *app) cfAvailable() bool { return a.account().Provider == core.ProviderAWS }

// cfEnter makes the state of a CloudFront session: the tool opened for the
// account on screen. The service the tests substitute is kept.
func (a *app) cfEnter() {
	a.tl.cf = cfState{
		api: a.tl.cf.api,
		st:  ui.NewStore(cfTool{acct: a.accountIDSig.Peek()}),
		sel: sigOf(""), open: sigOf(false), paths: sigOf(""),
	}
}

// cfLoad asks the distributions again (the view's read).
func (a *app) cfLoad() {
	if st := a.tl.cf.st; st != nil {
		st.Update(func(t *cfTool) { t.reload++ })
	}
}

// cfLoadInvs asks the invalidations of the chosen distribution again, as the
// user asked for it: it shows its loading and its failure.
func (a *app) cfLoadInvs() {
	if st := a.tl.cf.st; st != nil {
		st.Update(func(t *cfTool) { t.invReload++ })
	}
}

// cfOfferPending opens the invalidation dialog a caller waits for, once a
// distribution is chosen.
func (a *app) cfOfferPending() {
	cf := &a.tl.cf
	t := cf.st.Peek()
	if !t.pending {
		return
	}
	if _, ok := t.dist(cf.sel.Peek()); !ok {
		return
	}
	cf.st.Update(func(t *cfTool) { t.pending = false })
	a.cfOpenDialog(t.pendingPaths)
}

// ---- invalidation dialog ----------------------------------------------------------------------

// invalidationPaths turns browser keys into paths: "/key" for objects and
// "/prefix*" for a folder. The keys are percent-escaped as URL paths, so a
// "%", "?", "#" or "*" in a key names that character, not an escape, a query,
// a fragment or a wildcard.
func invalidationPaths(keys []string) string {
	var out []string
	for _, k := range keys {
		p := (&url.URL{Path: "/" + k}).EscapedPath()
		if strings.HasSuffix(k, "/") {
			p += "*"
		}
		out = append(out, p)
	}
	return strings.Join(out, "\n")
}

// openInvalidation opens CloudFront with the invalidation dialog, prefilled
// with paths (from the browser selection; "" for an empty list).
func (a *app) openInvalidation(paths string) {
	a.openTool("cloudfront")
	if !a.cfAvailable() {
		return
	}
	a.tl.cf.st.Update(func(t *cfTool) { t.pending, t.pendingPaths = true, paths })
	a.cfOfferPending()
}

func (a *app) cfOpenDialog(paths string) {
	cf := &a.tl.cf
	if _, ok := cf.st.Peek().dist(cf.sel.Peek()); !ok {
		return
	}
	bucket := a.scopeSig.Peek().Bucket
	cf.st.Update(func(t *cfTool) { t.dlg = cfDlg{id: t.dlg.id + 1, bucket: bucket} })
	cf.paths.Set(paths)
	cf.open.Set(true)
}

func splitPaths(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (a *app) cfSubmit() {
	cf := &a.tl.cf
	st := cf.st
	t := st.Peek()
	d, ok := t.dist(cf.sel.Peek())
	paths := splitPaths(cf.paths.Peek())
	if !ok || t.dlg.busy || len(paths) == 0 || t.dlg.result != nil {
		return
	}
	st.Update(func(t *cfTool) { t.dlg.busy, t.dlg.err = true, "" })
	acct, api, id := t.acct, a.cfService(), t.dlg.id
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		inv, err := api.Invalidate(ctx, acct, d.ID, paths)
		return func() {
			now := a.tl.cf
			current := now.st == st && now.open.Peek() && st.Peek().dlg.id == id
			if current {
				st.Update(func(t *cfTool) { t.dlg.busy = false })
			}
			if err != nil {
				if current {
					st.Update(func(t *cfTool) { t.dlg.err = humanError(err) })
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if current {
				st.Update(func(t *cfTool) { t.dlg.result = &inv })
			} else {
				a.toast(locales.CloudfrontResult(inv.ID, inv.Status))
			}
			if now.st == st && now.sel.Peek() == d.ID && now.refresh != nil {
				now.refresh()
			}
		}
	})
}

func (a *app) invalidateDialog() {
	cf := &a.tl.cf
	st := cf.st
	dlgBusy := st.Select(func(t *cfTool) bool { return t.dlg.busy })
	dlgErr := st.Select(func(t *cfTool) string { return t.dlg.err })
	done := st.Select(func(t *cfTool) bool { return t.dlg.result != nil })
	result := st.Select(func(t *cfTool) string {
		if r := t.dlg.result; r != nil {
			return locales.CloudfrontResult(r.ID, r.Status)
		}
		return ""
	})
	wholeBucket := ui.NewMemo(func() bool { return st.Get().dlg.forBucket[cf.sel.Get()] })

	// The distributions that serve the bucket are asked for while the dialog
	// is open, and only then.
	api := a.cfService()
	ui.Show(cf.open, func() {
		read := viewAsync(a, 60*time.Second, func() cfBucketKey {
			t := st.Get()
			return cfBucketKey{acct: t.acct, bucket: t.dlg.bucket, id: t.dlg.id}
		}, func(ctx context.Context, k cfBucketKey) (map[string]bool, error) {
			if k.bucket == "" {
				return nil, nil
			}
			ds, err := api.DistributionsForBucket(ctx, k.acct, k.bucket)
			set := map[string]bool{}
			for _, d := range ds {
				set[d.ID] = true
			}
			return set, err
		})
		onAnswer(read, func(set map[string]bool, err error) {
			if st.Peek().dlg.bucket == "" {
				return
			}
			if err != nil {
				set = map[string]bool{}
			}
			st.Update(func(t *cfTool) { t.dlg.forBucket = set })
		})
	})

	dialog(cf.open, locales.CloudfrontNewInvalidation(), func() {
		ui.DynamicOn(cf.sel.Get, func(id string) {
			d, _ := st.Peek().dist(id)
			ui.Column().Style(style.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.CloudfrontDistribution(), d.ID, true)
			})
		})
		formFieldHelp(locales.CloudfrontPaths(), locales.CloudfrontPathsHelp(), "", func() {
			textAreaBox(cf.paths, locales.CloudfrontPathsLabel(), locales.CloudfrontPathsPh(), 112, inputOpts{mono: true}).OnChange(func() {
				if st.Peek().dlg.err != "" {
					st.Update(func(t *cfTool) { t.dlg.err = "" })
				}
			})
			ui.Show(wholeBucket, func() {
				ui.Row().Style(style.Margin(4, 0, 0, 0)).Children(func() {
					ghostButton(icons.Get("globe"), locales.CloudfrontWholeBucket(), locales.CloudfrontWholeBucketTip(), false).
						Disabled(done).
						Style(style.Height(24)).
						OnClick(func() {
							cf.paths.Set("/*")
							st.Update(func(t *cfTool) { t.dlg.err = "" })
						})
				})
			})
		})
	}, func() {
		ui.DynamicOn(dlgErr.Get, func(e string) {
			if e != "" {
				resultLine("circle-alert", style.Palette.Danger, e)
			}
		})
		ui.Show(done, func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
				ui.Icon(icons.Get("circle-check")).Style(style.FontSize(14), style.TextColor(style.Palette.Success), style.NoShrink(true), style.Margin(1, 0, 1, 0))
				ui.Text(result.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
			})
		})
		buttonRow(func() {
			ui.Show(done, func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() { cf.open.Set(false) })
			}, func() {
				secondaryButton(locales.CommonCancel(), false).OnClick(func() { cf.open.Set(false) })
			})
			primaryButton(locales.CloudfrontInvalidate(), false).
				Disabled(func() bool {
					return dlgBusy.Get() || len(splitPaths(cf.paths.Get())) == 0 || done.Get()
				}).
				OnClick(func() { a.cfSubmit() })
		})
	})
}

// ---- view ---------------------------------------------------------------------------------------

func (a *app) cfView() {
	cf := &a.tl.cf
	st := cf.st
	if !a.cfAvailable() {
		emptyBlock("cloud", locales.CloudfrontAwsOnly(), "", 0)
		return
	}
	acct, api := st.Peek().acct, a.cfService()

	// The distributions.
	reload := st.Select(func(t *cfTool) int { return t.reload })
	dread := viewAsync(a, 60*time.Second, func() cfDistKey {
		return cfDistKey{acct: acct, reload: reload.Get()}
	}, func(ctx context.Context, k cfDistKey) ([]cloud.Distribution, error) {
		return api.Distributions(ctx, k.acct)
	})
	onAnswer(dread, func(ds []cloud.Distribution, err error) {
		if err != nil {
			st.Update(func(t *cfTool) { t.err = humanError(err) })
			return
		}
		prev := cf.sel.Peek()
		pick := ""
		for i, d := range ds {
			if d.ID == prev && prev != "" || i == 0 && pick == "" {
				pick = d.ID
			}
		}
		st.Update(func(t *cfTool) { t.dists, t.loaded, t.err = ds, true, "" })
		cf.sel.Set(pick)
		a.cfOfferPending()
	})

	// The invalidations of the chosen distribution, and their poll.
	invReload := st.Select(func(t *cfTool) int { return t.invReload })
	polling := false // a poll is in flight (UI thread)
	iread := viewAsync(a, 60*time.Second, func() cfInvKey {
		polling = false // a new request is the user's, not a poll
		return cfInvKey{acct: acct, dist: cf.sel.Get(), reload: invReload.Get()}
	}, func(ctx context.Context, k cfInvKey) (cfInvAnswer, error) {
		if k.dist == "" {
			return cfInvAnswer{}, nil
		}
		list, err := api.Invalidations(ctx, k.acct, k.dist)
		return cfInvAnswer{dist: k.dist, list: list}, err
	})
	onAnswer(iread, func(ans cfInvAnswer, err error) {
		quiet := polling
		polling = false
		st.Update(func(t *cfTool) {
			t.invReady = true
			switch {
			case ans.dist == "" && err == nil:
				t.invFor, t.invs, t.invErr = "", nil, ""
			case err != nil:
				if !quiet { // a failed poll keeps to itself
					t.invErr = humanError(err)
				}
			default:
				t.invFor, t.invs, t.invErr = ans.dist, ans.list, ""
				if r := t.dlg.result; r != nil && r.DistributionID == ans.dist {
					for _, v := range ans.list {
						if v.ID == r.ID && v.Status != r.Status {
							next := *r
							next.Status = v.Status
							t.dlg.result = &next
						}
					}
				}
			}
		})
	})
	cf.refresh = func() { // the poll, and what follows a new invalidation
		if polling || fetching(iread) {
			return
		}
		polling = true
		iread.refresh()
	}
	// A running invalidation is looked at again every cfPollEvery while the
	// view is mounted, and never otherwise: the timer is the window's.
	ctx := ui.Current()
	var stop func()
	var arm func()
	arm = func() {
		stop = ctx.After(cfPollEvery, func() {
			arm()
			a.cfTick()
		})
	}
	arm()
	ui.OnCleanup(func() {
		stop()
		cf.refresh = nil
	})

	// What the view shows.
	loaded := st.Select(func(t *cfTool) bool { return t.loaded })
	listLoading := func() bool { return !loaded.Get() || fetching(dread) }
	invReady := st.Select(func(t *cfTool) bool { return t.invReady })
	invLoading := func() bool { return !invReady.Get() || fetching(iread) }
	dists := st.SelectFunc(func(t *cfTool) []cloud.Distribution { return t.dists }, sameSlice)
	listState := st.Select(func(t *cfTool) int {
		switch {
		case t.err != "":
			return 1
		case !t.loaded:
			return 2
		case len(t.dists) == 0:
			return 3
		}
		return 4
	})
	listErr := st.Select(func(t *cfTool) string { return locales.CloudfrontListFailed(t.err) })
	type toggle struct {
		ok, enabled, busy bool
	}
	chosen := ui.NewMemo(func() toggle {
		d, ok := st.Get().dist(cf.sel.Get())
		return toggle{ok: ok, enabled: d.Enabled, busy: listLoading()}
	})
	hasChoice := ui.NewMemo(func() bool { _, ok := st.Get().dist(cf.sel.Get()); return ok })

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Height(48), style.Padding(0, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ghostButton(icons.Get("refresh-cw"), locales.CommonRefresh(), locales.CommonRefresh(), false).
				Disabled(listLoading).
				OnClick(func() { a.cfLoad() })
			ui.Show(listLoading, func() {
				ui.Spinner().Style(style.Width(14), style.Height(14))
			})
			ui.Spacer()
			ui.DynamicOn(chosen.Get, func(c toggle) {
				if !c.ok {
					return
				}
				label := locales.CloudfrontDisable()
				if !c.enabled {
					label = locales.CloudfrontEnable()
				}
				ghostButton(icons.Get("power"), label, label, c.busy).OnClick(func() {
					if d, ok := st.Peek().dist(cf.sel.Peek()); ok {
						a.cfConfirmToggle(d)
					}
				})
			})
			secondaryButton(locales.CloudfrontNew(), false).
				Disabled(func() bool { return !hasChoice.Get() }).
				OnClick(func() { a.cfOpenDialog("") })
		})
		hairline()
		ui.DynamicOn(listState.Get, func(state int) {
			switch state {
			case 1:
				errorBanner(nil, listErr.Get, false, a.cfLoad)
			case 2:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Children(func() {
					ui.Spinner().Style(style.Width(22), style.Height(22))
					mutedText(locales.CloudfrontLoading())
				})
			case 3:
				emptyBlock("cloud", locales.CloudfrontNone(), "", 0)
			default:
				toolTable(dists, func(d cloud.Distribution) string { return d.ID }, distColumns(), func(d cloud.Distribution, col int) {
					switch col {
					case 0:
						mono(ui.Text(d.ID).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true)))
					case 1:
						ui.Text(d.DomainName).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					case 2:
						secondaryCell(strings.Join(d.Aliases, ", "), len(d.Aliases) > 0, style.Start)
					case 3:
						secondaryCell(d.Status, true, style.Start)
					case 4:
						en := locales.CommonEnabled()
						if !d.Enabled {
							en = locales.CommonDisabled()
						}
						secondaryCell(en, true, style.Start)
					}
				}).Select(cf.sel).RowLabel(func(d cloud.Distribution) string { return d.ID }).Label(locales.CloudfrontDistributions())
				hairline()
				a.cfInvalidations(invLoading)
			}
		})
	})
}

// cfTick is the poll: a running invalidation is read again.
func (a *app) cfTick() {
	cf := &a.tl.cf
	if cf.refresh == nil || a.windowHidden() {
		return // nobody sees the status of a window kept in the tray
	}
	t := cf.st.Peek()
	busy := t.dlg.result != nil && t.dlg.result.Status == "InProgress"
	for _, v := range t.invs {
		busy = busy || v.Status == "InProgress"
	}
	if busy && t.invFor != "" {
		cf.refresh()
	}
}

// cfConfirmToggle asks before it enables or disables a distribution: the
// change reaches every visitor of its domain.
func (a *app) cfConfirmToggle(d cloud.Distribution) {
	enable := !d.Enabled
	title, action, msg := locales.CloudfrontDisableTitle(), locales.CloudfrontDisable(), locales.CloudfrontDisableMessage()
	if enable {
		title, action, msg = locales.CloudfrontEnableTitle(), locales.CloudfrontEnable(), locales.CloudfrontEnableMessage()
	}
	acct, api := a.accountIDSig.Peek(), a.cfService()
	a.askConfirm(confirmState{
		title: title, danger: !enable, action: action, message: msg,
		rows: []KV{{locales.CommonAccount(), a.account().Name}, {locales.CloudfrontDistribution(), d.ID}, {locales.CloudfrontDomain(), d.DomainName}},
		run: func() {
			a.bg(func() func() {
				_, err := api.SetDistributionEnabled(a.ctx, acct, d.ID, enable)
				return func() {
					if err != nil {
						a.toast(locales.CloudfrontToggleFailed(humanError(err)))
						return
					}
					if enable {
						a.toast(locales.CloudfrontEnabledToast(d.ID))
					} else {
						a.toast(locales.CloudfrontDisabledToast(d.ID))
					}
					if a.accountIDSig.Peek() == acct {
						a.cfLoad()
					}
				}
			})
		},
	})
}

func (a *app) cfInvalidations(loading func() bool) {
	cf := &a.tl.cf
	st := cf.st
	shown := ui.NewMemoFunc(func() []cloud.Invalidation {
		if t := st.Get(); t.invFor == cf.sel.Get() {
			return t.invs
		}
		return nil
	}, sameSlice)
	state := ui.NewMemo(func() int {
		t := st.Get()
		switch {
		case cf.sel.Get() == "":
			return 1
		case t.invErr != "":
			return 2
		case len(shown.Get()) == 0 && !loading():
			return 3
		}
		return 4
	})
	invErr := st.Select(func(t *cfTool) string { return locales.CloudfrontInvListFailed(t.invErr) })
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Height(40), style.Padding(0, 16, 0, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			labelHelp(locales.CloudfrontInvalidationsHelp(), func() ui.Element { return sectionLabel(locales.CloudfrontSectionInvalidations()) })
			ui.Show(func() bool { return cf.sel.Get() != "" }, func() {
				mono(ui.Text(cf.sel.Get).Style(style.FontSize(sizeLabel), style.TextColor(style.Palette.TextMuted)))
			})
			ui.Show(loading, func() {
				ui.Spinner().Style(style.Width(12), style.Height(12))
			})
			ui.Spacer()
			ghostButton(icons.Get("refresh-cw"), "", locales.CloudfrontRefreshInvs(), false).
				Disabled(func() bool { return cf.sel.Get() == "" || loading() }).
				Label(locales.CloudfrontRefreshInvs()).
				OnClick(func() { a.cfLoadInvs() })
		})
		ui.DynamicOn(state.Get, func(state int) {
			switch state {
			case 1:
				emptyBlock("cloud", locales.CloudfrontSelect(), "", 0)
			case 2:
				errorBanner([]float32{0, 12, 12, 12}, invErr.Get, false, a.cfLoadInvs)
			case 3:
				emptyBlock("history", locales.CloudfrontNoInvs(), "", 0)
			default:
				toolTable(shown, func(v cloud.Invalidation) string { return v.ID }, invColumns(), func(v cloud.Invalidation, col int) {
					switch col {
					case 0:
						mono(ui.Text(v.ID).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.SingleLine(true)))
					case 1:
						secondaryCell(v.Status, true, style.Start)
					case 2:
						secondaryCell(formatTime(v.CreateTime), !v.CreateTime.IsZero(), style.Start)
					}
				}).Label(locales.CloudfrontInvalidationsLabel())
			}
		})
	})
}
