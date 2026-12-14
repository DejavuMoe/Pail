package main

import (
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// pathBar is the breadcrumb trail on the left and the folder filter on the
// right (40px high).
// pathBarH is the height of the path bar.
const pathBarH = 40

func (a *app) pathBar() {
	ui.Row().Style(
		s.Height(pathBarH), s.Padding(0, 12), s.Gap(12), s.Align(s.Center),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0),
	).Label(func() string {
		return locales.PathbarPath()
	}).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(2), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Get("database")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.Margin(0, 4, 0, 4))
			ui.Dynamic(func() {
				sc := a.scopeSig.Get()
				a.accountsSig.Get() // the aliases and the named folders (homeFolder)
				parts := splitPrefix(sc.Prefix)
				// The first crumb is the bucket, or the folder the account names for it:
				// the key may not see what is above, so that is not offered.
				home := min(len(splitPrefix(a.homeFolder())), len(parts))
				items := append([]string{sc.Bucket}, parts[home:]...)
				last := len(items) - 1
				prefixAt := func(i int) string {
					if i+home == 0 {
						return ""
					}
					return strings.Join(parts[:i+home], "/") + "/"
				}
				for i, name := range items {
					if i > 0 {
						ui.Icon(icons.Get("chevron-right")).Style(
							s.FontSize(12),
							fgTok(func(k tokens) s.Color { return k.TextSubtle }),
						)
					}
					// The first part is the bucket: it shows its alias when it has
					// one, and the named folder it starts at.
					shown, tip := name, name
					if i > 0 && shown == "" {
						shown, tip = ".", "/"
					}
					if i == 0 {
						shown, tip = a.bucketLabel(name), a.bucketTip(name)
						if home > 0 {
							shown += "/" + strings.Join(parts[:home], "/")
							tip += " · " + prefixAt(0)
						}
					}
					overSig := ui.NewSignal(false)
					seg := ui.ButtonBase().Key(i).Group().Label(shown).Style(
						s.Height(24), s.Padding(0, 6), s.Radius(RadiusControl),
						s.Align(s.Center), s.Justify(s.Center), s.Shrink(1), s.MinWidth(0),
						s.When(overSig, s.Background(ldActiveFill)),
					)
					cut := seg.Truncated()
					seg.Tooltip(func() string {
						if tip != shown || cut.Get() {
							return tip
						}
						return ""
					})
					if i == last {
						seg.Ref(&a.crumbEl)
					} else {
						dest := sc
						dest.Prefix = prefixAt(i)
						a.dropTarget(seg, func() (Scope, bool) {
							if a.deletedModeSig.Peek() || a.flatSig.Peek() {
								return Scope{}, false
							}
							return dest, true
						}, overSig)
						prefix := prefixAt(i)
						seg.OnClick(func() { a.openPrefix(prefix) })
					}
					isLast := i == last
					seg.Children(func() {
						if isLast {
							ui.Text(shown).Style(
								s.FontSize(sizeBody), s.FontWeight(600),
								s.TextColor(s.Palette.Text), s.SingleLine(true),
							)
						} else {
							ui.Text(shown).Style(
								s.FontSize(sizeBody), s.FontWeight(400),
								s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
								s.GroupHover(s.TextColor(s.Palette.Text)),
								s.When(overSig, s.TextColor(s.Palette.Text)),
							)
						}
					})
				}
			})
			busySpinner(func() bool { return a.loadingSig.Get() && a.rawSig.Get().n > 0 }, 14, 6)
		})
		a.folderFilter()
		a.flatToggle()
		a.deletedToggle()
	})
}

// pathFilter is where the folder filter of a compact path bar stands. While
// the bar is wide the filter is always a box and this stays filterFolded.
type pathFilter uint8

