package main

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// loadPhase is how far a background read has got.
type loadPhase uint8

const (
	loadNone loadPhase = iota
	loadBusy
	loadReady
	loadFailed
)

// options are the command-line settings.
type options struct {
	theme         string // system | light | dark; "" takes the saved setting
	width, height int
	tool          string
	demo          bool
	// still turns every animation off (c.DisableAnimations): the tests of
	// layout and behaviour run so, since the tester's clock does not move and
	// a frame of an entrance would be what they saw. The tests of the motion
	// itself (motion_test.go) run with it off.
	still bool
}

// toastReq is a toast waiting for the window to mount: toasts are shown through
// the window's Context, and messages can arrive before the first view mounts.
type toastReq struct {
	msg, action string
	fn          func()
}

// ---- reactive signal helpers ------------------------------------------------------------

// sigOf creates a new comparable signal initialized to v.
func sigOf[T comparable](v T) *ui.Signal[T] { return ui.NewSignal(v) }

// setSig initializes *dst with v if nil, otherwise sets *dst to v.
func setSig[T comparable](dst **ui.Signal[T], v T) *ui.Signal[T] {
	if *dst == nil {
		*dst = ui.NewSignal(v)
	} else {
		(*dst).Set(v)
	}
	return *dst
}

// ensureSig initializes *dst with v if nil, otherwise leaves it unchanged.
func ensureSig[T comparable](dst **ui.Signal[T], v T) *ui.Signal[T] {
	if *dst == nil {
		*dst = ui.NewSignal(v)
	}
	return *dst
}

// sameSlice is the equality of a signal holding an immutable snapshot: the same
// backing array and length. A snapshot is replaced, never edited in place, so a
// new one wakes the readers and setting the same one again wakes nothing.
func sameSlice[E any](a, b []E) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// revSig creates a revision counter signal; each bump is a new value, so it
// wakes its readers every time.
func revSig() *ui.Signal[uint64] { return ui.NewSignal(uint64(0)) }

// sameEntries is the equality of rowsSig: the same rows in the same order,
// field for field, so that a listing that came back as it was wakes nothing.
func sameEntries(x, y []Entry) bool {
	if len(x) != len(y) {
		return false
	}
	if len(x) == 0 || &x[0] == &y[0] {
		return true
	}
	for i := range x {
		p, q := &x[i], &y[i]
		if p.Key != q.Key || p.Name != q.Name || p.Folder != q.Folder || p.Size != q.Size ||
			p.StorageClass != q.StorageClass || p.ETag != q.ETag || !p.Modified.Equal(q.Modified) {
			return false
		}
	}
	return true
}

// sameBuckets is the equality of bucketsSig: the same buckets, field for field.
func sameBuckets(x, y []Bucket) bool {
	return slices.EqualFunc(x, y, func(p, q Bucket) bool {
		return p.Name == q.Name && p.Region == q.Region && p.Prefix == q.Prefix && p.Created.Equal(q.Created)
	})
}

// sameAccounts is the equality of accountsSig: the same accounts, every
// setting compared (there are few of them, and an account holds slices).
func sameAccounts(x, y []Account) bool {
	return len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0] || reflect.DeepEqual(x, y))
}

// bumpRev increments a revision signal if non-nil.
func bumpRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func tableLayoutFromSettings(l core.TableColumnLayout) ui.TableLayout {
	if l.IsZero() {
		return ui.TableLayout{}
	}
	return ui.TableLayout{
		Order:  slices.Clone(l.Order),
		Widths: maps.Clone(l.Widths),
	}
}

func tableLayoutToSettings(l ui.TableLayout) core.TableColumnLayout {
	var out core.TableColumnLayout
	if len(l.Order) > 0 {
		out.Order = slices.Clone(l.Order)
	}
	if len(l.Widths) > 0 {
		out.Widths = maps.Clone(l.Widths)
	}
	return out
}

