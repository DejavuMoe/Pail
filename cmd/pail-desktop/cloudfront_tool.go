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
// chosen one, and a dialog that submits a new invalidation.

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

type invalidateDlg struct {
	open      bool
	gen       int
	paths     string
	busy      bool
	err       string
	result    *cloud.Invalidation
	forBucket map[string]bool // distributions that serve the current bucket
	bucket    string
}

type cfState struct {
	api    cfAPI
	acct   string
	dists  []cloud.Distribution
	loaded bool
	load   bool
	err    string
	gen    int
	cursor int

	invFor  string
	invs    []cloud.Invalidation
	invLoad bool // the list shows loading: a load the user asked for is in flight
	invBusy bool // a load is in flight, asked for or a background poll
	invErr  string
	invGen  int

	dlg     invalidateDlg
	pending *string // paths to offer once a distribution is chosen
	cancel  context.CancelFunc

	// Reactive signals for MyGo 1.0 views.
	rev         *ui.Signal[uint64]
	distsSig    *ui.Signal[[]cloud.Distribution]
	selDistSig  *ui.Signal[string]
	invsSig     *ui.Signal[[]cloud.Invalidation]
	dlgOpenSig  *ui.Signal[bool]
	dlgPathsSig *ui.Signal[string]
}

func (cf *cfState) initSigs() {
	if cf.rev == nil {
		cf.rev = revSig()
	}
	if cf.distsSig == nil {
		cf.distsSig = ui.NewSignalFunc(cf.dists, nil)
	}
	selID := ""
	if d, ok := cf.selectedDist(); ok {
		selID = d.ID
	}
	ensureSig(&cf.selDistSig, selID)
	if cf.invsSig == nil {
		cf.invsSig = ui.NewSignalFunc(cf.invs, nil)
	}
	ensureSig(&cf.dlgOpenSig, cf.dlg.open)
	ensureSig(&cf.dlgPathsSig, cf.dlg.paths)
}

func (cf *cfState) track() {
	if cf.rev != nil {
		cf.rev.Get()
	}
}

func (cf *cfState) bump() {
	bumpRev(cf.rev)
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

func (a *app) cfEnter() {
	cf := &a.tl.cf
	api := cf.api
	a.cfLeave()
	*cf = cfState{api: api, acct: a.accountID, cursor: -1, gen: cf.gen, invGen: cf.invGen, dlg: invalidateDlg{gen: cf.dlg.gen}}
	// Fresh signals on enter (zero OwnedWrites if called during toolView mount).
	cf.initSigs()
	if !a.cfAvailable() {
		return
	}
	a.cfLoadStart(false)
	ctx, cancel := context.WithCancel(a.ctx)
	cf.cancel = cancel
	every := cfPollEvery
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.post(a.cfTick)
			}
		}
	}()
}

func (a *app) cfLeave() {
	cf := &a.tl.cf
	if cf.cancel != nil {
		cf.cancel()
		cf.cancel = nil
	}
	cf.gen++
	cf.invGen++
	cf.invLoad, cf.invBusy = false, false
	cf.dlg.gen++
	cf.dlg.open = false
	if cf.dlgOpenSig != nil {
		cf.dlgOpenSig.Set(false)
	}
}

// selectedDist is the chosen distribution, if any.
func (cf *cfState) selectedDist() (cloud.Distribution, bool) {
	if cf.cursor >= 0 && cf.cursor < len(cf.dists) {
		return cf.dists[cf.cursor], true
	}
	return cloud.Distribution{}, false
}

func (a *app) cfLoad() {
	a.cfLoadStart(true)
}

func (a *app) cfLoadStart(notify bool) {
	cf := &a.tl.cf
	cf.gen++
	gen, acct, api := cf.gen, cf.acct, a.cfService()
	cf.load, cf.err = true, ""
	if notify {
		cf.bump()
	}
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		ds, err := api.Distributions(ctx, acct)
		return func() {
			if gen != cf.gen || acct != cf.acct {
				return
			}
			cf.load = false
			if err != nil {
				cf.err = humanError(err)
				cf.bump()
				return
			}
			prev, _ := cf.selectedDist()
			cf.dists, cf.loaded, cf.cursor = ds, true, -1
			for i, d := range ds {
				if d.ID == prev.ID && prev.ID != "" {
					cf.cursor = i
				}
			}
			if cf.cursor < 0 && len(ds) > 0 {
				cf.cursor = 0
			}
			if cf.distsSig != nil {
				cf.distsSig.Set(ds)
			}
			selID := ""
			if d, ok := cf.selectedDist(); ok {
				selID = d.ID
			}
			if cf.selDistSig != nil {
				cf.selDistSig.Set(selID)
			}
			a.cfSyncSelection()
			cf.bump()
		}
	})
}

