package main

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renameState is the inline rename of one row of the object table.
type renameState struct {
	key   string // the row being renamed, "" when none
	name  string
	err   string
	fresh int // kept for compatibility with state inspection
}

func canRename(a *app) bool {
	_, one := a.soleSelected()
	return a.browsing() && one && !a.mg.del.on && !a.objOps.flat // a flat row lives in another folder
}

// startRename opens the name of the selected row for editing.
func (a *app) startRename() {
	keys := a.selectedKeys()
	if len(keys) != 1 || a.mg.del.on || a.objOps.flat {
		return
	}
	e := a.rows[a.byKey[keys[0]]]
	a.mg.ren = renameState{key: e.Key, name: e.Name, fresh: 3}
	if a.listingRev != nil {
		a.notifyListing()
	}
}

func (a *app) cancelRename() {
	a.mg.ren = renameState{}
	if a.listingRev != nil {
		a.notifyListing()
	}
}

// renameError validates the new name of e; "" means valid.
func (a *app) renameError(e Entry, name string) string {
	switch {
	case name == "":
		return locales.RenameEnterName()
	case strings.Contains(name, "/"):
		return locales.RenameNoSlash()
	case name == "." || name == "..":
		return locales.RenameNotAllowed()
	case len(name) > 255:
		return locales.RenameTooLong()
	case strings.ContainsAny(name, "\x00\r\n"):
		return locales.RenameControlChars()
	}
	if name != e.Name {
		for _, o := range a.raw {
			if o.Folder == e.Folder && o.Name == name {
				if e.Folder {
					return locales.RenameFolderExists()
				}
				return locales.RenameFileExists()
			}
		}
	}
	return ""
}

// commitRename renames the row. An unchanged name just closes the field.
func (a *app) commitRename(fromEnter bool) {
	r := &a.mg.ren
	i, ok := a.byKey[r.key]
	if !ok {
		a.cancelRename()
		return
	}
	e := a.rows[i]
	name := strings.TrimSpace(r.name)
	if r.name == e.Name || name == e.Name { // untouched, or only the spaces typed around it
		a.cancelRename()
		return
	}
	if msg := a.renameError(e, name); msg != "" {
		if !fromEnter {
			a.cancelRename()
			return
		}
		r.err = msg
		a.toast(msg)
		if a.listingRev != nil {
			a.notifyListing()
		}
		return
	}
	loc, key := a.scope, e.Key
	a.cancelRename()
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		id, err := a.svc.Rename(ctx, loc, key, name)
		return func() {
			if err != nil {
				a.toast(locales.RenameFailed(humanError(err)))
				return
			}
			a.follow(id, func(t Task) {
				sum := a.bulkSummary(t)
				if t.Status != core.StatusSucceeded || sum.failed > 0 {
					msg := sum.firstErr
					if msg == "" {
						msg = t.Err
					}
					a.toast(locales.RenameFailed(msg))
					a.reloadSame(loc)
					return
				}
				// The renamed row stays chosen under its new name, unless
				// something else was chosen while the rename ran.
				if k, one := a.soleSelected(); loc == a.scope && (a.selSet.PeekLen() == 0 || one && k == key) {
					sel := loc.Prefix + name
					if isFolderKey(key) {
						sel += "/"
					}
					a.selectAfter = sel
				}
				if a.headShows(loc, false, key) {
					a.headKey = "" // the object has another name now
				}
				a.reloadSame(loc)
				a.toast(locales.RenameDone(name))
			})
		}
	})
}

// renameInput is the name cell while its row is being renamed.
func (a *app) renameInput(e Entry) {
	draftSig := ui.NewSignal(a.mg.ren.name)
	errSig := ui.NewSignal(a.mg.ren.err)
	invalid := ui.NewMemo(func() bool {
		a.listingRev.Get()
		if a.mg.ren.err != "" || errSig.Get() != "" {
			return true
		}
		d := strings.TrimSpace(draftSig.Get())
		return d != e.Name && a.renameError(e, d) != ""
	})
	box := ui.Row().Key("rename").Style(
		s.Height(24), s.Padding(0, 6), s.Radius(RadiusControl), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.Grow(1), s.MinWidth(0), s.Margin(-3, 0),
		s.BorderWidth(1), s.BorderColor(s.Palette.Focus),
		s.When(invalid, s.BorderColor(s.Palette.Danger)),
	)
	box.Children(func() {
		in := ui.TextInputBase(draftSig).OnSubmit(func() {
			a.mg.ren.name = draftSig.Peek()
			a.commitRename(true)
		})
		in.Key("rename-in").Label(func() string {
			a.langRev.Get()
			return locales.RenameLabel()
		}).AutoFocus().Style(s.FontSize(sizeBody), s.Grow(1), s.MinWidth(0))
		in.OnChange(func() {
			a.mg.ren.name = draftSig.Peek()
			a.mg.ren.err = ""
			errSig.Set("")
		})
		in.OnShortcut(0, ui.KeyEscape, func() {
			a.cancelRename()
		})
		seenFocus := false
		in.OnFocus(func(focused bool) {
			if focused {
				if !seenFocus {
					seenFocus = true
					// Select the base name, not the extension, on initial focus.
					in.SetTextSelection(0, utf8.RuneCountInString(renameStem(e)))
					a.mg.ren.fresh = 0
				}
				return
			}
			if seenFocus && a.mg.ren.key == e.Key {
				a.mg.ren.name = draftSig.Peek()
				a.commitRename(false)
			}
		})
	})
}

// renameStem is the part of the name a rename selects first: the whole name of
// a folder, the name without its last extension for a file (dotfiles keep it).
func renameStem(e Entry) string {
	if e.Folder {
		return e.Name
	}
	if i := strings.LastIndex(e.Name, "."); i > 0 {
		return e.Name[:i]
	}
	return e.Name
}