// app is the whole UI state. Everything here is read and written on the UI
// thread only; goroutines hand results back through post, and every result
// carries the generation it was requested under so that a stale answer (the
// user moved on) is dropped.
//
// The state is grouped by what it is about, in embedded structs whose fields
// read as the app's own (a.rows, a.selSet): the hooks into the system, where
// the user is, the listing, the choice in it, the panes, the object details,
// the tasks and the commands. The dialogs and tools keep a struct each below.
type app struct {
	opts options
	svc  *core.Service
	ctx  context.Context
	stop context.CancelFunc

	appPlatform
	appNav
	appListing
	appOpsLog
	appSelection
	appPanes
	appDetails
	appTasks
	appCommands

	// lang is the language choice ("" follows the system); localeSet shows it
	// and langSave keeps it (i18n.go).
	lang string
	// collapseTools folds the sidebar's TOOLS group to its header (sidebar.go);
	// it is kept in settings.json (collapseTools).
	collapseTools    bool
	collapseToolsSig *ui.Signal[bool]

	// Scoped revision signals notify reactive views on domain mutations.
	navRev     *ui.Signal[uint64]
	listingRev *ui.Signal[uint64]
	// sizeRev and tasksRev are read by inspector.go and mgmt.go; nothing bumps
	// them any more (the sizes and the tasks are stores). Wave 3 deletes them.
	sizeRev  *ui.Signal[uint64]
	headRev  *ui.Signal[uint64]
	tasksRev *ui.Signal[uint64]
	dlgRev   *ui.Signal[uint64]
	toolRev  *ui.Signal[uint64]

	// Dialog open signals paired with the dialog structs below (all initialized
	// in newApp so modalOpen and ui.DialogBase never dereference a nil signal).
	delOpenSig      *ui.Signal[bool]
	newFolderSig    *ui.Signal[bool]
	aliasOpenSig    *ui.Signal[bool]
	afOpenSig       *ui.Signal[bool]
	confirmOpenSig  *ui.Signal[bool]
	palOpenSig      *ui.Signal[bool]
	aboutOpenSig    *ui.Signal[bool]
	keysOpenSig     *ui.Signal[bool]
	opsOpenSig      *ui.Signal[bool]
	popupOpenSig    *ui.Signal[bool]
	syncDiscOpenSig *ui.Signal[bool]

	tray  trayUI       // the notification area / menu bar icon (tray.go)
	popup menuState    // the in-window menu (ctxmenu.go)
	pal   paletteState // the command palette (palette.go)
	about aboutState   // the About dialog (about.go)
	keys  keysState    // the keyboard shortcuts dialog (about.go)
	// settingsTail preserves UI submission order; settingsPending ignores
	// completions superseded by a newer intent for the same key.
	settingsMu      sync.Mutex
	settingsTail    <-chan struct{}
	settingsPending map[string]chan struct{}

	toasts []toastReq
	clip   []string
	// busyOps counts short background requests that have no region of their
	// own (queueing an upload, signing a URL); tests wait for it to reach 0.
	busyOps atomic.Int32

	del       deleteState
	newFolder bool
	folderDlg folderState
	alias     aliasState // the Set alias dialog (bucket_alias.go)
	af        acctForm
	links     linkDialogs // the setup link dialogs (setuplink.go)
	confirm   confirmState
	sf        settingsForm
	srail     settingsRail // the Settings page: its scrolling and its rail (settings_layout.go)
	upd       updateUI     // the Updates section of Settings (update.go)
	vu        vaultUI      // the encrypted vault (vault_ui.go)
	tl        toolState    // the tool views (tools.go and the *_tool.go files)

	mg     mgmt        // editing, versions, clipboard and bucket dialogs (mgmt.go)
	objOps objOpsState // class, encryption, bucket copy, signed URL and flat listing (objops.go, bucket_copy.go, rewrite_storage.go, signedurl.go, flatlist.go)
}