// cfSyncSelection loads the invalidations when the chosen distribution
// changed, and opens a waiting invalidation dialog.
func (a *app) cfSyncSelection() {
	cf := &a.tl.cf
	d, ok := cf.selectedDist()
	id := ""
	if ok {
		id = d.ID
	}
	if id != cf.invFor {
		cf.invFor, cf.invs, cf.invErr = id, nil, ""
		if cf.invsSig != nil {
			cf.invsSig.Set(nil)
		}
		cf.invGen++
		cf.invLoad, cf.invBusy = false, false
		if id != "" {
			a.cfLoadInvs(false)
		}
	}
	if ok && cf.pending != nil {
		paths := *cf.pending
		cf.pending = nil
		a.cfOpenDialog(paths)
	}
}

// cfLoadInvs reads the invalidations of the chosen distribution. Only one load
// runs at a time, so a slow answer is never superseded by the next poll. A
// silent load (the background poll) shows no loading and keeps its failures
// to itself; a load the user asks for while a poll is in flight takes that
// poll over instead of starting another.
func (a *app) cfLoadInvs(silent bool) {
	cf := &a.tl.cf
	id := cf.invFor
	if id == "" {
		return
	}
	if !silent {
		cf.invLoad, cf.invErr = true, ""
		cf.bump()
	}
	if cf.invBusy {
		return
	}
	cf.invGen++
	gen, acct, api := cf.invGen, cf.acct, a.cfService()
	cf.invBusy = true
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		invs, err := api.Invalidations(ctx, acct, id)
		return func() {
			if gen != cf.invGen || acct != cf.acct || id != cf.invFor {
				return
			}
			asked := cf.invLoad
			cf.invLoad, cf.invBusy = false, false
			if err != nil {
				if asked {
					cf.invErr = humanError(err)
				}
				cf.bump()
				return
			}
			cf.invs, cf.invErr = invs, ""
			if cf.invsSig != nil {
				cf.invsSig.Set(invs)
			}
			if r := cf.dlg.result; r != nil && r.DistributionID == id {
				for _, v := range invs {
					if v.ID == r.ID {
						r.Status = v.Status
					}
				}
			}
			cf.bump()
		}
	})
}

// cfTick runs every cfPollEvery while the view is open: it refreshes the
// invalidations of the chosen distribution while one is still in progress.
func (a *app) cfTick() {
	cf := &a.tl.cf
	if a.tool != "cloudfront" || cf.invFor == "" || cf.invBusy || a.windowHidden() {
		return // nobody sees the status of a window kept in the tray
	}
	busy := cf.dlg.result != nil && cf.dlg.result.Status == "InProgress"
	for _, v := range cf.invs {
		busy = busy || v.Status == "InProgress"
	}
	if busy {
		a.cfLoadInvs(true)
	}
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
	a.tl.cf.pending = &paths
	if _, ok := a.tl.cf.selectedDist(); ok {
		a.cfSyncSelection()
	}
}

func (a *app) cfOpenDialog(paths string) {
	cf := &a.tl.cf
	if _, ok := cf.selectedDist(); !ok {
		return
	}
	cf.dlg = invalidateDlg{open: true, paths: paths, bucket: a.scope.Bucket, gen: cf.dlg.gen + 1}
	setSig(&cf.dlgPathsSig, paths)
	setSig(&cf.dlgOpenSig, true)
	cf.bump()
	if a.scope.Bucket == "" {
		return
	}
	bucket, acct, api := a.scope.Bucket, cf.acct, a.cfService()
	gen := cf.dlg.gen
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		ds, err := api.DistributionsForBucket(ctx, acct, bucket)
		return func() {
			if !cf.dlg.open || cf.dlg.gen != gen || cf.acct != acct || cf.dlg.bucket != bucket {
				return
			}
			set := map[string]bool{}
			if err == nil {
				for _, x := range ds {
					set[x.ID] = true
				}
			}
			cf.dlg.forBucket = set
			cf.bump()
		}
	})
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
	d, ok := cf.selectedDist()
	paths := splitPaths(cf.dlg.paths)
	if !ok || cf.dlg.busy || len(paths) == 0 || cf.dlg.result != nil {
		return
	}
	cf.dlg.busy, cf.dlg.err = true, ""
	cf.bump()
	acct, api := cf.acct, a.cfService()
	gen := cf.dlg.gen
	a.bg(func() func() {
		ctx, cancel := a.timeout(60 * time.Second)
		defer cancel()
		inv, err := api.Invalidate(ctx, acct, d.ID, paths)
		return func() {
			current := cf.dlg.open && cf.dlg.gen == gen && cf.acct == acct
			if current {
				cf.dlg.busy = false
			}
			if err != nil {
				if current {
					cf.dlg.err = humanError(err)
					cf.bump()
				} else {
					a.toast(humanError(err))
				}
				return
			}
			if current {
				cf.dlg.result = &inv
				cf.bump()
			} else {
				a.toast(locales.CloudfrontResult(inv.ID, inv.Status))
			}
			if cf.acct == acct && cf.invFor == d.ID {
				a.cfLoadInvs(true)
			}
		}
	})
}

