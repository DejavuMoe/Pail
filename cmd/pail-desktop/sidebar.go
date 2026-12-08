package main

import (
	"reflect"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolIDs are the rows of the TOOLS group. Settings is not a tool: its row
// sits under the group and stays when the group is folded.
var toolIDs = []string{"sync", "cloudfront", "rules", "mime", "multipart"}

// sidebar is the account switcher, the bucket list and the tool list.
func (a *app) sidebar() {
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		bgTok(func(k tokens) s.Color { return k.Sidebar }),
	).Children(func() {
		a.accountSwitcher()
		a.bucketList()
		a.toolList()
	})
}

// accountSwitcher is the sidebar's 44px header, level with the toolbar. On
// macOS the traffic lights take the room c.TitleBar().Left at its left end;
// that room, like any free space here, drags the window.
func (a *app) accountSwitcher() {
	c := ui.Current()
	bar := c.TitleBar()
	ui.Row().Style(s.Height(topBarH), s.NoShrink(true), s.Align(s.Center)).DragWindow().Children(func() {
		ui.Show(func() bool { return bar.Get().Left > 0 }, func() {
			ui.Box().Style(
				s.Width(func() float32 { return bar.Get().Left }),
				s.Height(topBarH), s.NoShrink(true),
			)
		})
		a.accountButton()
	})
}

// accountButton is one 44px hover target: initial tile, name over region,
// chevron. It opens the account menu.
func (a *app) accountButton() {
	acctMemo := ui.NewMemoFunc(func() Account {
		a.accountsSig.Get()
		a.accountIDSig.Get()
		return a.account()
	}, func(x, y Account) bool { return reflect.DeepEqual(x, y) })
	nameSub := ui.NewMemo(func() [2]string {
		ac := acctMemo.Get()
		name, sub := ac.Name, ac.Region
		if sub == "" && ac.Profile != "" {
			sub = ac.Profile
		}
		if sub == "" {
			sub = ac.Endpoint
		}
		if ac.ID == "" {
			name, sub = locales.SidebarNoAccount(), locales.SidebarAddOneToStart()
		}
		return [2]string{name, sub}
	})
	btn := ui.ButtonBase().Key("account").
		Label(func() string { return locales.CommonAccount() }).
		Tooltip(func() string { return locales.SidebarSwitchAccount() }).
		Style(
			s.Height(topBarH), s.Grow(1), s.MinWidth(0), s.Padding(0, 16), s.Gap(8), s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		)
	btn.Children(func() {
		ui.Box().Style(
			s.Width(24), s.Height(24), s.Radius(RadiusControl),
			bgTok(func(k tokens) s.Color { return k.ActiveFill }),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Children(func() {
			ui.Text(func() string { return initialOf(nameSub.Get()[0]) }).Style(
				s.FontSize(sizeSecondary), s.FontWeight(600), s.TextColor(s.Palette.Text),
			)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(func() string { return nameSub.Get()[0] }).Style(
				s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true),
			)
			ui.Show(func() bool { return acctMemo.Get().SecretMissing }, func() {
				a.secretBadge()
			}, func() {
				ui.Text(func() string { return nameSub.Get()[1] }).Style(
					s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }), s.SingleLine(true),
				)
			})
		})
		ui.Icon(icons.Get("chevron-down")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
	})
	ringInside(btn)
	a.buttonMenu(btn, "account", locales.CommonAccount, func(m *menuBuilder) {
		ac := a.account()
		for _, x := range a.accountsSig.Peek() {
			x := x
			label := x.Name
			if x.SecretMissing {
				label = locales.SidebarAccountSecretMissing(x.Name)
			}
			m.Item(label, func() { a.selectAccount(x.ID) }).Icon("user").Radio(x.ID == a.accountIDSig.Peek())
		}
		m.Separator()
		m.Item(locales.SidebarAddAccount(), func() { a.openAccountForm(false) }).Icon("plus")
		m.Item(locales.SidebarAddFromLink(), a.openPasteLink).Icon("link")
		m.Separator()
		m.Item(locales.SidebarEditAccount(), func() { a.openAccountForm(true) }).Icon("pencil").Disabled(ac.ID == "")
		m.Item(locales.SidebarShareAccount(), a.openShareLink).Icon("external-link").Disabled(ac.ID == "")
		m.Item(locales.SidebarRemoveAccount(), a.askRemoveAccount).Icon("trash-2").Disabled(ac.ID == "")
	})
}