const (
	// filterFolded: the compact bar shows the icon, unless the filter holds text.
	filterFolded pathFilter = iota
	// filterAsked: the icon or Ctrl+F unfolded the box; the keyboard is on its way.
	filterAsked
	// filterHeld: the box has held the keyboard. Losing it, empty, folds it;
	// so does Esc in it, empty.
	filterHeld
)

// openFilter is the filter command: it shows the filter box, also when the
// compact path bar had folded it into an icon, and gives it the keyboard.
func (a *app) openFilter() {
	a.setFilter(filterAsked)
	ui.Flush()
	a.searchEl.Focus()
}

// folderFilter is the filter of the folder on the right of the path bar: a
// search box, or, in a compact bar, a 28px icon button that unfolds it.
func (a *app) folderFilter() {
	// Widening past the compact breakpoint always restores the box and clears
	// transient compact-bar state.
	ui.Watch(func() bool { return a.layout().compact }, func(compact, _ bool) {
		if !compact && a.filterSig.Peek() != filterFolded {
			a.setFilter(filterFolded)
		}
	})
	type filterKey struct {
		compact bool
		shown   bool
	}
	ui.DynamicOn(func() filterKey {
		compact := a.layout().compact
		search := a.searchSig.Get()
		shown := !compact || a.filterSig.Get() != filterFolded || search != ""
		return filterKey{compact: compact, shown: shown}
	}, func(fk filterKey) {
		if !fk.shown {
			ghostButton(icons.Get("search"), "", locales.PathbarFilterThisFolder, false).
				Label(locales.PathbarFilterFolder).
				OnClick(func() { a.openFilter() })
			return
		}
		// The filter gives way to the breadcrumb: about a third of the bar, 140-240px.
		width := min(240, max(140, a.lay.centerW*0.3))
		// A box the compact bar unfolded keeps its width; the breadcrumb gives way.
		in := searchBoxFit(a.searchSig, &a.searchEl, locales.PathbarFilterFolder, locales.PathbarFilterThisFolder, width, fk.compact, icons.Get("search"), icons.Get("x"))
		if fk.compact && a.filterSig.Peek() != filterFolded {
			in.AutoFocus()
		}
		in.OnChange(func() {
			a.setSearch(a.searchSig.Peek())
			a.rebuildRows()
		})
		in.OnFocus(func(focused bool) {
			if !a.lay.compact {
				return
			}
			if focused {
				a.setFilter(filterHeld)
				return
			}
			if a.searchSig.Peek() == "" {
				a.setFilter(filterFolded)
			}
		})
		// Esc in an empty box gives it up; while the bar is wide the box stays.
		in.OnShortcut(0, ui.KeyEscape, func() {
			if a.lay.compact && a.searchSig.Peek() == "" {
				a.setFilter(filterFolded)
				a.crumbEl.Focus()
			}
		})
	})
}

// deletedToggle is the "Show deleted" switch right of the search box.
func (a *app) deletedToggle() {
	type delKey struct {
		on        bool
		known     bool
		versioned bool
		compact   bool
	}
	ui.DynamicOn(func() delKey {
		sc := a.scopeSig.Get()
		acct := a.accountIDSig.Get()
		known, versioned := false, true
		if st, ok := a.versioningOf(acct, sc.Bucket); ok {
			known, versioned = true, st == "Enabled" || st == "Suspended"
		}
		return delKey{
			on:        a.deletedModeSig.Get(),
			known:     known,
			versioned: versioned,
			compact:   a.layout().compact,
		}
	}, func(dk delKey) {
		// ghostToggle shows the messages as they are said, which MyGo says again
		// as the language changes: only the tooltip shown is said.
		var tip string
		if dk.known && !dk.versioned {
			tip = locales.PathbarNoVersionsTip()
		} else {
			tip = locales.PathbarShowDeletedTip()
		}
		ghostToggle(icons.Get("trash-2"), locales.PathbarShowDeleted(), tip, dk.on, dk.known && !dk.versioned, dk.compact).OnClick(func() {
			a.toggleDeleted()
		})
	})
}