func (a *app) invalidateDialog() {
	cf := &a.tl.cf
	cf.initSigs()
	dg := &cf.dlg
	ui.Watch(cf.dlgOpenSig.Get, func(on, _ bool) {
		cf.dlg.open = on
	})
	dialog(cf.dlgOpenSig, locales.CloudfrontNewInvalidation(), func() {
		ui.Dynamic(func() {
			cf.track()
			d, _ := cf.selectedDist()
			ui.Column().Style(style.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.CloudfrontDistribution(), d.ID, true)
			})
		})
		formFieldHelp(locales.CloudfrontPaths(), locales.CloudfrontPathsHelp(), "", func() {
			textAreaBox(cf.dlgPathsSig, locales.CloudfrontPathsLabel(), locales.CloudfrontPathsPh(), 112, inputOpts{mono: true}).OnChange(func() {
				dg.paths = cf.dlgPathsSig.Peek()
				if dg.err != "" {
					dg.err = ""
					cf.bump()
				}
			})
			ui.Show(func() bool {
				cf.track()
				d, _ := cf.selectedDist()
				return dg.forBucket[d.ID]
			}, func() {
				ui.Row().Style(style.Margin(4, 0, 0, 0)).Children(func() {
					ghostButton(icons.Get("globe"), locales.CloudfrontWholeBucket(), locales.CloudfrontWholeBucketTip(), false).
						Disabled(func() bool { cf.track(); return dg.result != nil }).
						Style(style.Height(24)).
						OnClick(func() {
							dg.paths = "/*"
							cf.dlgPathsSig.Set("/*")
							dg.err = ""
							cf.bump()
						})
				})
			})
		})
	}, func() {
		ui.Show(func() bool { cf.track(); return dg.err != "" }, func() {
			ui.Dynamic(func() {
				cf.track()
				resultLine("circle-alert", style.Palette.Danger, dg.err)
			})
		})
		ui.Show(func() bool { cf.track(); return dg.result != nil }, func() {
			ui.Dynamic(func() {
				cf.track()
				if r := dg.result; r != nil {
					resultLine("circle-check", style.Palette.Success, locales.CloudfrontResult(r.ID, r.Status))
				}
			})
		})
		buttonRow(func() {
			ui.Show(func() bool { cf.track(); return dg.result != nil }, func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() {
					dg.open = false
					cf.dlgOpenSig.Set(false)
					cf.bump()
				})
			}, func() {
				secondaryButton(locales.CommonCancel(), false).OnClick(func() {
					dg.open = false
					cf.dlgOpenSig.Set(false)
					cf.bump()
				})
			})
			primaryButton(locales.CloudfrontInvalidate(), false).
				Disabled(func() bool {
					cf.track()
					return dg.busy || len(splitPaths(cf.dlgPathsSig.Get())) == 0 || dg.result != nil
				}).
				OnClick(func() {
					a.cfSubmit()
				})
		})
	})
}

// ---- view ---------------------------------------------------------------------------------------

