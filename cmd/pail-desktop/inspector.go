package main

import (
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// inspectorTabs: name is the English identifier (tests and audits address the
// tabs by it); label says it in the language the app shows.
var inspectorTabs = []struct {
	name, icon string
	label      func() string
}{
	{"Overview", "info", locales.InspectorTabOverview}, {"Headers", "sliders-horizontal", locales.InspectorTabHeaders},
	{"Tags", "tag", locales.InspectorTabTags}, {"Permissions", "shield", locales.InspectorTabPermissions},
	{"Versions", "history", locales.InspectorTabVersions},
}

// inspectorTabBar is a 40px strip of 28x28 icon tabs; the active one is
// Text-colored with a 2px Accent underline.
func (a *app) inspectorTabBar() {
	tabs := ui.TabsBase(a.inspTabSig)
	// 9 in, so the first 14px icon (7 inside its 28px tab) stands on the body's
	// 16px edge.
	line := newMarkGroup()
	tabs.List.Style(style.Height(40), style.Gap(4), style.Padding(0, 9), style.Align(style.Center)).Children(func() {
		for i, t := range inspectorTabs {
			idx := i
			t := t
			on := func() bool { return a.inspTabSig.Get() == idx }
			tab := tabs.Tab().
				Label(func() string { a.langRev.Get(); return t.label() }).
				Tooltip(func() string { a.langRev.Get(); return t.label() }).
				Style(
					style.Width(28), style.Height(28), style.Radius(RadiusControl),
					style.Align(style.Center), style.Justify(style.Center),
					style.Hover(style.Background(style.Palette.SurfaceHover)),
					style.Checked(style.Background(style.Transparent)),
				)
			tab.Children(func() {
				ui.Icon(icons.Get(t.icon)).Style(
					style.FontSize(14),
					style.TextColor(style.Palette.TextMuted),
					style.When(on, style.TextColor(style.Palette.Text)),
				)
				tabIndicator(line, idx, on, tab)
			})
		}
	})
}

// inspector is the right-hand detail panel.
func (a *app) inspector() {
	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0),
		style.Background(style.Palette.Background),
		style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1),
	)
	root.Children(func() {
		a.inspectorTabBar()
		hairline()
		paneScroll(func() {
			ui.Column().Style(style.Padding(16), style.Gap(16)).Children(func() {
				a.inspectorBody()
			})
		})
		a.inspectorFooter()
	})
}

func (a *app) inspectorBody() {
	type bodyKey struct {
		mode    int
		key     string
		inspTab int
		lang    uint64
	}
	const (
		modeFolderSummary = iota
		modeDeleted
		modeMultiHeaders
		modeMultiSummary
		modeObject
		modeFolder
	)
	ui.DynamicOn(func() bodyKey {
		a.rowsSig.Get()
		a.listingRev.Get()
		a.selSet.Len()
		del := a.deletedModeSig.Get()
		tab := a.inspTabSig.Get()
		lang := a.langRev.Get()
		n := a.selectedCount()
		key, _ := a.soleSelected()
		switch {
		case del && n > 0:
			return bodyKey{mode: modeDeleted, lang: lang}
		case n > 1 && tab == 1:
			return bodyKey{mode: modeMultiHeaders, inspTab: tab, lang: lang}
		case n > 1:
			return bodyKey{mode: modeMultiSummary, lang: lang}
		case n == 1 && !strings.HasSuffix(key, "/"):
			return bodyKey{mode: modeObject, key: key, inspTab: tab, lang: lang}
		case n == 1:
			return bodyKey{mode: modeFolder, key: key, lang: lang}
		default:
			return bodyKey{mode: modeFolderSummary, lang: lang}
		}
	}, func(k bodyKey) {
		switch k.mode {
		case modeDeleted:
			ui.Dynamic(func() {
				a.rowsSig.Get()
				a.listingRev.Get()
				a.selSet.Len()
				a.deletedModeSig.Get()
				a.langRev.Get()
				a.deletedInspector()
			})
		case modeMultiHeaders:
			a.multiHeaders()
		case modeMultiSummary:
			ui.Dynamic(func() {
				a.rowsSig.Get()
				a.listingRev.Get()
				a.selSet.Len()
				a.langRev.Get()
				a.multiSummary()
			})
		case modeObject:
			a.objectTabs(k.key, k.inspTab)
		case modeFolder:
			ui.Dynamic(func() {
				a.rowsSig.Get()
				a.listingRev.Get()
				a.langRev.Get()
				idx, ok := a.byKey[k.key]
				if !ok || idx < 0 || idx >= len(a.rows) {
					return
				}
				a.folderOverview(a.rows[idx])
			})
		default:
			ui.Dynamic(func() {
				a.scopeSig.Get()
				a.rowsSig.Get()
				a.listingRev.Get()
				a.loadingSig.Get()
				a.navRev.Get()
				a.langRev.Get()
				a.currentFolderSummary()
			})
		}
	})
}