// appPlatform is how the app reaches the system: the UI thread, pickers, the
// file manager, the browser, the clipboard, the taskbar. main injects the real
// ones; newApp's defaults do nothing, and tests replace them.
type appPlatform struct {
	// uiCtx is the mounted window's ui.Context, captured in a.view() and cleared
	// on cleanup (UI thread only). uiCtxAtomic mirrors uiCtx for race-free reads
	// from background goroutines (e.g. quiet wake in main.go).
	uiCtx       *ui.Context
	uiCtxAtomic atomic.Pointer[ui.Context]
	// onWindow runs a native menu or tray action inside the window's reactive
	// turn (Window.Update in main.go); nil runs fn directly.
	onWindow func(fn func())
	// post runs fn on the UI thread (Window.Update in the real window, c.Post
	// or a drained queue in tests).
	post func(fn func())
	// queue holds what post sends until the UI thread drains it (dispatch.go);
	// wake asks for that drain with a frame: Window.Update with a window, the
	// main thread in the tray, Context.Post in tests.
	queue uiQueue
	wake  atomic.Pointer[func()]
	// quietWake drains without asking for a frame (Context.Post of the mounted
	// view); without one a quiet post wakes as wake does.
	quietWake atomic.Pointer[func()]
	// turnBatch batches the reactive writes of a turn without a window.
	turnBatch *ui.Store[struct{}]
	// postQuiet is post that asks for no frame; nil means the
	// same as post. listShowsProgress says the transfer list shows byte progress
	// (set by the UI thread, read by the event callback).
	postQuiet         func(fn func())
	listShowsProgress atomic.Bool
	// pick opens a native file or folder chooser; it blocks, so it only runs
	// on a goroutine.
	pick func(dir bool) []string
	// reveal shows a path in the file manager (Shell.ShowItemInFolder).
	reveal func(path string)
	// openPath opens a file or folder with the desktop (Shell.OpenPath); it
	// blocks, so it only runs on a goroutine.
	openPath func(path string) error
	// writeSecret writes confidential text to the system clipboard
	// (Clipboard.Write with Concealed); nil in headless tests.
	writeSecret func(text string) error
	// keepRunning keeps the app at full speed while tasks run with its
	// window hidden (Power.KeepRunning, macOS App Nap); nil in headless
	// tests. runRelease ends the current request.
	keepRunning func(reason string) (release func())
	runRelease  func()
	// openURL opens a web address in the default browser (Shell.OpenExternal);
	// it blocks, so it only runs on a goroutine.
	openURL func(url string) error
	// localAWS reads the local AWS profiles and environment on a background
	// goroutine for the account dialog; tests override it to stay independent
	// of the host's ~/.aws files and AWS_* variables.
	localAWS func() (core.AWSLocal, error)
	// quit ends the app (App.Quit); themeSet tells the system which appearance
	// the app uses (Theme.SetSource), which colors the window controls and the
	// native menus.
	quit        func()
	themeSet    func(mygo.ThemeSource)
	themeSynced string // the mode themeSet was last called with
	// progressSet shows the transfers' progress on the taskbar button (the
	// Dock icon on macOS) with Window.SetProgressBar; progressShown is what
	// it was last called with.
	progressSet   func(mygo.ProgressBar)
	progressShown mygo.ProgressBar
	// localeSet shows a language (App.SetLocale), langSave keeps the choice.
	localeSet func(tag string)
	langSave  func(tag string) error
	// langW writes the choices with langSave, one at a time (i18n.go).
	langW langWriter
	// mem hands the heap back to the system when much of it was dropped
	// (memory.go); nil in apps the tests build bare.
	mem *memPolicy
}

// appNav is where the user is: the account, its buckets, and the bucket,
// folder or tool that is open (navigation.go, sidebar.go, pathbar.go).
type appNav struct {
	accounts     []Account
	accountsSig  *ui.Signal[[]Account]
	accountID    string
	accountIDSig *ui.Signal[string]

	buckets         []Bucket
	bucketsSig      *ui.Signal[[]Bucket]
	bucketsLoad     bool
	bucketsLoadSig  *ui.Signal[bool]
	bucketsErr      string
	bucketsErrSig   *ui.Signal[string]
	bucketsFix      bucketsFix // what the bucket list error offers (sidebar.go)
	bucketsGen      int
	bucketFilter    string
	bucketFilterSig *ui.Signal[string]
	filterEl        ui.Element // sidebar bucket filter input
	searchEl        ui.Element // path bar search/filter input
	crumbEl         ui.Element // the last breadcrumb: where Esc in the filter goes
	filter          pathFilter // the folder filter of a compact path bar (pathbar.go)
	filterSig       *ui.Signal[pathFilter]
	navSel          string // sidebar choice: "b:<bucket>" or "t:<tool>"
	navSelSig       *ui.Signal[string]
	navMark         markGroup // the fill of the sidebar's current row (currentFill)
	tool            string    // "" when the object browser shows
	toolSig         *ui.Signal[string]
	scope           Scope
	scopeSig        *ui.Signal[Scope]
	// navIs tells each sidebar row whether it is the current one, waking the
	// two rows whose answer changed; it is made with the view (shell.go).
	navIs *ui.Selector[string]
}

