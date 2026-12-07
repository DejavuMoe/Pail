package main

import (
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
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
				Label(func() string { return t.label() }).
				Tooltip(func() string { return t.label() }).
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

// inspector is the right-hand detail panel. It owns the read of the details of
// the object chosen: the read is made as the panel is, and goes with it.
func (a *app) inspector() {
	root := ui.Column().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0),
		style.Background(style.Palette.Background),
		style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1),
	)
	root.Children(func() {
		a.mountHead()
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

// bodyKey is what decides the shape of the inspector's body. What each shape
// says follows the language and the data in its own bindings, so neither is
// part of it.
type bodyKey struct {
	mode    int
	key     string
	inspTab int
}

const (
	modeFolderSummary = iota
	modeDeleted
	modeMultiHeaders
	modeMultiSummary
	modeObject
	modeFolder
)

func (a *app) inspectorBody() {
	ui.DynamicOn(func() bodyKey {
		a.rowsSig.Get()
		del := a.deletedModeSig.Get()
		tab := a.inspTabSig.Get()
		n := a.selectedCount()
		key, _ := a.soleSelected()
		switch {
		case del && n > 0:
			return bodyKey{mode: modeDeleted, key: key}
		case n > 1 && tab == 1:
			return bodyKey{mode: modeMultiHeaders}
		case n > 1:
			return bodyKey{mode: modeMultiSummary}
		case n == 1 && !strings.HasSuffix(key, "/"):
			return bodyKey{mode: modeObject, key: key, inspTab: tab}
		case n == 1:
			return bodyKey{mode: modeFolder, key: key}
		default:
			return bodyKey{mode: modeFolderSummary}
		}
	}, func(k bodyKey) {
		switch k.mode {
		case modeDeleted:
			a.deletedInspector(k.key)
		case modeMultiHeaders:
			a.multiHeaders()
		case modeMultiSummary:
			a.multiSummary()
		case modeObject:
			a.objectTabs(k.key, k.inspTab)
		case modeFolder:
			a.folderOverview(k.key)
		default:
			a.currentFolderSummary()
		}
	})
}

// entryMemo follows the row of key in the listing: it keeps the last one it
// saw while the listing is being replaced.
func (a *app) entryMemo(key string) *ui.Memo[Entry] {
	var last Entry
	return ui.NewMemo(func() Entry {
		a.rowsSig.Get()
		if idx, ok := a.byKey[key]; ok && idx >= 0 && idx < len(a.rows) {
			last = a.rows[idx]
		}
		return last
	})
}

// headerLine is the icon, title and subtitle that open the inspector.
func headerLine[T, U ui.StringValue](icon string, title T, sub U) {
	ui.Row().Style(style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(24), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(14), style.FontWeight(600), style.TextColor(style.Palette.Text), style.SingleLine(true))
			mutedText(sub).Style(style.SingleLine(true))
		})
	})
}

// headerBound is headerLine for callers on the app.
func (a *app) headerBound(icon string, title, sub func() string) { headerLine(icon, title, sub) }

// str is a constant as a binding.
func str(s string) func() string { return func() string { return s } }

// kvEntry is one row of kvTable: the label and value are bindings. A long value
// (or one that is mono) takes a line of its own, with a copy button.
type kvEntry struct {
	label, value func() string
	mono         bool   // always on a line of its own
	cp           kvCopy // the copy button of a long value; zero: the generic one
}

func (a *app) multiSummary() {
	headerLine("layers", func() string {
		_, _, bytes := a.selectedInfo()
		return locales.CommonItems(a.selectedCount()) + " · " + humanBytes(bytes)
	}, locales.InspectorMultiple)
	kvTable(
		kvEntry{label: locales.InspectorFolders, value: func() string { f, _, _ := a.selectedInfo(); return groupInt(f) }},
		kvEntry{label: locales.InspectorObjects, value: func() string { _, n, _ := a.selectedInfo(); return groupInt(n) }},
		kvEntry{label: func() string { f, _, _ := a.selectedInfo(); return sumLabel(f) }, value: func() string { _, _, b := a.selectedInfo(); return humanBytes(b) }},
	)
}