func (a *app) cfView() {
	cf := &a.tl.cf
	cf.initSigs()
	if !a.cfAvailable() {
		emptyBlock("cloud", locales.CloudfrontAwsOnly(), "", 0)
		return
	}

	selInit := false
	ui.Watch(cf.selDistSig.Get, func(id, _ string) {
		if !selInit {
			selInit = true
			return
		}
		cf.cursor = -1
		for i, d := range cf.dists {
			if d.ID == id {
				cf.cursor = i
				break
			}
		}
		a.cfSyncSelection()
		cf.bump()
	})

	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Height(48), style.Padding(0, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ghostButton(icons.Get("refresh-cw"), locales.CommonRefresh(), locales.CommonRefresh(), false).
				Disabled(func() bool { cf.track(); return cf.load }).
				OnClick(func() { a.cfLoad() })
			ui.Show(func() bool { cf.track(); return cf.load }, func() {
				ui.Spinner().Style(style.Width(14), style.Height(14))
			})
			ui.Spacer()
			ui.Dynamic(func() {
				cf.track()
				d, ok := cf.selectedDist()
				if !ok {
					return
				}
				label := locales.CloudfrontDisable()
				if !d.Enabled {
					label = locales.CloudfrontEnable()
				}
				ghostButton(icons.Get("power"), label, label, cf.load).OnClick(func() {
					a.cfConfirmToggle(d)
				})
			})
			secondaryButton(locales.CloudfrontNew(), false).
				Disabled(func() bool { cf.track(); _, ok := cf.selectedDist(); return !ok }).
				OnClick(func() { a.cfOpenDialog("") })
		})
		hairline()
		ui.DynamicOn(func() int {
			cf.track()
			switch {
			case cf.err != "":
				return 1
			case cf.load && !cf.loaded:
				return 2
			case len(cf.dists) == 0:
				return 3
			default:
				return 4
			}
		}, func(state int) {
			switch state {
			case 1:
				errorBanner(nil, func() string { cf.track(); return locales.CloudfrontListFailed(cf.err) }, false, a.cfLoad)
			case 2:
				ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(10)).Children(func() {
					ui.Spinner().Style(style.Width(22), style.Height(22))
					mutedText(locales.CloudfrontLoading())
				})
			case 3:
				emptyBlock("cloud", locales.CloudfrontNone(), "", 0)
			default:
				toolTable(cf.distsSig, func(d cloud.Distribution) string { return d.ID }, distColumns(), func(d cloud.Distribution, col int) {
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
				}).Select(cf.selDistSig).RowLabel(func(d cloud.Distribution) string { return d.ID }).Label(locales.CloudfrontDistributions())
				hairline()
				a.cfInvalidations()
			}
		})
	})
}

// cfConfirmToggle asks before it enables or disables a distribution: the
// change reaches every visitor of its domain.
func (a *app) cfConfirmToggle(d cloud.Distribution) {
	enable := !d.Enabled
	title, action, msg := locales.CloudfrontDisableTitle(), locales.CloudfrontDisable(), locales.CloudfrontDisableMessage()
	if enable {
		title, action, msg = locales.CloudfrontEnableTitle(), locales.CloudfrontEnable(), locales.CloudfrontEnableMessage()
	}
	acct, api := a.accountID, a.cfService()
	a.confirm = confirmState{
		open: true, title: title, danger: !enable, action: action, message: msg,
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
					if a.accountID == acct {
						a.cfLoad()
					}
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

func (a *app) cfInvalidations() {
	cf := &a.tl.cf
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Height(40), style.Padding(0, 16, 0, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			labelHelp(locales.CloudfrontInvalidationsHelp(), func() ui.Element { return sectionLabel(locales.CloudfrontSectionInvalidations()) })
			ui.Show(func() bool { cf.track(); return cf.invFor != "" }, func() {
				mono(ui.Text(func() string { cf.track(); return cf.invFor }).Style(style.FontSize(sizeLabel), style.TextColor(style.Palette.TextMuted)))
			})
			ui.Show(func() bool { cf.track(); return cf.invLoad }, func() {
				ui.Spinner().Style(style.Width(12), style.Height(12))
			})
			ui.Spacer()
			ghostButton(icons.Get("refresh-cw"), "", locales.CloudfrontRefreshInvs(), false).
				Disabled(func() bool { cf.track(); return cf.invFor == "" || cf.invLoad }).
				Label(locales.CloudfrontRefreshInvs()).
				OnClick(func() { a.cfLoadInvs(false) })
		})
		ui.DynamicOn(func() int {
			cf.track()
			switch {
			case cf.invFor == "":
				return 1
			case cf.invErr != "":
				return 2
			case len(cf.invs) == 0 && !cf.invLoad:
				return 3
			default:
				return 4
			}
		}, func(state int) {
			switch state {
			case 1:
				emptyBlock("cloud", locales.CloudfrontSelect(), "", 0)
			case 2:
				errorBanner([]float32{0, 12, 12, 12}, func() string { cf.track(); return locales.CloudfrontInvListFailed(cf.invErr) }, false, func() { a.cfLoadInvs(false) })
			case 3:
				emptyBlock("history", locales.CloudfrontNoInvs(), "", 0)
			default:
				toolTable(cf.invsSig, func(v cloud.Invalidation) string { return v.ID }, invColumns(), func(v cloud.Invalidation, col int) {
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