// appListing is the open folder: what was loaded, and the rows the table
// shows of it (listing.go, objects.go).
type appListing struct {
	raw []Entry // everything loaded under the prefix
	// rawLower, rawPos and rawBase index raw (listing.go): its names folded,
	// and where each entry came in the listing once raw is no longer in that
	// order. rawSettled says the listing is complete, so raw may take the
	// sorted copy as its own (shareRaw).
	rawLower   []string
	rawPos     []int32
	rawBase    *Entry
	rawSettled bool
	rows       []Entry // filtered and sorted, what the table shows
	rowsSig    *ui.Signal[[]Entry]
	rawSig     *ui.Signal[rawShown] // which listing the rows were last rebuilt from
	byKey      map[string]int
	rowsDirty  bool
	sizeDirty  bool // a folder size arrived while the rows are sorted by size
	// rawGen and rowsGen move when raw (the listing) and rows (what is shown of
	// it) are replaced: what is derived from them (viewcache.go) is kept until then.
	rawGen, rowsGen uint64
	vc              viewCache   // build counters, and edit_props.go's selection signature (selection.go)
	clipIdx         clipIndex   // the clipboard's keys as a set (inClip)
	texts           rowTexts    // the cell texts of the rows made (objects.go)
	rebuiltAt       time.Time   // when the rows were last rebuilt
	rebuildWake     bool        // a timer is set to bring the next rebuild about
	rebuildTimer    *time.Timer // that timer, stopped by close
	loading         bool
	loadingSig      *ui.Signal[bool]
	flatSig         *ui.Signal[bool]
	deletedModeSig  *ui.Signal[bool]
	listErr         string
	listErrSig      *ui.Signal[string]
	listGen         int
	cancelList      context.CancelFunc
	selectAfter     string // key to select once the listing has loaded
	listQuiet       bool   // the list being started is a refresh after an action: it keeps took
	search          string
	searchSig       *ui.Signal[string]
	sort            ui.SortOrder
	sortSeen        ui.SortOrder
	sortBy          []ui.SortOrder
	sortBySig       *ui.Signal[[]ui.SortOrder]
	tableLayoutSig  *ui.Signal[ui.TableLayout]
	rowsTable       *ui.TableElement[Entry, string]
	srt             sortedCache            // the whole listing in sort order (rebuildRows)
	sortBySeen      []ui.SortOrder         // the sort the rows were last rebuilt in
	sizes           *ui.Store[folderSizes] // the folder sizes asked for (foldersize.go)
	sizeWork        sizeWork               // the walks behind them, which no view shows
}

// appOpsLog is how long operations took: the last one in the status bar and
// the recent ones in their list (optime.go, recentops.go).
type appOpsLog struct {
	took    opTime    // how long the last finished operation took
	ops     []opEntry // the recent operations, oldest first
	opSeq   uint64    // how many operations were recorded (opEntry.seq)
	opsOpen bool      // the list of them shows above the status bar
	// tookSig and opsSig are what the status bar and the list show of took and
	// ops, set by publishOps.
	tookSig *ui.Signal[opTime]
	opsSig  *ui.Signal[[]opEntry]
}

// appSelection is the choice of rows in the table and the pointer over it
// (selection.go, marquee.go).
type appSelection struct {
	selSet    *ui.Set[string]
	sel       selMemos // the choice and the rows, as their readers ask (selection.go)
	cursor    int      // row last chosen, -1 for none
	hoverKey  string
	rowRects  map[string]ui.Rect
	rowTops   map[string]float32 // top of each row built, in the window, by key (marquee.go)
	tblRect   ui.Rect            // the object table, in the window, as last laid out
	drag      dragSel            // a drag selecting rows (marquee.go)
	extendKey string             // a Shift-click on a row's box: the choice extends to it once the table is built
}

// appPanes is the shape of the window: the sidebar, the inspector and the
// transfers panel, and this frame's layout (layout.go, shell.go).
type appPanes struct {
	themeSig         *ui.Signal[string]
	inspectorOpen    bool
	inspectorOpenSig *ui.Signal[bool]
	inspTab          int
	inspTabSig       *ui.Signal[int]
	inspW            float32
	inspWSig         *ui.Signal[float32]
	sidebarW         float32
	sidebarWSig      *ui.Signal[float32]
	transfersOpen    bool
	transfersOpenSig *ui.Signal[bool]
	transTab         int
	transTabSig      *ui.Signal[int]
	transH           float32
	transHSig        *ui.Signal[float32]
	lay              layoutMetrics // latest layout metrics (synced from layMemo)
	layMemo          *ui.Memo[layoutMetrics]
	layMem           layoutState // what the breakpoints remember between resizes
	bodyH            float32     // height above the status bar and the transfers panel
	bodyHMemo        *ui.Memo[float32]
	fxSide           splitFx // divider styles of the three Splits
	fxInsp           splitFx
	fxTrans          splitFx
}

// appDetails is the chosen object's details, for the inspector
// (head.go, inspector.go).
type appDetails struct {
	head       core.ObjectInfo
	headKey    string
	headState  loadPhase
	headErr    string
	headGen    int
	headSeq    int // fresh reads of the details that keep the forms (refreshHead)
	cancelHead context.CancelFunc
	propsSaves int // saves sent from the Headers tab, to tell their ends apart
}

// appTasks is the queue as the UI knows it, and what to do when a task ends
// (tasks.go, transfers.go).
type appTasks struct {
	tasks     []Task // submission order
	applies   int    // task event batches applied (tests count them)
	reindexes int    // times the task list was indexed from scratch (tests count them)
	tv        trView // what the transfers panel, status bar and tray show of tasks
	// taskList is the task list as the views read it, reconciled with tasks
	// once per batch of task events (publishTasks); trShown and trLists are
	// what the transfer views show of tv, each set only when it changed
	// (publishTransfers).
	taskList     *ui.Store[[]Task]
	trShown      *ui.Signal[trCounts]
	trLists      [3]*ui.Signal[[]trRow]
	taskIdx      map[string]int
	inbox        eventInbox
	unsub        func()
	watches      map[string]*watch
	retryWatches map[string]*watch // original context while a task/group remains retryable
}