func (a *app) header(icon, title, sub string) {
	ui.Row().Style(style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(24), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(style.Palette.Text), style.SingleLine(true))
			mutedText(sub).Style(style.SingleLine(true))
		})
	})
}

func (a *app) headerReactive(icon, title string, sub func() string) {
	ui.Row().Style(style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(24), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(style.Palette.Text), style.SingleLine(true))
			mutedText(sub).Style(style.SingleLine(true))
		})
	})
}

func (a *app) multiSummary() {
	folders, files, bytes := a.selectedInfo()
	a.header("layers", locales.CommonItems(a.selSet.Len())+" · "+humanBytes(bytes), locales.InspectorMultiple())
	rows := []KV{{locales.InspectorFolders(), groupInt(folders)}, {locales.InspectorObjects(), groupInt(files)}, {sumLabel(folders), humanBytes(bytes)}}
	kvTable(rows, false)
}

func (a *app) currentFolderSummary() {
	folders, files, bytes := a.folderSummary()
	title := a.bucketLabel(a.scope.Bucket)
	if parts := splitPrefix(a.scope.Prefix); len(parts) > 0 {
		title = parts[len(parts)-1]
	}
	a.header("folder-open", title, locales.InspectorCurrentFolder())
	rows := []KV{
		{locales.InspectorItems(), groupInt(folders + files)},
		{locales.InspectorFolders(), groupInt(folders)},
		{locales.InspectorObjects(), groupInt(files)},
		{sumLabel(folders), humanBytes(bytes)},
	}
	if b, ok := a.bucket(); ok {
		if b.Region != "" {
			rows = append(rows, KV{locales.CommonRegion(), b.Region})
		}
		rows = append(rows, KV{locales.CommonAccount(), a.account().Name})
	}
	kvTable(rows, false)
	if a.loading {
		mutedText(locales.InspectorStillLoading())
	}
}

func (a *app) folderOverview(e Entry) {
	a.header("folder", e.Name, locales.InspectorFolder())
	kvTable([]KV{{locales.CommonPrefix(), e.Key}, {locales.InspectorUri(), a.objectURI(e.Key)}}, true,
		copyField(locales.CommonPrefix()), kvCopy{locales.InspectorCopyUri(), locales.InspectorCopiedUri()})
	a.folderSizeDetail(e)
}

// folderSizeDetail is a folder's size in the inspector once it is known (with
// its object count), "Calculating…" while it is walked, and otherwise the
// Calculate size button (foldersize.go).
func (a *app) folderSizeDetail(e Entry) {
	ui.Dynamic(func() {
		a.sizeRev.Get()
		a.langRev.Get()
		fs := a.folderSizeOf(e.Key)
		switch {
		case fs != nil && fs.state == sizeReady:
			kvTable([]KV{{locales.CommonSize(), locales.ScopeCountSummary(locales.CommonObjects(fs.est.Objects), humanBytes(fs.est.Bytes))}}, false)
		case fs != nil && (fs.state == sizeQueued || fs.state == sizeRunning):
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Spinner().Style(style.Width(12), style.Height(12))
				mutedText(locales.ObjectsSizeCalculating())
			})
		default:
			ui.Row().Children(func() {
				if b := a.commandButton("foldersize", true, "inspector"); b != (ui.Element{}) {
					b.Style(style.Margin(0, 0, 0, -8)) // the icon lines up with the labels above
				}
			})
		}
	})
}