func (a *app) currentFolderSummary() {
	totals := ui.NewMemo(func() [3]int64 {
		f, n, b := a.folderSummary()
		return [3]int64{int64(f), int64(n), b}
	})
	type where struct {
		region, account string
		ok              bool
	}
	loc := ui.NewMemo(func() where {
		a.scopeSig.Get()
		a.bucketsSig.Get()
		a.accountsSig.Get()
		a.accountIDSig.Get()
		b, ok := a.bucket()
		return where{region: b.Region, account: a.account().Name, ok: ok}
	})
	headerLine("folder-open", func() string {
		sc := a.scopeSig.Get()
		a.bucketsSig.Get()
		a.accountsSig.Get()
		a.accountIDSig.Get()
		title := a.bucketLabel(sc.Bucket)
		if parts := splitPrefix(sc.Prefix); len(parts) > 0 {
			title = parts[len(parts)-1]
		}
		return title
	}, locales.InspectorCurrentFolder)
	ui.Column().Style(style.Gap(8)).Children(func() {
		kvLines(
			kvEntry{label: locales.InspectorItems, value: func() string { t := totals.Get(); return groupInt(int(t[0] + t[1])) }},
			kvEntry{label: locales.InspectorFolders, value: func() string { return groupInt(int(totals.Get()[0])) }},
			kvEntry{label: locales.InspectorObjects, value: func() string { return groupInt(int(totals.Get()[1])) }},
			kvEntry{label: func() string { return sumLabel(int(totals.Get()[0])) }, value: func() string { return humanBytes(totals.Get()[2]) }},
		)
		ui.Show(func() bool { w := loc.Get(); return w.ok && w.region != "" }, func() {
			kvLines(kvEntry{label: locales.CommonRegion, value: func() string { return loc.Get().region }})
		})
		ui.Show(func() bool { return loc.Get().ok }, func() {
			kvLines(kvEntry{label: locales.CommonAccount, value: func() string { return loc.Get().account }})
		})
	})
	ui.Show(a.loadingSig.Get, func() {
		mutedText(locales.InspectorStillLoading)
	})
}

func (a *app) folderOverview(key string) {
	ent := a.entryMemo(key)
	headerLine("folder", func() string { return ent.Get().Name }, locales.InspectorFolder)
	kvTable(
		kvEntry{label: locales.CommonPrefix, value: func() string { return ent.Get().Key }, mono: true, cp: copyFieldOf(locales.CommonPrefix)},
		kvEntry{label: locales.InspectorUri, value: func() string { a.scopeSig.Get(); return a.objectURI(ent.Get().Key) }, mono: true,
			cp: kvCopy{locales.InspectorCopyUri, locales.InspectorCopiedUri}},
	)
	a.folderSizeDetail(key)
}

// folderSizeKind is what the inspector says of a folder's size.
type folderSizeKind uint8

const (
	folderSizeAsk folderSizeKind = iota
	folderSizeBusy
	folderSizeDone
)