// appCommands is the command table and the menu built from it (commands.go,
// menu.go).
type appCommands struct {
	lastCmd      string // dedupe of menu vs shortcut double delivery
	lastCmdAt    int64
	lastCmdFrom  string
	menu         *mygo.Menu
	menuState    map[string]bool
	commands     []command
	commandIndex map[string]int
	// cmdMemo is which commands can run and show now (commandState); an
	// effect over it keeps the native menu in step, window or not.
	cmdMemo *ui.Memo[cmdState]
	// menuSig is what the in-window menu's views read of popup (menuChanged).
	menuSig *ui.Signal[menuShown]
}

// eventInbox collects task events from the queue's goroutine; one pending
// wake-up drains them all, so a burst of progress events is one UI update.
type eventInbox struct {
	mu        sync.Mutex
	events    []core.Event
	scheduled bool        // an apply is queued for the UI thread
	urgent    bool        // the queued events hold more than progress
	timer     *time.Timer // brings the progress that waited; nil when none is set
	closed    bool        // the app has stopped: events are dropped
	lastApply time.Time
}

func newApp(svc *core.Service, opts options) *app {
	st := svc.Settings()
	if opts.theme == "" {
		opts.theme = st.Theme
	}
	themeMode := opts.theme
	if themeMode == "" {
		themeMode = "system"
	}
	initSort := []ui.SortOrder{{Column: "name"}}
	a := &app{
		opts:          opts,
		svc:           svc,
		collapseTools: st.CollapseTools,

		collapseToolsSig: sigOf(st.CollapseTools),
		navRev:           revSig(),
		listingRev:       revSig(),
		sizeRev:          revSig(),
		headRev:          revSig(),
		tasksRev:         revSig(),
		dlgRev:           revSig(),
		toolRev:          revSig(),

		delOpenSig:     sigOf(false),
		newFolderSig:   sigOf(false),
		aliasOpenSig:   sigOf(false),
		afOpenSig:      sigOf(false),
		confirmOpenSig: sigOf(false),
		palOpenSig:     sigOf(false),
		aboutOpenSig:   sigOf(false),
		keysOpenSig:    sigOf(false),
		opsOpenSig:     sigOf(false),
		appOpsLog: appOpsLog{
			tookSig: sigOf(opTime{}),
			opsSig:  ui.NewSignalFunc([]opEntry(nil), slices.Equal),
		},
		popupOpenSig:    sigOf(false),
		syncDiscOpenSig: sigOf(false),

		appPlatform: appPlatform{
			pick:        func(bool) []string { return nil },
			reveal:      func(string) {},
			openPath:    func(string) error { return nil },
			openURL:     func(string) error { return nil },
			localAWS:    core.LocalAWS,
			quit:        func() {},
			themeSet:    func(mygo.ThemeSource) {},
			localeSet:   func(string) {},
			langSave:    func(string) error { return nil },
			progressSet: func(mygo.ProgressBar) {},
		},
		appNav: appNav{
			accountsSig:     ui.NewSignalFunc([]Account(nil), sameAccounts),
			accountIDSig:    sigOf(""),
			bucketsSig:      ui.NewSignalFunc([]Bucket(nil), sameBuckets),
			bucketsLoadSig:  sigOf(false),
			bucketsErrSig:   sigOf(""),
			bucketFilterSig: sigOf(""),
			navSelSig:       sigOf(""),
			filterSig:       sigOf(pathFilter{}),
			toolSig:         sigOf(""),
			scopeSig:        sigOf(Scope{}),
		},
		appListing: appListing{
			rowsSig:        ui.NewSignalFunc([]Entry(nil), sameEntries),
			rawSig:         sigOf(rawShown{}),
			loadingSig:     sigOf(false),
			flatSig:        sigOf(false),
			deletedModeSig: sigOf(false),
			listErrSig:     sigOf(""),
			searchSig:      sigOf(""),
			sort:           initSort[0],
			sortBy:         slices.Clone(initSort),
			sortBySig:      ui.NewSignalFunc(initSort, slices.Equal),
			tableLayoutSig: ui.NewSignalFunc(tableLayoutFromSettings(st.TableColumns), ui.TableLayout.Equal),
			sizes:          ui.NewStore(folderSizes{}),
		},
		appSelection: appSelection{
			selSet:   ui.NewSet[string](),
			cursor:   -1,
			rowRects: map[string]ui.Rect{},
			rowTops:  map[string]float32{},
		},
		appPanes: appPanes{
			themeSig:         sigOf(themeMode),
			inspectorOpen:    true,
			inspectorOpenSig: sigOf(true),
			inspTabSig:       sigOf(0),
			inspW:            320,
			inspWSig:         sigOf[float32](320),
			sidebarW:         248,
			sidebarWSig:      sigOf[float32](248),
			transfersOpen:    true,
			transfersOpenSig: sigOf(true),
			transTabSig:      sigOf(0),
			transH:           168,
			transHSig:        sigOf[float32](168),
			layMem:           newLayoutState(),
		},
		appTasks: appTasks{
			taskList:     ui.NewStore([]Task(nil)),
			trShown:      sigOf(trCounts{}),
			taskIdx:      map[string]int{},
			watches:      map[string]*watch{},
			retryWatches: map[string]*watch{},
		},
		tl: toolState{
			syncSig: revSig(),
		},
	}
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.turnBatch = newTurnBatch()
	a.mem = newMemPolicy()
	a.initUpdates()
	a.post = a.enqueue
	a.postQuiet = a.enqueueQuiet
	a.commands = commandTable()
	a.commandIndex = map[string]int{}
	for i, c := range a.commands {
		a.commandIndex[c.ID] = i
	}
	for i := range a.trLists {
		a.trLists[i] = ui.NewSignalFunc([]trRow(nil), slices.Equal)
	}
	a.menuSig = sigOf(menuShown{})
	a.watchSelection() // before the command state reads it
	a.watchCommands()
	a.tray.on = !st.HideTrayIcon
	a.tray.quitIdle = st.QuitWhenIdle
	a.unsub = svc.Subscribe(a.onEvent)
	a.setTasks(svc.Tasks())
	a.setAccounts(svc.Accounts())
	if len(a.accounts) > 0 {
		a.setAccountID(a.accounts[0].ID)
	}
	if opts.tool != "" {
		a.openTool(opts.tool)
	}
	a.vaultAtStart()
	a.loadBuckets(true)
	return a
}