// objectTabs shows the tab chosen for the single selected object.
func (a *app) objectTabs(key string, inspTab int) {
	idx, ok := a.byKey[key]
	if !ok || idx < 0 || idx >= len(a.rows) {
		return
	}
	e := a.rows[idx]
	// Overview, Headers and Tags need the HEAD answer; the rest only the key.
	needsHead := inspTab <= 2
	ui.DynamicOn(func() loadPhase {
		if !needsHead {
			return loadReady
		}
		a.headRev.Get()
		return a.headState
	}, func(phase loadPhase) {
		if needsHead {
			switch phase {
			case loadBusy:
				a.header(icons.NameFor(e.Key, false), e.Name, humanBytes(e.Size))
				loadingLine(locales.InspectorLoadingDetails())
				return
			case loadFailed:
				a.header(icons.NameFor(e.Key, false), e.Name, humanBytes(e.Size))
				ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
					ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.NoShrink(true), style.Margin(1, 0, 1, 0))
					ui.Text(func() string {
						a.headRev.Get()
						a.langRev.Get()
						return locales.InspectorLoadFailed(a.headErr)
					}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
				})
				ghostButton(icons.Get("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false).OnClick(func() {
					a.headKey = "" // load again
					a.ensureHead()
				})
				return
			}
		}
		a.headerReactive(icons.NameFor(e.Key, false), e.Name, func() string {
			a.headRev.Get()
			if a.headState == loadReady && a.head.ContentType != "" {
				return a.head.ContentType
			}
			return humanBytes(e.Size)
		})
		switch inspTab {
		case 0:
			ui.Dynamic(func() {
				a.headRev.Get()
				a.scopeSig.Get()
				a.navRev.Get()
				a.langRev.Get()
				a.overviewTab(e)
			})
		case 1:
			a.headersTab()
		case 2:
			a.tagsTab()
		case 3:
			a.permissionsTab()
		case 4:
			a.versionsTab()
		}
	})
}

func (a *app) overviewTab(e Entry) {
	uri, url := a.objectURI(e.Key), a.objectURL(e.Key)
	info := a.head
	size := e.Size
	if a.headState == loadReady {
		size = info.Size
	}
	ui.Column().Style(style.Gap(8)).Children(func() {
		kvRow(locales.CommonSize(), locales.InspectorSizeBytes(humanBytes(size), groupInt(int(size))), false, kvCopy{})
		mod := e.Modified
		if a.headState == loadReady && !info.Modified.IsZero() {
			mod = info.Modified
		}
		kvRow(locales.InspectorModified(), formatTime(mod), false, kvCopy{})
		cls := e.StorageClass
		if a.headState == loadReady && info.StorageClass != "" {
			cls = info.StorageClass
		}
		kvRow(locales.InspectorStorageClass(), storageLabel(cls), false, kvCopy{})
		if a.headState == loadReady {
			if info.ContentType != "" {
				kvRow(locales.InspectorContentType(), info.ContentType, false, kvCopy{})
			}
			if info.SSE != "" {
				enc := info.SSE
				if info.KMSKeyID != "" {
					enc += " · " + info.KMSKeyID
				}
				kvRow(locales.InspectorEncryption(), enc, false, kvCopy{})
			}
			if info.Restore != "" {
				kvRow(locales.InspectorRestoreStatus(), restoreStatusText(info.Restore), false, kvCopy{})
			}
			if info.LockMode != "" {
				kvRow(locales.InspectorObjectLock(), locales.InspectorLockUntil(info.LockMode, formatTime(info.RetainUntil)), false, kvCopy{})
			}
			if info.LegalHold {
				kvRow(locales.InspectorLegalHold(), locales.InspectorLegalHoldOn(), false, kvCopy{})
			}
			if info.ReadOnlyReason != "" {
				kvRow(locales.InspectorReadOnly(), info.ReadOnlyReason, false, kvCopy{})
			}
		}
		etag := e.ETag
		if a.headState == loadReady && info.ETag != "" {
			etag = info.ETag
		}
		kvRow(locales.InspectorEtag(), etag, true, kvCopy{})
		if a.headState == loadReady && info.VersionID != "" && info.VersionID != "null" {
			kvRow(locales.InspectorVersionId(), info.VersionID, true, kvCopy{locales.InspectorCopyVersionId(), locales.InspectorCopiedVersionId()})
		}
		kvRow(locales.CommonKey(), e.Key, true, kvCopy{locales.InspectorCopyKey(), locales.InspectorCopiedKey()})
		kvRow(locales.InspectorUri(), uri, true, kvCopy{locales.InspectorCopyUri(), locales.InspectorCopiedUri()})
		kvRow(locales.InspectorUrl(), url, true, kvCopy{locales.InspectorCopyUrl(), locales.InspectorCopiedUrl()})
		if cdn := a.objectCDN(e.Key); cdn != "" {
			kvLong(locales.InspectorCdnUrl(), cdn, func() {
				copyButton(kvCopy{locales.InspectorCopyCdnUrl(), locales.InspectorCopiedCdnUrl()}, cdn)
				iconButton(icons.Get("external-link"), locales.InspectorOpenCdnUrl()).OnClick(func() {
					a.openExternal(cdn)
				})
			})
		}
	})
}

