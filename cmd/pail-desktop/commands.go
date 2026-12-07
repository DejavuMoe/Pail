package main

import (
	"runtime"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// chord is a keyboard shortcut and how it is written in tooltips and menus.
type chord struct {
	Mods ui.Modifiers
	Key  ui.Key
	Name string // "Ctrl+U", "F5"
}

func (c chord) String() string {
	if runtime.GOOS == "darwin" {
		return strings.NewReplacer("Ctrl+", "⌘", "Alt+", "⌥", "Shift+", "⇧").Replace(c.Name)
	}
	return c.Name
}

// command is one row of the single command table. The toolbar, the context
// menu, the native menu bar and the keyboard shortcuts all read it.
type command struct {
	ID    string
	Label func(m locales.Messages) string
	Icon  string
	// Group names the heading the command has in the command palette and in
	// the keyboard shortcuts list (group* below); Aliases are extra search words
	// (the palette searches them in every language, and the English label too).
	Group   string
	Aliases func(m locales.Messages) string
	// Chords are the in-window shortcuts; the first one is shown.
	Chords []chord
	// Accel is the native menu accelerator, left empty for keys a text field
	// needs (Backspace, Delete, Ctrl+A, Ctrl+C...), which the window handles
	// itself only while no text field has the focus.
	Accel   string
	Enabled func(a *app) bool
	// Visible hides the command from the context menu while false; nil is
	// always visible.
	Visible func(a *app) bool
	Run     func(a *app)
	// Danger marks a command that destroys data: its menu row is Danger red.
	Danger bool
}

func (cmd *command) hint() string {
	if len(cmd.Chords) == 0 {
		return ""
	}
	return cmd.Chords[0].String()
}

// text is the label in the language the app shows now; english is the English
// one, which the palette also searches.
func (cmd *command) text() string    { return cmd.Label(locales.In(i18n.Locale())) }
func (cmd *command) english() string { return cmd.Label(locales.In("en")) }

// groupName is the localized heading of a command group.
func groupName(m locales.Messages, g string) string {
	switch g {
	case groupTransfer:
		return m.CmdGroupTransfer()
	case groupObject:
		return m.CmdGroupObject()
	case groupNavigate:
		return m.CmdGroupNavigate()
	case groupView:
		return m.CmdGroupView()
	case groupBucket:
		return m.CmdGroupBucket()
	case groupTools:
		return m.CmdGroupTools()
	case groupBuckets:
		return m.CmdGroupBuckets()
	case groupApp:
		return m.CmdGroupApp()
	}
	return g
}

// tooltip is the label plus shortcut.
func (cmd *command) tooltip() string {
	s := strings.TrimSuffix(cmd.text(), "…")
	if h := cmd.hint(); h != "" {
		return s + " (" + h + ")"
	}
	return s
}

func (a *app) browsing() bool { return a.tool == "" && a.scope.Bucket != "" }

func (a *app) cmd(id string) *command {
	if i, ok := a.commandIndex[id]; ok {
		return &a.commands[i]
	}
	return nil
}

func (a *app) enabled(cmd *command) bool {
	if cmd == nil {
		return false
	}
	return cmd.Enabled == nil || cmd.Enabled(a)
}

// cmdState is which commands can run now and which show, a bit each by their
// place in the command table: one comparable value, so that what reads it
// wakes only when one of the answers changed.
type cmdState struct{ on, shown [2]uint64 }

// maxCommands is how many commands cmdState has room for.
const maxCommands = 128

func cmdBit(bits [2]uint64, i int) bool { return bits[i>>6]&(1<<(i&63)) != 0 }

// commandState works out which commands can run and show. The predicates of
// the table read the plain twins, as a handler asks them while it runs;
// cmdInputs subscribes the memo over this to what they read.
func (a *app) commandState() cmdState {
	a.cmdInputs()
	var st cmdState
	for i := range a.commands {
		c := &a.commands[i]
		if a.enabled(c) {
			st.on[i>>6] |= 1 << (i & 63)
		}
		if c.Visible == nil || c.Visible(a) {
			st.shown[i>>6] |= 1 << (i & 63)
		}
	}
	return st
}

// cmdInputs reads, tracked, every source the predicates of the command table
// depend on. The folder sizes are read by sizeInFlight itself. The revisions
// stand for state other tracks own and announce through notifyListing,
// notifyNav, notifyDlg and notifyTool (the clipboard, the deleted view, the
// vault, CDN settings) until those become stores of their own (Wave 3).
func (a *app) cmdInputs() {
	a.toolSig.Get()
	a.scopeSig.Get()
	a.accountIDSig.Get()
	a.accountsSig.Get()
	a.bucketsSig.Get()
	a.rowsSig.Get()
	a.deletedModeSig.Get()
	a.flatSig.Get()
	a.selSet.Len()
	a.navRev.Get()
	a.listingRev.Get()
	a.dlgRev.Get()
	a.toolRev.Get()
}

// watchCommands makes the command state, which lasts as long as the app, and
// the effect that mirrors it into the native menu: the menu bar stays right
// while the window is hidden in the tray too, since the tray's turns write the
// same signals.
func (a *app) watchCommands() {
	if len(a.commands) > maxCommands {
		panic("commands: more than cmdState holds")
	}
	// "Lock vault" and "Unlock vault" follow the lock state of the vault store.
	lock := a.vu.st().Select(func(vs *vaultState) vaultLock {
		return vaultLock{vs.backend, vs.state.Unlocked}
	})
	a.cmdMemo = ui.NewMemo(func() cmdState { lock.Get(); return a.commandState() })
	ui.Effect(func() { a.syncMenu(a.cmdMemo.Get()) })
}

// cmdOn and cmdShown are whether a command can run and whether it shows, for
// a view: tracked, waking when that answer changes.
func (a *app) cmdOn(cmd *command) bool {
	i, ok := a.commandIndex[cmd.ID]
	return ok && cmdBit(a.cmdMemo.Get().on, i)
}

func (a *app) cmdShown(cmd *command) bool {
	i, ok := a.commandIndex[cmd.ID]
	return ok && cmdBit(a.cmdMemo.Get().shown, i)
}

// run executes a command by id. from names the source ("menu", "key",
// "toolbar", "context"): a native menu accelerator and an in-window shortcut
// can both see one key press, so the same command from two different
// sources within 120ms counts once.
func (a *app) run(id, from string) {
	cmd := a.cmd(id)
	if !a.enabled(cmd) {
		return
	}
	now := time.Now().UnixMilli()
	if a.lastCmd == id && a.lastCmdFrom != from && now-a.lastCmdAt < 120 {
		return
	}
	a.lastCmd, a.lastCmdFrom, a.lastCmdAt = id, from, now
	cmd.Run(a)
}

var (
	chUpload    = chord{ui.Cmd, ui.KeyU, "Ctrl+U"}
	chUploadDir = chord{ui.Cmd | ui.Shift, ui.KeyU, "Ctrl+Shift+U"}
	chDownload  = chord{ui.Cmd, ui.KeyD, "Ctrl+D"}
	chNewFolder = chord{ui.Cmd | ui.Shift, ui.KeyN, "Ctrl+Shift+N"}
	chPalette   = chord{ui.Cmd, ui.KeyK, "Ctrl+K"}
	chPaletteP  = chord{ui.Cmd | ui.Shift, ui.KeyP, "Ctrl+Shift+P"}
)

// The command groups, in the order of the palette's unfiltered list: tasks,
// not menus.
const (
	groupTransfer = "transfer"
	groupObject   = "object"
	groupNavigate = "navigate"
	groupView     = "view"
	groupBucket   = "bucket"
	groupTools    = "tools"
	groupApp      = "app"
	groupBuckets  = "buckets" // the palette's jump to each bucket
)

var paletteGroups = []string{groupTransfer, groupObject, groupNavigate, groupView, groupBucket, groupTools, groupApp, groupBuckets}

// commandGroups and commandAliases give the table's commands their palette
// heading and search words, by id, so the table rows stay short.
var commandGroups = map[string]string{
	"upload.files": groupTransfer, "upload.folder": groupTransfer, "download": groupTransfer,
	"newfolder": groupObject, "open": groupObject, "copy": groupObject, "cut": groupObject, "paste": groupObject, "rename": groupObject,
	"delete": groupObject, "restore": groupObject, "restoreall": groupObject, "selectall": groupObject, "copykey": groupObject,
	"copyuri": groupObject, "copyurl": groupObject, "copycdn": groupObject, "opencdn": groupObject, "copysigned": groupObject,
	"storageclass": groupObject, "encryption": groupObject, "restorearchive": groupObject, "invalidate": groupObject, "foldersize": groupObject, "foldersizes": groupObject,
	"up": groupNavigate, "refresh": groupNavigate, "search": groupNavigate,
	"inspector": groupView, "transfers": groupView, "theme.system": groupView, "theme.light": groupView, "theme.dark": groupView,
	"lang.system": groupView, "lang.en": groupView, "lang.zh-Hans": groupView,
	"newbucket": groupBucket, "bucketsettings": groupBucket,
	"palette": groupApp, "shortcuts": groupApp, "docs": groupApp, "about": groupApp, "quit": groupApp,
	"vault.lock": groupApp, "vault.unlock": groupApp,
}

var commandAliases = map[string]func(locales.Messages) string{
	"upload.files": locales.Messages.AliasUploadFiles, "upload.folder": locales.Messages.AliasUploadFolder, "download": locales.Messages.AliasDownload,
	"newfolder": locales.Messages.AliasNewFolder, "delete": locales.Messages.AliasDelete, "rename": locales.Messages.AliasRename,
	"refresh": locales.Messages.AliasRefresh, "up": locales.Messages.AliasUp, "inspector": locales.Messages.AliasInspector,
	"transfers": locales.Messages.AliasTransfers, "search": locales.Messages.AliasSearch, "newbucket": locales.Messages.AliasNewBucket,
	"bucketsettings": locales.Messages.AliasBucketSettings, "copysigned": locales.Messages.AliasCopySigned, "copyurl": locales.Messages.AliasCopyUrl,
	"copykey": locales.Messages.AliasCopyKey, "storageclass": locales.Messages.AliasStorageClass, "encryption": locales.Messages.AliasEncryption,
	"restorearchive": locales.Messages.AliasRestoreArchive,
	"vault.lock":     locales.Messages.AliasVault, "vault.unlock": locales.Messages.AliasVault,
	"tool.sync": locales.Messages.AliasToolSync, "tool.cloudfront": locales.Messages.AliasToolCloudfront, "tool.rules": locales.Messages.AliasToolRules,
	"tool.mime": locales.Messages.AliasToolMime, "tool.multipart": locales.Messages.AliasToolMultipart, "tool.settings": locales.Messages.AliasToolSettings,
	"palette": locales.Messages.AliasPalette, "shortcuts": locales.Messages.AliasShortcuts, "docs": locales.Messages.AliasDocs,
	"about": locales.Messages.AliasAbout, "quit": locales.Messages.AliasQuit,
	"theme.system": locales.Messages.AliasTheme, "theme.light": locales.Messages.AliasTheme, "theme.dark": locales.Messages.AliasTheme,
	"lang.system": locales.Messages.AliasLanguage, "lang.en": locales.Messages.AliasLanguage, "lang.zh-Hans": locales.Messages.AliasLanguage,
	"open": locales.Messages.AliasOpen, "copy": locales.Messages.AliasCopy, "paste": locales.Messages.AliasPaste, "cut": locales.Messages.AliasCut,
	"selectall": locales.Messages.AliasSelectAll, "foldersize": locales.Messages.AliasFolderSize, "foldersizes": locales.Messages.AliasFolderSize,
}

// themeName is a theme mode's name.
func themeName(m locales.Messages, mode string) string {
	switch mode {
	case "light":
		return m.ModeLight()
	case "dark":
		return m.ModeDark()
	}
	return m.ModeSystem()
}

// awsBrowsing is true while browsing a bucket of an AWS account, the only
// accounts CloudFront belongs to.
func awsBrowsing(a *app) bool { return a.browsing() && a.cfAvailable() }

func deletedOn(a *app) bool    { return a.browsing() && a.mg.del.on }
func liveBrowsing(a *app) bool { return a.browsing() && !a.mg.del.on }
func oneSelected(a *app) bool {
	_, one := a.soleSelected()
	return a.browsing() && one
}

// oneObject is a single selected object (not a folder).
func oneObject(a *app) bool {
	k, one := a.soleSelected()
	return a.browsing() && one && !strings.HasSuffix(k, "/")
}

func commandTable() []command {
	toolCmd := func(id string, label func(locales.Messages) string, icon string) command {
		return command{ID: "tool." + id, Label: label, Icon: icon, Run: func(a *app) { a.openTool(id) }}
	}
	themeCmd := func(mode, icon string) command {
		return command{ID: "theme." + mode, Icon: icon, Run: func(a *app) { a.setTheme(mode) },
			Label: func(m locales.Messages) string { return m.CmdTheme(themeName(m, mode)) }}
	}
	langCmd := func(tag string) command {
		id := "lang." + tag
		if tag == "" {
			id = "lang.system"
		}
		return command{ID: id, Icon: "globe", Run: func(a *app) { a.setLanguage(tag) },
			Label: func(m locales.Messages) string {
				if tag == "" {
					return m.CmdLanguage(m.LanguageFollowSystem())
				}
				return m.CmdLanguage(i18n.Autonym(tag))
			}}
	}
	cmds := []command{
		{ID: "upload.files", Label: locales.Messages.CmdUploadFiles, Icon: "upload", Chords: []chord{chUpload}, Accel: "CmdOrCtrl+U",
			Enabled: (*app).browsing, Run: func(a *app) { a.startUpload(false) }},
		{ID: "upload.folder", Label: locales.Messages.CmdUploadFolder, Icon: "folder-up", Chords: []chord{chUploadDir}, Accel: "CmdOrCtrl+Shift+U",
			Enabled: (*app).browsing, Run: func(a *app) { a.startUpload(true) }},
		{ID: "download", Label: locales.Messages.CmdDownload, Icon: "download", Chords: []chord{chDownload}, Accel: "CmdOrCtrl+D",
			Enabled: liveSelection, Run: func(a *app) { a.startDownload() }},
		{ID: "newfolder", Label: locales.Messages.CmdNewFolder, Icon: "folder-plus", Chords: []chord{chNewFolder}, Accel: "CmdOrCtrl+Shift+N",
			Enabled: (*app).browsing, Run: func(a *app) { a.openNewFolder() }},
		{ID: "open", Label: locales.Messages.CmdOpen, Icon: "folder-open",
			Enabled: func(a *app) bool {
				k, one := a.soleSelected()
				return a.browsing() && one && strings.HasSuffix(k, "/")
			},
			Run: func(a *app) { a.openPrefix(a.selectedKeys()[0]) }},
		{ID: "copy", Label: locales.Messages.CmdCopy, Icon: "copy", Chords: []chord{{ui.Cmd, ui.KeyC, "Ctrl+C"}},
			Enabled: liveSelection, Run: func(a *app) { a.copySelection(false) }},
		{ID: "cut", Label: locales.Messages.CmdCut, Icon: "scissors", Chords: []chord{{ui.Cmd, ui.KeyX, "Ctrl+X"}},
			Enabled: liveSelection, Run: func(a *app) { a.copySelection(true) }},
		{ID: "paste", Label: locales.Messages.CmdPaste, Icon: "clipboard-paste", Chords: []chord{{ui.Cmd, ui.KeyV, "Ctrl+V"}},
			Enabled: canPaste, Run: func(a *app) { a.paste() }},
		{ID: "rename", Label: locales.Messages.CmdRename, Icon: "square-pen", Chords: []chord{{0, ui.KeyF2, "F2"}}, Accel: "F2",
			Enabled: canRename, Run: func(a *app) { a.startRename() }},
		{ID: "delete", Label: locales.Messages.CmdDelete, Icon: "trash-2", Chords: []chord{{0, ui.KeyDelete, "Del"}},
			Enabled: liveSelection, Run: func(a *app) { a.askDelete() }, Danger: true},
		{ID: "restore", Label: locales.Messages.CmdRestore, Icon: "undo-2", Visible: deletedOn,
			Enabled: func(a *app) bool { return deletedOn(a) && a.selectedCount() > 0 }, Run: func(a *app) { a.restoreSelected() }},
		{ID: "restoreall", Label: locales.Messages.CmdRestoreAll, Icon: "undo-2", Visible: deletedOn,
			Enabled: func(a *app) bool { return deletedOn(a) && len(a.rows) > 0 }, Run: func(a *app) { a.restoreAll() }},
		{ID: "refresh", Label: locales.Messages.CmdRefresh, Icon: "refresh-cw", Chords: []chord{{0, ui.KeyF5, "F5"}, {ui.Cmd, ui.KeyR, "Ctrl+R"}}, Accel: "F5",
			Enabled: (*app).browsing, Run: func(a *app) { a.reload() }},
		{ID: "foldersize", Label: locales.Messages.CmdFolderSize, Icon: "calculator", Visible: liveBrowsing, Enabled: canSizeSelection,
			Run: func(a *app) { a.sizeFolders(a.selectedFolders()) }},
		{ID: "foldersizes", Label: locales.Messages.CmdFolderSizes, Icon: "calculator", Enabled: canSizeShown,
			Run: func(a *app) { a.sizeFolders(a.shownFolders()) }},
		{ID: "selectall", Label: locales.Messages.CmdSelectAll, Icon: "check-check", Chords: []chord{{ui.Cmd, ui.KeyA, "Ctrl+A"}},
			Enabled: func(a *app) bool { return a.browsing() && len(a.rows) > 0 }, Run: func(a *app) { a.selectAll() }},
		// Esc clears the choice too, but only from the table (table).
		{ID: "selectnone", Label: locales.Messages.CmdSelectNone, Icon: "x",
			Enabled: func(a *app) bool { return a.browsing() && a.selectedCount() > 0 }, Run: func(a *app) { a.clearSelection() }},
		{ID: "up", Label: locales.Messages.CmdUp, Icon: "arrow-up", Chords: []chord{{0, ui.KeyBackspace, "Backspace"}, {ui.Alt, ui.KeyUp, "Alt+Up"}},
			Enabled: func(a *app) bool { return a.browsing() && a.canGoUp() }, Run: func(a *app) { a.up() }},
		{ID: "copykey", Label: locales.Messages.CmdCopyKey, Icon: "key-round", Enabled: oneSelected,
			Run: func(a *app) { a.copyText(a.selectedKeys()[0]); a.toast(locales.CmdKeyCopied()) }},
		{ID: "copyuri", Label: locales.Messages.CmdCopyUri, Icon: "link", Enabled: oneSelected,
			Run: func(a *app) { a.copyText(a.objectURI(a.selectedKeys()[0])); a.toast(locales.CmdUriCopied()) }},
		{ID: "copyurl", Label: locales.Messages.CmdCopyUrl, Icon: "link", Enabled: oneObject,
			Run: func(a *app) { a.copyText(a.objectURL(a.selectedKeys()[0])); a.toast(locales.CmdUrlCopied()) }},
		{ID: "copycdn", Label: locales.Messages.CmdCopyCdn, Icon: "globe", Visible: bucketHasCDN, Enabled: hasCDNSelection,
			Run: func(a *app) { a.copyCDN() }},
		{ID: "opencdn", Label: locales.Messages.CmdOpenCdn, Icon: "external-link", Visible: bucketHasCDN, Enabled: oneCDNObject,
			Run: func(a *app) { a.openCDN() }},
		{ID: "copysigned", Label: locales.Messages.CmdCopySigned, Icon: "link", Enabled: hasObjectSelection,
			Run: func(a *app) { a.openSigned(a.signedObjects(), "") }},
		{ID: "storageclass", Label: locales.Messages.CmdStorageClass, Icon: "layers", Visible: liveBrowsing, Enabled: liveSelection,
			Run: func(a *app) { a.openRewriteSelection(false) }},
		{ID: "encryption", Label: locales.Messages.CmdEncryption, Icon: "file-lock", Visible: liveBrowsing, Enabled: liveSelection,
			Run: func(a *app) { a.openRewriteSelection(true) }},
		{ID: "restorearchive", Label: locales.Messages.CmdRestoreArchive, Icon: "history", Visible: liveBrowsing, Enabled: liveSelection,
			Run: func(a *app) { a.openArchiveRestore() }},
		{ID: "invalidate", Label: locales.Messages.CmdInvalidate, Icon: "cloud", Visible: awsBrowsing, Enabled: liveSelection,
			Run: func(a *app) { a.openInvalidation(invalidationPaths(a.selectedKeys())) }},
		{ID: "inspector", Label: locales.Messages.CmdInspector, Icon: "panel-right", Chords: []chord{{ui.Cmd, ui.KeyI, "Ctrl+I"}}, Accel: "CmdOrCtrl+I",
			Run: func(a *app) { a.toggleInspector() }},
		{ID: "transfers", Label: locales.Messages.CmdTransfers, Icon: "panel-bottom", Chords: []chord{{ui.Cmd, ui.KeyJ, "Ctrl+J"}}, Accel: "CmdOrCtrl+J",
			Run: func(a *app) { a.toggleTransfers() }},
		{ID: "search", Label: locales.Messages.CmdSearch, Icon: "search", Chords: []chord{{ui.Cmd, ui.KeyF, "Ctrl+F"}}, Accel: "CmdOrCtrl+F",
			Enabled: (*app).browsing, Run: (*app).openFilter},
		{ID: "newbucket", Label: locales.Messages.CmdNewBucket, Icon: "plus", Enabled: (*app).hasAccount, Run: func(a *app) { a.openNewBucket() }},
		{ID: "bucketsettings", Label: locales.Messages.CmdBucketSettings, Icon: "sliders-horizontal", Enabled: (*app).browsing,
			Run: func(a *app) { a.openBucketSettings(a.scope.Bucket) }},
		{ID: "vault.lock", Label: locales.Messages.CmdVaultLock, Icon: "lock", Visible: (*app).vaultMode,
			Enabled: func(a *app) bool { return a.vaultMode() && a.vu.state.Unlocked }, Run: (*app).lockVault},
		{ID: "vault.unlock", Label: locales.Messages.CmdVaultUnlock, Icon: "lock-open", Visible: (*app).vaultMode,
			Enabled: (*app).vaultLocked, Run: func(a *app) { a.askUnlock("menu", nil) }},
		toolCmd("sync", locales.Messages.CmdToolSync, "refresh-ccw"),
		toolCmd("cloudfront", locales.Messages.CmdToolCloudfront, "cloud"),
		toolCmd("rules", locales.Messages.CmdToolRules, "list-filter"),
		toolCmd("mime", locales.Messages.CmdToolMime, "file-type"),
		toolCmd("multipart", locales.Messages.CmdToolMultipart, "layers"),
		toolCmd("settings", locales.Messages.CmdToolSettings, "settings"),
		{ID: "palette", Label: locales.Messages.CmdPalette, Icon: "command", Chords: []chord{chPalette, chPaletteP}, Accel: "CmdOrCtrl+K",
			Run: func(a *app) { a.openPalette() }},
		themeCmd("system", "monitor"),
		themeCmd("light", "sun"),
		themeCmd("dark", "moon"),
		langCmd(""),
		langCmd("en"),
		langCmd("zh-Hans"),
		{ID: "shortcuts", Label: locales.Messages.CmdShortcuts, Icon: "keyboard", Run: func(a *app) { a.setKeysOpen(true) }},
		{ID: "docs", Label: locales.Messages.CmdDocs, Icon: "book-open", Run: func(a *app) { a.openExternal(docsURL) }},
		{ID: "about", Label: locales.Messages.CmdAbout, Icon: "info", Run: func(a *app) { a.setAboutOpen(true) }},
		{ID: "quit", Label: locales.Messages.CmdQuit, Icon: "power", Run: func(a *app) { a.quit() }},
	}
	for i := range cmds {
		c := &cmds[i]
		if g, ok := commandGroups[c.ID]; ok {
			c.Group = g
		} else if strings.HasPrefix(c.ID, "tool.") {
			c.Group = groupTools
		}
		c.Aliases = commandAliases[c.ID]
	}
	return cmds
}

// menuGroup is one group of the object table's context menu. A group with a
// label folds its commands into a submenu of that name; a blank group is for
// the folder itself and shows only when no row is chosen (a right click on the
// space under the rows).
type menuGroup struct {
	ids   []string
	label func() string
	icon  string
	blank bool
}

// contextLayout is the order of the context menu: what the chosen rows are
// (open, download), what to do with them (edit, change, links), then the
// folder's own commands, then Delete apart at the end.
var contextLayout = []menuGroup{
	{ids: []string{"open", "download", "foldersize"}},
	{ids: []string{"copy", "cut", "paste", "rename"}},
	{ids: []string{"restore", "restoreall"}},
	{ids: []string{"storageclass", "encryption", "restorearchive"}},
	{ids: []string{"copykey", "copyuri", "copyurl", "copycdn", "copysigned"}, label: locales.MenuCopyLink, icon: "link"},
	{ids: []string{"opencdn", "invalidate"}},
	{ids: []string{"upload.files", "newfolder", "refresh", "selectall"}, blank: true},
	{ids: []string{"delete"}},
}

// buildMenu fills the object table's context menu from the command table. It
// lists what can be done now and leaves out the rest: a command that does not
// apply to the rows chosen is not shown greyed (the toolbar and the palette
// still list it), so the menu stays short and every row in it works.
func (a *app) buildMenu(m *menuBuilder) {
	// A right click on a row outside the selection selects it first, as file
	// managers do (hoverKey is the row under the pointer, "" over blank space).
	// From the keyboard the menu is for the selection as it is.
	if !m.keyboard && a.hoverKey != "" && !a.selSet.PeekHas(a.hoverKey) {
		a.setSingle(a.hoverKey)
	}
	chosen := a.selectedCount() > 0
	shown := 0
	for _, g := range contextLayout {
		if g.blank && chosen {
			continue
		}
		var ids []string
		for _, id := range g.ids {
			if cmd := a.cmd(id); (cmd.Visible == nil || cmd.Visible(a)) && a.enabled(cmd) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		if shown > 0 {
			m.Separator()
		}
		shown++
		if g.label != nil && len(ids) > 1 {
			m.Submenu(g.label(), func(sm *menuBuilder) {
				for _, id := range ids {
					sm.Command(a, id, "context")
				}
			}).Icon(g.icon)
			continue
		}
		for _, id := range ids {
			m.Command(a, id, "context")
		}
	}
}

// cursorCorner is where Shift+F10 opens the table's context menu: below the
// name of the row the keyboard is on.
func (a *app) cursorCorner() (x, y float32, ok bool) {
	if a.cursor < 0 || a.cursor >= len(a.rows) {
		return 0, 0, false
	}
	r, ok := a.rowRects[a.rows[a.cursor].Key]
	if !ok || r.W <= 0 {
		return 0, 0, false
	}
	return r.X, r.Y + r.H, true
}

// bindShortcuts registers the in-window shortcuts of the command table. Keys
// that a text field uses are ignored while one has the focus; modal dialogs
// hold the keyboard themselves.
func (a *app) bindShortcuts() {
	for i := range a.commands {
		cmd := &a.commands[i]
		id := cmd.ID
		for _, ch := range cmd.Chords {
			chord := ch
			ui.Shortcut(chord.Mods, chord.Key, func() {
				if a.modalOpen() || a.popup.open || a.popupOpenSig.Peek() {
					return
				}
				typing := a.searchEl.Focused() || a.filterEl.Focused() || a.mgTyping()
				if typing && (chord.Mods == 0 || chord.Key == ui.KeyA || chord.Key == ui.KeyC || chord.Key == ui.KeyV || chord.Key == ui.KeyX) {
					return
				}
				a.run(id, "key")
			})
		}
	}
}

func (a *app) selectAll() {
	keys := make([]string, len(a.rows))
	for i, e := range a.rows {
		keys[i] = e.Key
	}
	a.selSet.Replace(keys...)
	a.cursor = len(a.rows) - 1
}

// clearSelection chooses no row.
func (a *app) clearSelection() {
	a.selSet.Clear()
	a.cursor = -1
}

func (a *app) openTool(id string) {
	prev := a.tool
	if id == "settings" && prev != "settings" {
		a.sf = settingsForm{}
		a.vu.lastReset = nil
		a.refreshVault(nil)
	}
	a.setNavSel("t:" + id)
	a.setTool(id)
	bumpRev(a.toolRev)
}

func (a *app) closeTool() {
	sel := ""
	if a.scope.Bucket != "" {
		sel = "b:" + a.scope.Bucket
	}
	a.setNavSel(sel)
	a.setTool("")
	bumpRev(a.toolRev)
}

// vaultLock is the part of the vault store the command table depends on.
type vaultLock struct {
	backend  string
	unlocked bool
}