// close stops background work, the task subscription and the timers that
// would bring work to the UI thread later.
func (a *app) close() {
	a.unsub()
	a.stop()
	a.stopInbox()
	if a.rebuildTimer != nil {
		a.rebuildTimer.Stop()
		a.rebuildTimer = nil
	}
	a.queue.close()
	// What was queued is dropped with its counts: nothing waits for it any more.
	a.busyOps.Store(0)
	a.mem.stop()
}

// runInUI runs fn inside the window's reactive turn when a window is attached,
// or directly otherwise (native menus, tray callbacks, headless tests).
func (a *app) runInUI(fn func()) {
	if a.onWindow != nil {
		a.onWindow(fn)
		return
	}
	fn()
}

// drain runs the callbacks that background work queued, those they queue
// included, and synchronizes derived state, taskbar progress, tray status
// and output. The native menu follows the command state by itself (watchCommands).
func (a *app) drain() {
	for fns := a.queue.take(); len(fns) > 0; fns = a.queue.take() {
		for i, fn := range fns {
			fns[i] = nil
			fn()
		}
	}
	a.listShowsProgress.Store(a.transfersOpen && a.transTab == 0)
	a.autoTransfers()
	a.transfersOpenSig.Set(a.transfersOpen)
	if a.rowsDue() {
		a.rebuildRows() // publishes the rows once, and only when they changed (setRows)
	}
	a.syncProgress()
	a.syncTray()
	a.flushOutput()
}

// ---- reactive notification & state-setter helpers --------------------------------------

func (a *app) notifyNav() {
	if a.tl.active != a.tool {
		a.toolSync()
	}
	a.accountIDSig.Set(a.accountID)
	a.accountsSig.Set(a.accounts)
	a.bucketsSig.Set(a.buckets)
	a.bucketsLoadSig.Set(a.bucketsLoad)
	a.bucketsErrSig.Set(a.bucketsErr)
	a.bucketFilterSig.Set(a.bucketFilter)
	a.navSelSig.Set(a.navSel)
	a.toolSig.Set(a.tool)
	a.scopeSig.Set(a.scope)
	a.collapseToolsSig.Set(a.collapseTools)
	bumpRev(a.navRev)
}

func (a *app) notifyListing() {
	a.rowsSig.Set(a.rows)
	a.loadingSig.Set(a.loading)
	a.listErrSig.Set(a.listErr)
	a.searchSig.Set(a.search)
	a.flatSig.Set(a.objOps.flat)
	a.deletedModeSig.Set(a.mg.del.on)
	bumpRev(a.listingRev)
}

func (a *app) notifyHead() {
	bumpRev(a.headRev)
}