// inspectorLabel is a property label: 12px, weight 500, TextMuted (not
// TextSubtle, so that it is not taken for a placeholder).
func inspectorLabel(s string) ui.Element {
	return ui.Text(s).Style(style.FontSize(sizeSecondary), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
}

// kvRow is one label/value line. Long identifiers (monospace) take a line
// of their own with a copy button at the top right.
func kvRow(label, value string, monospace bool, cp kvCopy) {
	if monospace {
		kvLong(label, value, func() {
			if cp.label != "" {
				copyButton(cp, value)
			}
		})
		return
	}
	ui.Row().Key(label).Style(style.Gap(8), style.Align(style.Start)).Children(func() {
		inspectorLabel(label).Style(style.Width(96), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0)).Selectable()
	})
}

// kvLong is a long value on a line of its own: the label above it with the
// actions (icon buttons) at the right, the value below in 12px monospace.
func kvLong(label, value string, actions func()) {
	ui.Column().Key(label).Style(style.Gap(2)).Children(func() {
		ui.Row().Style(style.Height(24), style.Gap(2), style.Align(style.Center)).Children(func() {
			inspectorLabel(label).Style(style.Grow(1))
			actions()
		})
		mono(ui.Text(value).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text)).Selectable())
	})
}

// kvCopy says what a copy button is called and what the toast says after it
// copied (both in the language of the moment).
type kvCopy struct{ label, done string }

// copyField is the generic copy button of a value called name.
func copyField(name string) kvCopy {
	return kvCopy{locales.InspectorCopyField(name), locales.InspectorCopiedField(name)}
}

// copyButton is a small icon button that copies value and toasts.
func copyButton(cp kvCopy, value string) {
	c := ui.Current()
	iconButton(icons.Get("copy"), cp.label).OnClick(func() {
		c.WriteClipboard(value)
		c.Toast(cp.done)
	})
}

// kvTable renders read-only label/value rows: no grid, 8px between rows.
// Values flagged monospace (or long ones) take their own line.
// copies[i], when given, names the copy button of a long value in rows[i].
func kvTable(rows []KV, monospaceValues bool, copies ...kvCopy) {
	if len(rows) == 0 {
		mutedText(locales.CommonNone())
		return
	}
	ui.Column().Style(style.Gap(8)).Children(func() {
		for i, kv := range rows {
			ui.Column().Key(i).Children(func() {
				if len(kv.Value) > 28 {
					cp := copyField(kv.Key)
					if i < len(copies) && copies[i].label != "" {
						cp = copies[i]
					}
					kvRow(kv.Key, kv.Value, true, cp)
					return
				}
				ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
					inspectorLabel(kv.Key).Style(style.Width(96), style.NoShrink(true))
					v := ui.Text(kv.Value).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0)).Selectable()
					if monospaceValues {
						mono(v.Style(style.FontSize(sizeSecondary)))
					}
				})
			})
		}
	})
}

// sumLabel names a sum of sizes. S3 keeps no size for a folder, so with
// folders among the items the sum covers the objects alone, and says so.
func sumLabel(folders int) string {
	if folders > 0 {
		return locales.InspectorObjectsSize()
	}
	return locales.InspectorTotalSize()
}
