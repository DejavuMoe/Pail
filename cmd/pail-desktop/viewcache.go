package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
)

// viewCache holds what the frame derives from the listing, the choice, the
// folder sizes and the clipboard, each with the counters it was computed at
// (rawGen, rowsGen, sel.gen, sizeGen): a frame in which none of them moved
// reads it back instead of walking the rows again.
type viewCache struct {
	// builds counts how often each derived value was made (tests pin that a
	// frame in which nothing moved makes none).
	// folded counts the names rawIndex folded on the UI thread, rowText the
	// rows whose cell texts were formatted (rowTexts).
	builds struct{ keys, selSum, folderSum, shown, sorted, clip, folded, rowText int }

	// selectedKeys
	keys              []string
	keysSel, keysRows uint64
	keysN             int
	keysOK            bool

	// selectionSig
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

	srt sortedCache // rebuildRows

	// the clipboard's keys as a set (isCutRow), for the slice it was made from
	clipFor []string
	clipSet map[string]struct{}

	// rowTexts, for the rows (rowsGen) and the language they were made in
	texts     map[string]rowText
	textsRows uint64
	textsLang string
}

// inClip reports whether key is on the in-app clipboard. The set is made once
// per clipboard: a Ctrl+X of a thousand rows asked about every visible row on
// every frame would otherwise scan the thousand each time.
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
// The table calls it once a frame, before its cells.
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

// rowTexts returns the texts of e's cells: formatted the first frame its row
// shows, then read back until the rows or the language change, where they
// were formatted for every row shown in every frame.
func (a *app) rowTexts(e *Entry) rowText {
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