// secretBadge replaces the region line of an account that lost its secret: a
// Warning-tinted pill with a triangle icon (icon, fill and words; the text keeps
// the Text color for contrast).
func (a *app) secretBadge() {
	ui.Row().Style(
		s.Height(16), s.Padding(0, 5), s.Gap(3), s.Radius(RadiusSmall),
		s.Align(s.Center), s.AlignSelf(s.Start),
		s.Background(s.Palette.Warning.Alpha(0.14)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Warning.Alpha(0.45)),
	).Children(func() {
		ui.Icon(icons.Get("triangle-alert")).Style(s.FontSize(10), s.TextColor(s.Palette.Warning))
		ui.Text(func() string {
			return locales.SidebarSecretMissing()
		}).Style(s.FontSize(sizeSecondary), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
	})
}

func initialOf(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// sidebarLabel is a section label row: 16px side padding, 16 above, 6 below,
// with an optional count in TextSubtle.
func sidebarLabel[T ui.StringValue](title T, count func() int, trailing func()) {
	ui.Row().Style(s.Padding(16, 16, 6, 16), s.Gap(6), s.Align(s.Center)).Children(func() {
		sectionLabel(title)
		if count != nil {
			ui.Show(func() bool { return count() > 0 }, func() {
				ui.Text(func() string { return groupInt(count()) }).Style(
					s.FontSize(sizeSecondary), fgTok(func(k tokens) s.Color { return k.TextSubtle }),
				)
			})
		}
		ui.Spacer()
		if trailing != nil {
			trailing()
		}
	})
}

// sidebarRowH is the height of a sidebar row (sidebarItem).
const sidebarRowH = 28

// sidebarItem is one 28px source-list row. The row sits 8px in from the
// sidebar edge with 8px padding, so icons line up with the section labels.
// A disabled row is dimmed and does nothing.
func (a *app) sidebarItem(id string, icon *ui.SVG, name, region func() string, disabled func() bool) ui.Element {
	isDisabled := disabled
	if isDisabled == nil {
		isDisabled = func() bool { return false }
	}
	on := ui.NewMemo(func() bool {
		return !isDisabled() && a.isNavSel(id)
	})
	row := ui.ButtonBase().Key(id).Label(name).Disabled(isDisabled).Checked(on).Style(
		s.Height(sidebarRowH), s.Margin(0, 8), s.Padding(0, 8), s.Gap(8), s.Radius(RadiusControl), s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(s.Transparent)),
		s.Disabled(s.Opacity(0.4), s.Background(s.Transparent)),
	)
	ringInside(row)
	row.Children(func() {
		rowMark(&a.navMark, id, on.Get, row)
		ui.Icon(icon).Style(
			s.FontSize(14), s.TextColor(s.Palette.TextMuted),
			s.When(on, s.TextColor(s.Palette.Text)), // the second cue beside the fill
		)
		ui.Text(name).Style(
			s.FontSize(sizeBody), s.TextColor(s.Palette.Text),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		if region != nil {
			ui.Show(func() bool { return region() != "" }, func() {
				ui.Text(region).Style(
					s.FontSize(sizeSecondary),
					s.TextColor(ldTextSubtle),
					s.When(on, s.TextColor(s.Palette.TextMuted)), // TextSubtle on ActiveFill is under 3:1
					s.SingleLine(true), s.NoShrink(true),
				)
			})
		}
	})
	row.OnClick(func() {
		if isDisabled() {
			return
		}
		a.setNavSel(id)
		a.navigate()
	})
	return row
}

func (a *app) bucketList() {
	// The box writes bucketFilterSig; the twin is for the files that read it.
	var list *ui.ListElement[any, string]
	ui.Watch(a.bucketFilterSig.Get, func(v, was string) {
		a.bucketFilterSig.Set(v)
		if v == "" && was != "" && list != nil {
			// Cleared, the list is whole again: the bucket chosen through the
			// filter stays in view rather than the list going back to its top.
			sel := a.navSelSig.Peek()
			if i := slices.IndexFunc(a.bucketsSig.Peek(), func(b Bucket) bool { return "b:"+b.Name == sel }); i >= 0 {
				list.ScrollTo(i, s.Center)
			}
		}
	})
	hasAccount := ui.NewMemo(func() bool {
		a.accountsSig.Get()
		a.accountIDSig.Get()
		return a.hasAccount()
	})
	filteredBuckets := ui.NewMemoFunc(func() []Bucket {
		bs := a.bucketsSig.Get()
		filter := strings.ToLower(strings.TrimSpace(a.bucketFilterSig.Get()))
		if filter != "" {
			a.accountsSig.Get() // the aliases matched (bucketLabel)
			a.accountIDSig.Get()
		}
		if filter == "" {
			return bs
		}
		var out []Bucket
		for _, b := range bs {
			label := a.bucketLabel(b.Name)
			if b.Prefix != "" && label == b.Name {
				label = b.Name + "/" + b.Prefix
			}
			if strings.Contains(strings.ToLower(b.Name), filter) || strings.Contains(strings.ToLower(label), filter) {
				out = append(out, b)
			}
		}
		return out
	}, sameBuckets)

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		sidebarLabel(func() string {
			return locales.SidebarBuckets()
		}, func() int {
			return len(a.bucketsSig.Get())
		}, func() {
			busySpinner(a.bucketsLoadSig.Get, 12, 0)
			ui.Show(hasAccount, func() {
				iconButton(icons.Get("plus"), locales.SidebarNewBucket).OnClick(func() {
					a.openNewBucket()
				})
			})
		})
		// Its edge on the rows' fills (8), its icon on their icons (16).
		ui.Box().Style(s.Margin(0, 8, 8, 8)).Children(func() {
			searchBox(a.bucketFilterSig, &a.filterEl, locales.SidebarFilterBuckets, locales.SidebarFilterBuckets, 0, icons.Get("search"), icons.Get("x"))
		})
		ui.Show(func() bool { return a.bucketsErrSig.Get() != "" }, func() {
			ui.Dynamic(func() {
				a.bucketsErrSig.Get() // bucketsFix is written with it
				a.accountsSig.Get()
				ui.Column().Style(
					s.Margin(0, 8, 8, 8), s.Padding(8), s.Gap(6), s.Radius(RadiusControl),
					s.Background(s.Palette.Danger.Alpha(0.10)),
					s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.35)),
				).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Start)).Children(func() {
						ui.Icon(icons.Get("circle-alert")).Style(s.FontSize(14), s.TextColor(s.Palette.Danger), s.NoShrink(true), s.Margin(1, 0, 1, 0))
						ui.Text(a.bucketsErrText()).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
					})
					ui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
						switch a.bucketsFix {
						case fixUnlock:
							secondaryButton(locales.SidebarUnlock(), false).Disabled(a.bucketsLoadSig).OnClick(func() {
								id := a.accountIDSig.Peek()
								a.askUnlock("buckets", func() {
									if a.accountIDSig.Peek() == id {
										a.loadBuckets(true)
									}
								})
							})
						case fixSecret:
							secondaryButton(locales.SidebarEnterSecret(), false).OnClick(func() { a.openAccountForm(true) })
						case fixNameBuckets:
							// A refused list keeps Retry (the policy may just have been
							// granted) and adds the way out for a key that may not list.
							secondaryButton(locales.CommonRetry(), false).Disabled(a.bucketsLoadSig).OnClick(func() { a.loadBuckets(true) })
							secondaryButton(locales.SidebarNameBuckets(), false).OnClick(func() { a.openAccountForm(true) })
						default:
							secondaryButton(locales.CommonRetry(), false).Disabled(a.bucketsLoadSig).OnClick(func() { a.loadBuckets(true) })
						}
					})
				})
			})
		})
		ui.Show(func() bool { return len(filteredBuckets.Get()) == 0 && len(a.bucketsSig.Get()) > 0 }, func() {
			ui.Text(func() string {
				return locales.SidebarNoMatching()
			}).Style(secondaryText, s.Padding(8, 16))
		})
		ui.Show(func() bool {
			return len(a.bucketsSig.Get()) == 0 && !a.bucketsLoadSig.Get() && a.bucketsErrSig.Get() == "" && hasAccount.Get()
		}, func() {
			ui.Text(func() string {
				return locales.SidebarNoBuckets()
			}).Style(secondaryText, s.Padding(8, 16))
		})
		// The rows are made only while in view, and two beyond each edge: an
		// account of ten thousand buckets costs what one of a hundred does.
		// A row is a *Bucket (stableRows), so that the list shares the one ui.List
		// of anys with the tool tables.
		list = ui.List(stableRows(filteredBuckets.Get, sidebarKey, sameBucket), func(r any) string { return r.(*Bucket).Name }, func(r any, _ ui.ListRow) {
			b := *r.(*Bucket)
			a.vc.builds.bucketRows++
			a.vc.bucketRowsLive++
			ui.OnCleanup(func() { a.vc.bucketRowsLive-- })
			name := b.Name
			prefix := b.Prefix
			bRegion := b.Region
			labelFn := func() string {
				a.accountsSig.Get() // the alias (bucketLabel)
				a.accountIDSig.Get()
				label := a.bucketLabel(name)
				if prefix != "" && label == name {
					// Several folders of buckets tell apart by their paths; an
					// alias the user gave stands for both.
					label = name + "/" + prefix
				}
				return label
			}
			regionFn := func() string {
				a.accountsSig.Get()
				a.accountIDSig.Get()
				return rowRegion(bRegion, a.account().Region)
			}
			tipFn := func() string {
				a.accountsSig.Get()
				a.accountIDSig.Get()
				tip := a.bucketTip(name)
				if bRegion != "" {
					tip += " · " + bRegion
				}
				if prefix != "" { // a named bucket opens in this folder
					tip += " · " + prefix
				}
				return tip
			}
			item := a.sidebarItem("b:"+name, icons.Get("database"), labelFn, regionFn, nil).Tooltip(tipFn)
			a.contextMenu(item, menuSpec{name: func() string { return locales.MenuBucketActions(name) }}, func(m *menuBuilder) {
				m.Item(locales.SidebarOpen(), func() { a.openBucket(name) }).Icon("folder-open")
				m.Item(locales.SidebarBucketSettings(), func() { a.openBucketSettings(name) }).Icon("sliders-horizontal")
				m.Item(locales.SidebarSetAlias(), func() { a.openAliasDialog(name) }).Icon("pencil")
				m.Separator()
				m.Item(locales.SidebarDownloadBucket(), func() { a.downloadBucket(name) }).Icon("download")
				m.Item(locales.SidebarCopyContents(), func() { a.openBucketCopy(name, false) }).Icon("copy")
				m.Item(locales.SidebarMoveContents(), func() { a.openBucketCopy(name, true) }).Icon("arrow-left-right")
				m.Separator()
				m.Item(locales.SidebarChangeClass(), func() {
					a.openRewrite(false, rewriteScope{loc: a.bucketRoot(name), all: true})
				}).Icon("layers")
				m.Item(locales.SidebarChangeEncryption(), func() {
					a.openRewrite(true, rewriteScope{loc: a.bucketRoot(name), all: true})
				}).Icon("file-lock")
				if a.cfAvailable() {
					m.Item(locales.SidebarInvalidateCloudFront(), func() { a.invalidateBucket(name) }).Icon("cloud")
				}
				// Emptying and deleting the bucket on the service are in
				// Bucket settings › Empty or delete, not one click away here.
				m.Separator()
				m.Item(locales.SidebarCopyName(), func() {
					a.copyText(name)
					a.toast(locales.SidebarBucketNameCopied())
				}).Icon("tag")
			})
		}).RowHeight(sidebarRowH).Overscan(2).Label(locales.SidebarBuckets).Style(s.Grow(1), s.MinHeight(0))
		list.ScrollbarInsets(s.Pad(0, 2, 0, 0)) // as paneScroll's
		a.bucketRows = list
		ui.OnCleanup(func() {
			if a.bucketRows == list {
				a.bucketRows = nil
			}
		})
	})
}