// notifyOps hands took, ops and opsOpen to the views. A's code calls
// publishOps; the bridge stays for the tests of other tracks that set took
// themselves, until Wave 3.
func (a *app) notifyOps() {
	a.publishOps()
	a.opsOpenSig.Set(a.opsOpen)
}

func (a *app) notifyDlg() {
	a.delOpenSig.Set(a.del.open)
	a.newFolderSig.Set(a.newFolder)
	a.aliasOpenSig.Set(a.alias.open)
	a.afOpenSig.Set(a.af.open)
	a.confirmOpenSig.Set(a.confirm.open)
	a.palOpenSig.Set(a.pal.open)
	a.aboutOpenSig.Set(a.about.open)
	a.keysOpenSig.Set(a.keys.open)
	a.syncDiscOpenSig.Set(a.tl.sync.dsc.open)
	bumpRev(a.dlgRev)
}

func (a *app) notifyTool() {
	if a.tl.active != a.tool {
		a.toolSync()
	}
	a.toolSig.Set(a.tool)
	a.navSelSig.Set(a.navSel)
	bumpRev(a.toolRev)
}

// ---- where the user is and the open folder: one setter per field -------------------------
//
// Each setter writes the plain twin that other files still read, then the
// signal the views follow, so that what runs on the Set sees both agree.
// notifyNav, notifyListing and notifyTool stay for the files that write the
// twins themselves; the twins and those bridges go in Wave 3. navMoved and
// listingMoved wake the views that still follow navRev and listingRev, once
// per change of where the user is or of the listing.

func (a *app) setAccounts(v []Account) { a.accounts = v; put(a.accountsSig, v) }
func (a *app) setAccountID(id string)  { a.accountID = id; put(a.accountIDSig, id) }
func (a *app) setBuckets(v []Bucket)   { a.buckets = v; put(a.bucketsSig, v) }
func (a *app) setBucketsLoad(on bool)  { a.bucketsLoad = on; put(a.bucketsLoadSig, on) }
func (a *app) setBucketsErr(s string)  { a.bucketsErr = s; put(a.bucketsErrSig, s) }
func (a *app) setNavSel(id string)     { a.navSel = id; put(a.navSelSig, id) }
func (a *app) setScope(sc Scope)       { a.scope = sc; put(a.scopeSig, sc) }
func (a *app) setSearch(q string)      { a.search = q; put(a.searchSig, q) }
func (a *app) setLoading(on bool)      { a.loading = on; put(a.loadingSig, on) }
func (a *app) setListErr(s string)     { a.listErr = s; put(a.listErrSig, s) }
func (a *app) setFilter(f pathFilter)  { a.filter = f; put(a.filterSig, f) }

// isNavSel reports whether id ("b:<bucket>", "t:<tool>") is the sidebar's
// current row, following that answer alone while the view is mounted.
func (a *app) isNavSel(id string) bool {
	if a.navIs != nil {
		return a.navIs.Is(id)
	}
	return a.navSelSig.Get() == id
}

// put sets sig to v; the apps tests build bare have no signals.
func put[T any](sig *ui.Signal[T], v T) {
	if sig != nil {
		sig.Set(v)
	}
}

// setTool shows the tool id ("" for the object browser) and has the tool
// views follow it (toolSync).
func (a *app) setTool(id string) {
	a.tool = id
	put(a.toolSig, id)
	if a.tl.active != id {
		a.toolSync()
	}
}

// setRows installs rows and their index as what the table shows. Rows that
// match the shown ones field for field keep the shown slice, its index and
// rowsGen: the table, the memos over the rows and the kept row texts see no
// change, and nothing is published.
func (a *app) setRows(rows []Entry, byKey map[string]int) {
	if a.byKey != nil && sameEntries(rows, a.rows) {
		return
	}
	a.rows, a.byKey = rows, byKey
	a.rowsGen++
	if a.rowsSig != nil {
		a.rowsSig.Set(rows)
		a.listingMoved()
	}
}

func (a *app) navMoved()     { bumpRev(a.navRev) }
func (a *app) listingMoved() { bumpRev(a.listingRev) }

// Pane, tab, and theme setters keep struct fields and reactive signals in sync.
func (a *app) setInspectorOpen(on bool) {
	a.inspectorOpen = on
	a.inspectorOpenSig.Set(on)
}

func (a *app) toggleInspector() { a.setInspectorOpen(!a.inspectorOpen) }

func (a *app) setTransfersOpen(on bool) {
	a.transfersOpen = on
	a.transfersOpenSig.Set(on)
	a.listShowsProgress.Store(on && a.transTab == 0)
}

func (a *app) toggleTransfers() { a.setTransfersOpen(!a.transfersOpen) }