// folderSizeDetail is a folder's size in the inspector once it is known (with
// its object count), "Calculating…" while it is walked, and otherwise the
// Calculate size button (foldersize.go).
func (a *app) folderSizeDetail(key string) {
	ui.DynamicOn(func() folderSizeKind {
		a.sizeRev.Get()
		fs := a.folderSizeOf(key)
		switch {
		case fs != nil && fs.state == sizeReady:
			return folderSizeDone
		case fs != nil && (fs.state == sizeQueued || fs.state == sizeRunning):
			return folderSizeBusy
		}
		return folderSizeAsk
	}, func(k folderSizeKind) {
		switch k {
		case folderSizeDone:
			kvTable(kvEntry{label: locales.CommonSize, value: func() string {
				a.sizeRev.Get()
				fs := a.folderSizeOf(key)
				if fs == nil {
					return ""
				}
				return locales.ScopeCountSummary(locales.CommonObjects(fs.est.Objects), humanBytes(fs.est.Bytes))
			}})
		case folderSizeBusy:
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Spinner().Style(style.Width(12), style.Height(12))
				mutedText(locales.ObjectsSizeCalculating)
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

// headTabKind is what an object's Overview, Headers and Tags show while the
// details are read.
type headTabKind uint8

const (
	headTabLoading headTabKind = iota
	headTabFailed
	headTabReady
)

// objectTabs shows the tab chosen for the single selected object.
func (a *app) objectTabs(key string, inspTab int) {
	ent := a.entryMemo(key)
	view := a.mg.head.s()
	icon := icons.NameFor(key, false)
	name := func() string { return ent.Get().Name }
	// Overview, Headers and Tags need the HEAD answer; the rest only the key.
	if inspTab > 2 {
		headerLine(icon, name, func() string { return humanBytes(ent.Get().Size) })
		switch inspTab {
		case 3:
			a.permissionsTab()
		case 4:
			a.versionsTab()
		}
		return
	}
	kind := view.Select(func(v *headView) headTabKind {
		switch {
		case v.phase == loadFailed:
			return headTabFailed
		case v.phase == loadReady && v.d.key == key:
			return headTabReady
		}
		return headTabLoading
	})
	ui.DynamicOn(kind.Get, func(k headTabKind) {
		switch k {
		case headTabLoading:
			headerLine(icon, name, func() string { return humanBytes(ent.Get().Size) })
			loadingLine(locales.InspectorLoadingDetails)
		case headTabFailed:
			headerLine(icon, name, func() string { return humanBytes(ent.Get().Size) })
			errorLine(func() string {
				return locales.InspectorLoadFailed(view.Select(func(v *headView) string { return v.err }).Get())
			})
			retry := ghostButton(icons.Get("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false)
			retry.Label(locales.CommonRetry)
			retry.Tooltip(locales.CommonRetry)
			retry.OnClick(a.headRetry)
		default:
			ctype := view.Select(func(v *headView) string { return v.d.info.ContentType })
			headerLine(icon, name, func() string {
				if ct := ctype.Get(); ct != "" {
					return ct
				}
				return humanBytes(ent.Get().Size)
			})
			switch inspTab {
			case 0:
				a.overviewTab(key, ent)
			case 1:
				a.headersTab()
			case 2:
				a.tagsTab()
			}
		}
	})
}

// overviewTab is the Overview of the object key. The details of the read, once
// in, take the place of what the listing says; each line follows its own.
func (a *app) overviewTab(key string, ent *ui.Memo[Entry]) {
	view := a.mg.head.s()
	pick := func(fn func(i *core.ObjectInfo) string) *ui.Memo[string] {
		return view.Select(func(v *headView) string {
			if v.phase != loadReady || v.d.key != key {
				return ""
			}
			return fn(&v.d.info)
		})
	}
	size := ui.NewMemo(func() int64 {
		if n := view.Select(func(v *headView) int64 { return v.d.info.Size }).Get(); a.headReadyIn(view, key) {
			return n
		}
		return ent.Get().Size
	})
	modified := ui.NewMemo(func() time.Time {
		if t := view.Select(func(v *headView) time.Time { return v.d.info.Modified }).Get(); a.headReadyIn(view, key) && !t.IsZero() {
			return t
		}
		return ent.Get().Modified
	})
	class := ui.NewMemo(func() string {
		if c := pick(func(i *core.ObjectInfo) string { return i.StorageClass }).Get(); c != "" {
			return c
		}
		return ent.Get().StorageClass
	})
	etag := ui.NewMemo(func() string {
		if e := pick(func(i *core.ObjectInfo) string { return i.ETag }).Get(); e != "" {
			return e
		}
		return ent.Get().ETag
	})
	ctype := pick(func(i *core.ObjectInfo) string { return i.ContentType })
	enc := pick(func(i *core.ObjectInfo) string {
		if i.SSE == "" {
			return ""
		}
		if i.KMSKeyID != "" {
			return i.SSE + " · " + i.KMSKeyID
		}
		return i.SSE
	})
	restore := pick(func(i *core.ObjectInfo) string { return i.Restore })
	lock := pick(func(i *core.ObjectInfo) string {
		if i.LockMode == "" {
			return ""
		}
		return i.LockMode + "\x00" + formatTime(i.RetainUntil)
	})
	hold := view.Select(func(v *headView) bool { return v.phase == loadReady && v.d.key == key && v.d.info.LegalHold })
	readOnly := pick(func(i *core.ObjectInfo) string { return i.ReadOnlyReason })
	versionID := pick(func(i *core.ObjectInfo) string {
		if i.VersionID == "null" {
			return ""
		}
		return i.VersionID
	})
	cdn := ui.NewMemo(func() string { a.scopeSig.Get(); a.accountsSig.Get(); return a.objectCDN(key) })
	notEmpty := func(m *ui.Memo[string]) func() bool { return func() bool { return m.Get() != "" } }
	ui.Column().Style(style.Gap(8)).Children(func() {
		kvRow(locales.CommonSize, func() string {
			n := size.Get()
			return locales.InspectorSizeBytes(humanBytes(n), groupInt(int(n)))
		}, false, kvCopy{})
		kvRow(locales.InspectorModified, func() string { return formatTime(modified.Get()) }, false, kvCopy{})
		kvRow(locales.InspectorStorageClass, func() string { return storageLabel(class.Get()) }, false, kvCopy{})
		ui.Show(notEmpty(ctype), func() { kvRow(locales.InspectorContentType, ctype.Get, false, kvCopy{}) })
		ui.Show(notEmpty(enc), func() { kvRow(locales.InspectorEncryption, enc.Get, false, kvCopy{}) })
		ui.Show(notEmpty(restore), func() {
			kvRow(locales.InspectorRestoreStatus, func() string { return restoreStatusText(restore.Get()) }, false, kvCopy{})
		})
		ui.Show(notEmpty(lock), func() {
			kvRow(locales.InspectorObjectLock, func() string {
				mode, until, _ := strings.Cut(lock.Get(), "\x00")
				return locales.InspectorLockUntil(mode, until)
			}, false, kvCopy{})
		})
		ui.Show(hold.Get, func() { kvRow(locales.InspectorLegalHold, locales.InspectorLegalHoldOn, false, kvCopy{}) })
		ui.Show(notEmpty(readOnly), func() { kvRow(locales.InspectorReadOnly, readOnly.Get, false, kvCopy{}) })
		kvRow(locales.InspectorEtag, etag.Get, true, kvCopy{})
		ui.Show(notEmpty(versionID), func() {
			kvRow(locales.InspectorVersionId, versionID.Get, true, kvCopy{locales.InspectorCopyVersionId, locales.InspectorCopiedVersionId})
		})
		kvRow(locales.CommonKey, str(key), true, kvCopy{locales.InspectorCopyKey, locales.InspectorCopiedKey})
		kvRow(locales.InspectorUri, func() string { a.scopeSig.Get(); return a.objectURI(key) }, true, kvCopy{locales.InspectorCopyUri, locales.InspectorCopiedUri})
		kvRow(locales.InspectorUrl, func() string { a.scopeSig.Get(); return a.objectURL(key) }, true, kvCopy{locales.InspectorCopyUrl, locales.InspectorCopiedUrl})
		ui.Show(notEmpty(cdn), func() {
			kvLong(locales.InspectorCdnUrl, cdn.Get, func() {
				copyButton(kvCopy{locales.InspectorCopyCdnUrl, locales.InspectorCopiedCdnUrl}, cdn.Get)
				boundIconButton("external-link", locales.InspectorOpenCdnUrl).OnClick(func() {
					a.openExternal(ui.Untrack(cdn.Get))
				})
			})
		})
	})
}

// headReadyIn reports, tracked, whether the details of key are in view.
func (a *app) headReadyIn(view *ui.Store[headView], key string) bool {
	return view.Select(func(v *headView) bool { return v.phase == loadReady && v.d.key == key }).Get()
}

// inspectorLabel is a property label: 12px, weight 500, TextMuted (not
// TextSubtle, so that it is not taken for a placeholder).
func inspectorLabel[V ui.StringValue](v V) ui.Element {
	return ui.Text(v).Style(style.FontSize(sizeSecondary), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
}

// kvRow is one label/value line. Long identifiers (monospace) take a line
// of their own with a copy button at the top right. Label and value are
// strings or bindings.
func kvRow[L, V ui.StringValue](label L, value V, monospace bool, cp kvCopy) {
	if monospace {
		kvLong(label, value, func() {
			if cp.label != nil {
				copyButton(cp, func() string { return readStringValue(value) })
			}
		})
		return
	}
	ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
		inspectorLabel(label).Style(style.Width(96), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0)).Selectable()
	})
}

// kvLong is a long value on a line of its own: the label above it with the
// actions (icon buttons) at the right, the value below in 12px monospace.
func kvLong[L, V ui.StringValue](label L, value V, actions func()) {
	ui.Column().Style(style.Gap(2)).Children(func() {
		ui.Row().Style(style.Height(24), style.Gap(2), style.Align(style.Center)).Children(func() {
			inspectorLabel(label).Style(style.Grow(1))
			actions()
		})
		mono(ui.Text(value).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text)).Selectable())
	})
}

// kvCopy says what a copy button is called and what the toast says after it
// copied (bindings: they follow the language). The zero kvCopy has no button.
type kvCopy struct{ label, done func() string }

// copyFieldOf is the generic copy button of a value called name.
func copyFieldOf(name func() string) kvCopy {
	return kvCopy{
		func() string { return locales.InspectorCopyField(name()) },
		func() string { return locales.InspectorCopiedField(name()) },
	}
}

// copyButton is a small icon button that copies value and toasts.
func copyButton(cp kvCopy, value func() string) {
	c := ui.Current()
	boundIconButton("copy", cp.label).OnClick(func() {
		c.WriteClipboard(ui.Untrack(value))
		c.Toast(cp.done())
	})
}

// kvTable renders read-only label/value rows: no grid, 8px between rows.
// Values flagged mono (or long ones) take their own line.
func kvTable(rows ...kvEntry) {
	if len(rows) == 0 {
		mutedText(locales.CommonNone)
		return
	}
	ui.Column().Style(style.Gap(8)).Children(func() { kvLines(rows...) })
}

// kvLines is the rows of kvTable, without the column around them.
func kvLines(rows ...kvEntry) {
	for _, kv := range rows {
		kv := kv
		ui.Column().Children(func() {
			long := func(isLong bool) {
				if isLong {
					cp := copyFieldOf(kv.label)
					if kv.cp.label != nil {
						cp = kv.cp
					}
					kvRow(kv.label, kv.value, true, cp)
					return
				}
				ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
					inspectorLabel(kv.label).Style(style.Width(96), style.NoShrink(true))
					ui.Text(kv.value).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0)).Selectable()
				})
			}
			if kv.mono {
				long(true)
				return
			}
			ui.DynamicOn(func() bool { return len(kv.value()) > 28 }, long)
		})
	}
}

// sumLabel names a sum of sizes. S3 keeps no size for a folder, so with
// folders among the items the sum covers the objects alone, and says so.
func sumLabel(folders int) string {
	if folders > 0 {
		return locales.InspectorObjectsSize()
	}
	return locales.InspectorTotalSize()
}