// rowRegion is the region a bucket row shows on its right: only one that
// differs from the account's own (which the account switcher already shows),
// and none when the account names no region. The row's tooltip says the
// region either way.
func rowRegion(bucket, account string) string {
	if account == "" || bucket == account {
		return ""
	}
	return bucket
}

// toolList is the TOOLS group at the foot of the sidebar, then Settings. The
// header folds the group (collapseTools in settings.json); folded, only the
// row of the tool that is open stays, so that the sidebar still says where the
// user is. Settings shows either way.
func (a *app) toolList() {
	row := func(id string) {
		cmd := a.cmd("tool." + id)
		disabledFn := func() bool { return !a.cmdOn(cmd) }
		a.sidebarItem("t:"+id, icons.Get(cmd.Icon), func() string {
			return cmd.text()
		}, nil, disabledFn)
	}
	ui.Column().Style(s.Padding(0, 0, 8, 0)).Children(func() {
		a.toolsHeader()
		for _, id := range toolIDs {
			id := id
			ui.Show(func() bool {
				return !a.collapseToolsSig.Get() || a.toolSig.Get() == id
			}, func() {
				row(id)
			})
		}
		ui.Box().Style(s.Height(8), s.NoShrink(true))
		row("settings")
	})
}

// toolsHeader is the "TOOLS" label as a button: the label, then a 12px chevron
// (down while the group shows, right while it is folded). The row is inset
// like the list rows (8 and 8), so the label stays level with their icons.
func (a *app) toolsHeader() {
	b := ui.ButtonBase().Key("tools-header").
		Label(func() string { return locales.SidebarTools() }).
		Tooltip(func() string {
			if a.collapseToolsSig.Get() {
				return locales.SidebarToolsExpand()
			}
			return locales.SidebarToolsCollapse()
		}).
		Expanded(func() bool { return !a.collapseToolsSig.Get() }).
		Style(
			s.Height(24), s.Margin(10, 8, 2, 8), s.Padding(0, 8), s.Gap(4), s.Radius(RadiusControl),
			s.Align(s.Center), s.AlignSelf(s.Start),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		)
	b.Children(func() {
		sectionLabel(func() string { return locales.SidebarTools() })
		ui.Show(a.collapseToolsSig, func() {
			ui.Icon(icons.Get("chevron-right")).Style(s.FontSize(12), s.TextColor(ldTextSubtle))
		}, func() {
			ui.Icon(icons.Get("chevron-down")).Style(s.FontSize(12), s.TextColor(ldTextSubtle))
		})
	})
	b.OnClick(func() {
		a.setCollapseTools(!a.collapseToolsSig.Peek())
	})
}