func (a *app) setInspTab(tab int) {
	a.inspTab = tab
	a.inspTabSig.Set(tab)
}

func (a *app) setTransTab(tab int) {
	a.transTab = tab
	a.transTabSig.Set(tab)
	a.listShowsProgress.Store(a.transfersOpen && tab == 0)
}

func (a *app) setCollapseToolsState(on bool) {
	a.collapseTools = on
	a.collapseToolsSig.Set(on)
	bumpRev(a.navRev)
}

func (a *app) setThemeMode(mode string) {
	a.opts.theme = mode
	a.themeSig.Set(a.themeMode())
	a.syncTheme()
}

// Dialog open setters keep both struct bools and *ui.Signal[bool] synchronized.
func (a *app) setDelOpen(on bool)       { a.del.open = on; a.delOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setNewFolderOpen(on bool) { a.newFolder = on; a.newFolderSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setAliasOpen(on bool)     { a.alias.open = on; a.aliasOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setAfOpen(on bool)        { a.af.open = on; a.afOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setConfirmOpen(on bool) {
	a.confirm.open = on
	a.confirmOpenSig.Set(on)
	bumpRev(a.dlgRev)
}
func (a *app) setPalOpen(on bool)   { a.pal.open = on; a.palOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setAboutOpen(on bool) { a.about.open = on; a.aboutOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setKeysOpen(on bool)  { a.keys.open = on; a.keysOpenSig.Set(on); bumpRev(a.dlgRev) }
func (a *app) setOpsOpen(on bool)   { a.opsOpen = on; a.opsOpenSig.Set(on) }

// layout returns the reactive layoutMetrics when mounted, or the last snapshot.
func (a *app) layout() layoutMetrics {
	if a.layMemo != nil {
		return a.layMemo.Get()
	}
	return a.lay
}

// ---- toasts and clipboard ---------------------------------------------------------------

// toast shows a message immediately when a window is mounted, or queues it for
// mount. While the window is hidden in the tray nobody would see it: it goes to
// the system's notifications instead (without its action, which needs the window).
func (a *app) toast(msg string) {
	if a.notifyHidden(msg) {
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.Toast(msg)
		return
	}
	a.toasts = append(a.toasts, toastReq{msg: msg})
}

func (a *app) toastAction(msg, label string, fn func()) {
	if a.notifyHidden(msg) {
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.ToastAction(msg, label, fn)
		return
	}
	a.toasts = append(a.toasts, toastReq{msg: msg, action: label, fn: fn})
}

// notifyHidden shows msg as a system notification when the window is hidden.
func (a *app) notifyHidden(msg string) bool {
	if !a.windowHidden() || a.tray.notify == nil {
		return false
	}
	a.tray.notify(msg)
	return true
}

// copyText writes text to the system clipboard immediately when mounted, or
// queues it for mount.
func (a *app) copyText(s string) {
	if a.uiCtx != nil {
		a.uiCtx.WriteClipboard(s)
		return
	}
	a.clip = append(a.clip, s)
}

// flushOutput hands any queued toasts and clipboard text to the mounted window.
func (a *app) flushOutput() {
	c := a.uiCtx
	if c == nil {
		return
	}
	for _, t := range a.toasts {
		if t.action != "" {
			c.ToastAction(t.msg, t.action, t.fn)
		} else {
			c.Toast(t.msg)
		}
	}
	a.toasts = nil
	if n := len(a.clip); n > 0 {
		c.WriteClipboard(a.clip[n-1])
		a.clip = nil
	}
}

func (a *app) account() Account {
	for _, ac := range a.accounts {
		if ac.ID == a.accountID {
			return ac
		}
	}
	return Account{}
}

func (a *app) hasAccount() bool { return a.account().ID != "" }

func (a *app) bucket() (Bucket, bool) {
	for _, b := range a.buckets {
		if b.Name == a.scope.Bucket {
			return b, true
		}
	}
	return Bucket{}, false
}

// modalOpen reports whether a dialog holds the keyboard.
func (a *app) modalOpen() bool {
	return a.del.open || a.delOpenSig.Peek() ||
		a.newFolder || a.newFolderSig.Peek() ||
		a.alias.open || a.aliasOpenSig.Peek() ||
		a.af.open || a.afOpenSig.Peek() ||
		a.confirm.open || a.confirmOpenSig.Peek() ||
		a.tl.sync.dsc.open || a.syncDiscOpenSig.Peek() ||
		a.mgModalOpen() || a.objOpsModalOpen() || a.vu.modal() ||
		a.pal.open || a.palOpenSig.Peek() ||
		a.about.open || a.aboutOpenSig.Peek() ||
		a.keys.open || a.keysOpenSig.Peek()
}
