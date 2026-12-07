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
		a.langRev.Get()
		return locales.PathbarPath()
	}).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(2), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Get("database")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.Margin(0, 4, 0, 4))
			ui.Dynamic(func() {
				sc := a.scopeSig.Get()
				a.navRev.Get()
				a.langRev.Get()
				parts := splitPrefix(sc.Prefix)
				// The first crumb is the bucket, or the folder the account names for it:
				// the key may not see what is above, so that is not offered.
				home := len(splitPrefix(a.homeFolder()))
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
							if a.mg.del.on || a.objOps.flat {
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
			ui.Show(func() bool {
				a.listingRev.Get()
				return a.loadingSig.Get() && len(a.raw) > 0
			}, func() {
				ui.Spinner().Style(s.Width(14), s.Height(14), s.Margin(0, 6, 0, 6))
			})
		})
		a.folderFilter()
		a.flatToggle()
		a.deletedToggle()
	})
}

// pathFilter remembers how the folder filter of a compact path bar is doing.
// While the bar is wide the filter is always a box and this stays at rest.
type pathFilter struct {
	open    bool // the box was asked for (the icon, Ctrl+F) and has not been given up
	seen    bool // it has held the keyboard since: losing it again, empty, closes it
	want    int  // kept for state parity
	closing bool // Esc folded it: stay folded until the keyboard leaves it
}

// openFilter is the filter command: it shows the filter box, also when the
// compact path bar had folded it into an icon, and gives it the keyboard.
func (a *app) openFilter() {
	a.filter = pathFilter{open: true}
	bumpRev(a.listingRev)
	ui.Flush()
	a.searchEl.Focus()
}

// folderFilter is the filter of the folder on the right of the path bar: a
// search box, or, in a compact bar, a 28px icon button that unfolds it.
func (a *app) folderFilter() {
	// Widening past the compact breakpoint always restores the box and clears
	// transient compact-bar state.
	ui.Watch(func() bool { return a.layout().compact }, func(compact, _ bool) {
		if !compact && a.filter != (pathFilter{}) {
			a.filter = pathFilter{}
			bumpRev(a.listingRev)
		}
	})
	type filterKey struct {
		compact bool
		shown   bool
		lang    uint64
	}
	ui.DynamicOn(func() filterKey {
		compact := a.layout().compact
		a.listingRev.Get()
		search := a.searchSig.Get()
		shown := !compact || a.filter.open || search != ""
		return filterKey{
			compact: compact,
			shown:   shown,
			lang:    a.langRev.Get(),
		}
	}, func(fk filterKey) {
		if !fk.shown {
			ghostButton(icons.Get("search"), "", locales.PathbarFilterThisFolder(), false).
				Label(locales.PathbarFilterFolder()).
				OnClick(func() { a.openFilter() })
			return
		}
		// The filter gives way to the breadcrumb: about a third of the bar, 140-240px.
		width := min(240, max(140, a.lay.centerW*0.3))
		// A box the compact bar unfolded keeps its width; the breadcrumb gives way.
		in := searchBoxFit(a.searchSig, &a.searchEl, locales.PathbarFilterFolder(), locales.PathbarFilterThisFolder(), width, fk.compact, icons.Get("search"), icons.Get("x"))
		if fk.compact && a.filter.open {
			in.AutoFocus()
		}
		in.OnChange(func() {
			a.search = a.searchSig.Peek()
			a.rebuildRows()
		})
		in.OnFocus(func(focused bool) {
			if !a.lay.compact {
				return
			}
			if focused {
				a.filter.open, a.filter.seen, a.filter.closing = true, true, false
				return
			}
			if a.filter.closing || a.searchSig.Peek() == "" {
				a.filter = pathFilter{}
				bumpRev(a.listingRev)
			}
		})
		// Esc in an empty box gives it up; while the bar is wide the box stays.
		in.OnShortcut(0, ui.KeyEscape, func() {
			if a.lay.compact && a.searchSig.Peek() == "" {
				a.filter = pathFilter{}
				a.crumbEl.Focus()
				bumpRev(a.listingRev)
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
		lang      uint64
	}
	ui.DynamicOn(func() delKey {
		a.navRev.Get()
		a.headRev.Get()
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
			lang:      a.langRev.Get(),
		}
	}, func(dk delKey) {
		tip := locales.PathbarShowDeletedTip()
		if dk.known && !dk.versioned {
			tip = locales.PathbarNoVersionsTip()
		}
		ghostToggle(icons.Get("trash-2"), locales.PathbarShowDeleted(), tip, dk.on, dk.known && !dk.versioned, dk.compact).OnClick(func() {
			a.toggleDeleted()
		})
	})
}