// setCollapseTools folds or unfolds the TOOLS group and persists the choice.
func (a *app) setCollapseTools(on bool) {
	a.setCollapseToolsState(on)
	a.applySetting("collapseTools", func(st *core.Settings) { st.CollapseTools = on }, func() {
		a.setCollapseToolsState(a.svc.Settings().CollapseTools)
	})
}

// navigate reacts to a new sidebar choice.
func (a *app) navigate() {
	switch {
	case strings.HasPrefix(a.navSelSig.Peek(), "b:"):
		a.openBucket(strings.TrimPrefix(a.navSelSig.Peek(), "b:"))
	case strings.HasPrefix(a.navSelSig.Peek(), "t:"):
		a.openTool(strings.TrimPrefix(a.navSelSig.Peek(), "t:"))
	}
}

// bucketsFix is what the error of the bucket list offers besides its text.
type bucketsFix uint8

const (
	fixRetry       bucketsFix = iota // Retry: a network or service error
	fixUnlock                        // Unlock: the encrypted vault is locked
	fixSecret                        // Enter secret: the account lost its secret
	fixNameBuckets                   // Retry, and Name buckets: the key may not list buckets
)

// bucketsErrText is the error line of the bucket list. The missing-secret
// message is computed on read, so it follows a language change.
func (a *app) bucketsErrText() string {
	if a.bucketsFix == fixSecret {
		return locales.StateBucketsSecretMissing()
	}
	return a.bucketsErrSig.Peek()
}
