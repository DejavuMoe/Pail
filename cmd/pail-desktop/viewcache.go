package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// viewCache holds derived values from the listing, the selection, the folder
// sizes and the clipboard, each keyed by the generation counters it was
// computed at so unchanged reads share one pass.
type viewCache struct {
	// builds counts how often each derived value was built (tests pin that
	// unchanged turns do not rebuild).
	builds struct{ keys, selSum, folderSum, shown, sorted, clip, folded, rowText int }

	// Reactive change detector for a.selSet (selGen in selection.go).
	selVer       *ui.Memo[uint64]
	selVerSet    *ui.Set[string]
	selSeq       uint64
	selVerQueued bool

	// selectedKeys
	keys              []string
	keysSel, keysRows uint64
	keysN             int
	keysOK            bool

	// selectionSig (edit_props.go)
	sig             string
	sigSel, sigRows uint64
	sigScope        Scope

	// folderSummary
	sumRaw               uint64
	sumN                 int
	sumFolders, sumFiles int
	sumBytes             int64
	sumOK                bool

	// shownFolders and canSizeShown
	shown     []string
	shownRows uint64
	shownN    int
	shownOK   bool
	idle      bool
	idleRows  uint64
	idleSize  uint64
	idleN     int
	idleScope Scope
	idleOK    bool

	srt        sortedCache    // rebuildRows
	sortBySeen []ui.SortOrder // last multi-column sort rebuilt

	// the clipboard's keys as a set (isCutRow), for the slice it was made from
	clipFor []string
	clipSet map[string]struct{}

	// rowTexts, for the rows (rowsGen) and the language they were made in
	texts     map[string]rowText
	textsRows uint64
	textsLang string
}

// inClip reports whether key is on the in-app clipboard. The set is made once
// per clipboard so cut-row checks stay O(1).
func (a *app) inClip(key string) bool {
	keys := a.mg.clip.keys
	c := &a.vc
	if len(keys) == 0 {
		return false
	}
	if len(keys) != len(c.clipFor) || &keys[0] != &c.clipFor[0] {
		c.builds.clip++
		set := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			set[k] = struct{}{}
		}
		c.clipFor, c.clipSet = keys, set
	}
	_, ok := c.clipSet[key]
	return ok
}

// rowText is what the cells of a row of the object table say.
type rowText struct {
	label string // the check box's, for assistive technology
	size  string // "" for a folder, whose Size cell is its own (folderSizeCell)
	typ   string
	mod   string
	class string
}

// rowTextMax bounds the rows whose texts are kept: scrolling a long listing
// formats each row as it comes into view, and the set starts over past this.
const rowTextMax = 2048

// syncRowTexts drops the texts kept when the rows or the language changed.
func (a *app) syncRowTexts() {
	c := &a.vc
	lang := i18n.Locale()
	if c.texts != nil && c.textsRows == a.rowsGen && c.textsLang == lang && len(c.texts) < rowTextMax {
		return
	}
	if c.texts == nil {
		c.texts = make(map[string]rowText, 64)
	} else {
		clear(c.texts)
	}
	c.textsRows, c.textsLang = a.rowsGen, lang
}

// rowTexts returns the formatted cell texts for e, caching per row key until
// the rows or language change.
func (a *app) rowTexts(e *Entry) rowText {
	a.syncRowTexts()
	c := &a.vc
	if t, ok := c.texts[e.Key]; ok {
		return t
	}
	c.builds.rowText++
	t := rowText{
		label: locales.ObjectsSelectRow(e.Name),
		typ:   typeLabel(*e),
		mod:   folderDash(e, formatTime(e.Modified)),
		class: folderDash(e, storageLabel(e.StorageClass)),
	}
	if !e.Folder {
		t.size = humanBytes(e.Size)
	}
	if c.texts != nil {
		c.texts[e.Key] = t
	}
	return t
}
