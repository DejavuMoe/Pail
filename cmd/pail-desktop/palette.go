package main

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The command palette: Ctrl/Cmd+K or
// Ctrl/Cmd+Shift+P opens a search box over a list of every command in the
// command table, plus a jump to each bucket. The keyboard drives it (arrows,
// Enter, Escape); the mouse works too.

const (
	paletteW       = 560
	paletteMaxH    = 420
	paletteHeaderH = 48
)

type paletteState struct {
	open   bool
	query  string
	cur    int // the row Enter runs: the keyboard's, or the pointer's once it moved
	scroll *ui.ScrollState
	// ptr is where the pointer last was in the list (relative to the list, which
	// does not scroll); a pointer at rest does not take the cursor back from the
	// keyboard. ptrSeen is false until the first pointer move over the list, so
	// a pointer already over it as the palette opens moves nothing.
	ptr      [2]float32
	ptrSeen  bool
	ptrMoved bool
	hoverIdx int
	// scope is the choice being made ("theme", "lang") after its row was
	// chosen: the list shows only that choice's values. "" is the whole list.
	// toCurrent puts the cursor on the value in use once, as the scope opens.
	scope     string
	toCurrent bool

	querySig *ui.Signal[string]
	scopeSig *ui.Signal[string]
	curSig   *ui.Signal[int]
}

// palEntry is one row of the palette. label is the localized text shown;
// english is searched too, so "upload" finds the command in a Chinese UI;
// group is the group id (commands.go) and heading its localized name; hay is
// everything the query is matched against, lower-cased. icon is the Lucide
// name of the command's icon.
//
// A choice (the theme, the language) is one row while browsing: a picker
// (picker names the choice) that shows the value in use (detail) and opens
// the scope of the values. Each value (choice names its choice) is a row of
// that scope, and of a search, where "dark" finds Theme: Dark at once.
type palEntry struct {
	label, english, group, heading, hay, shortcut, icon string
	enabled, current                                    bool // current: the active choice of a group, shown with a check
	run                                                 func()
	choice, picker, detail                              string
	name                                                string // the accessible name, when not the label
}

// paletteChoices are the choices the palette shows as a picker each.
var paletteChoices = []string{"theme", "lang"}

func (a *app) openPalette() {
	p := &a.pal
	p.open = true
	p.query = ""
	p.scope = ""
	p.cur = 0
	p.toCurrent = false
	p.ptrSeen = false
	p.ptrMoved = false
	p.hoverIdx = -1
	p.scroll = ui.NewScrollState()
	setSig(&p.querySig, "")
	setSig(&p.scopeSig, "")
	setSig(&p.curSig, 0)
	a.setPalOpen(true)
}

// choiceTitle is the name of a choice of the palette ("Theme").
func choiceTitle(m locales.Messages, choice string) string {
	if choice == "lang" {
		return m.SettingsLanguage()
	}
	return m.SettingsTheme()
}

// paletteScoped keeps the rows the palette shows for its scope and query: the
// values of the scope's choice; while browsing, the pickers instead of the
// values; while searching, both.
func paletteScoped(all []palEntry, scope, query string) []palEntry {
	browse := strings.TrimSpace(query) == ""
	var out []palEntry
	for _, e := range all {
		switch {
		case scope != "":
			if e.choice != scope {
				continue
			}
		case browse && e.choice != "":
			continue
		}
		out = append(out, e)
	}
	return out
}

// openPaletteScope shows the values of a choice with the one in use under the
// cursor; scope "" goes back to the whole list.
func (a *app) openPaletteScope(scope string) {
	p := &a.pal
	p.scope = scope
	p.query = ""
	p.toCurrent = scope != ""
	p.ptrMoved = false
	p.hoverIdx = -1
	if p.scroll != nil {
		p.scroll.ScrollTo(0, 0)
	} else {
		p.scroll = ui.NewScrollState()
	}
	setSig(&p.scopeSig, scope)
	setSig(&p.querySig, "")
}

// paletteEntries lists what the palette can run now: the commands of the
// table that apply (a command with a Visible test that fails is left out) and
// a jump to each bucket of the account, in the order of the group headings.
// Commands that cannot run on the current screen are kept, disabled: a
// search finds them dimmed (filterPalette leaves them out while browsing).
func (a *app) paletteEntries() []palEntry {
	m, en := locales.In(i18n.Locale()), locales.In("en")
	var out []palEntry
	// The pickers lead their group, so a search for "theme" puts the choice
	// before its values.
	for _, ch := range paletteChoices {
		e := palEntry{label: choiceTitle(m, ch), english: choiceTitle(en, ch), group: groupView, heading: groupName(m, groupView), enabled: true, picker: ch}
		var words []string
		for _, tag := range appLanguages {
			lm := locales.In(tag)
			words = append(words, choiceTitle(lm, ch), groupName(lm, groupView))
			if ch == "theme" {
				words = append(words, lm.AliasTheme())
			} else {
				words = append(words, lm.AliasLanguage())
			}
		}
		if ch == "theme" {
			e.icon, e.detail = "sun", themeName(m, a.themeMode())
		} else {
			e.icon, e.detail = "globe", m.LanguageFollowSystem()
			if a.lang != "" {
				e.detail = i18n.Autonym(a.lang)
			}
		}
		e.hay = searchText(words...)
		out = append(out, e)
	}
	for i := range a.commands {
		cmd := &a.commands[i]
		if cmd.Visible != nil && !cmd.Visible(a) {
			continue
		}
		id := cmd.ID
		e := palEntry{
			label: strings.TrimSuffix(cmd.text(), "…"), english: strings.TrimSuffix(cmd.english(), "…"),
			group: cmd.Group, heading: groupName(m, cmd.Group),
			shortcut: cmd.hint(), icon: cmd.Icon, enabled: a.enabled(cmd),
			run: func() { a.run(id, "palette") },
		}
		// Every language of the app is searched, so "upload" and "上传" both find
		// the command whichever language is shown.
		words := []string{e.label, e.english, e.heading}
		for _, tag := range appLanguages {
			lm := locales.In(tag)
			words = append(words, cmd.Label(lm), groupName(lm, cmd.Group))
			if cmd.Aliases != nil {
				words = append(words, cmd.Aliases(lm))
			}
		}
		e.hay = searchText(words...)
		if mode, ok := strings.CutPrefix(id, "theme."); ok {
			e.choice, e.current = "theme", a.themeMode() == mode
		}
		if tag, ok := strings.CutPrefix(id, "lang."); ok {
			e.choice, e.current = "lang", a.lang == tag || tag == "system" && a.lang == ""
		}
		out = append(out, e)
	}
	if a.hasAccount() {
		for _, b := range a.buckets {
			name, shown := b.Name, a.bucketLabel(b.Name)
			e := palEntry{
				label: shown, english: shown, name: m.PaletteOpenBucket(shown),
				group: groupBuckets, heading: groupName(m, groupBuckets), icon: "database", enabled: true,
				current: a.tool == "" && a.scope.Bucket == name,
				run:     func() { a.openBucket(name) },
			}
			// "open bucket" in either language and the real name find it too.
			e.hay = searchText(shown, m.PaletteOpenBucket(shown), en.PaletteOpenBucket(shown), e.heading, groupName(en, groupBuckets), b.Region, "browse", name)
			out = append(out, e)
		}
	}
	rank := func(g string) int {
		if i := slices.Index(paletteGroups, g); i >= 0 {
			return i
		}
		return len(paletteGroups)
	}
	slices.SortStableFunc(out, func(x, y palEntry) int { return rank(x.group) - rank(y.group) })
	return out
}

// samePalEntries is the equality of the palette's list: the same rows, saying
// the same. run is left out: a row that says the same runs the same command
// or opens the same bucket, through a closure made anew each time.
func samePalEntries(x, y []palEntry) bool {
	return slices.EqualFunc(x, y, func(p, q palEntry) bool {
		p.run, q.run = nil, nil
		return p.label == q.label && p.english == q.english && p.group == q.group && p.heading == q.heading &&
			p.hay == q.hay && p.shortcut == q.shortcut && p.icon == q.icon && p.enabled == q.enabled &&
			p.current == q.current && p.choice == q.choice && p.picker == q.picker && p.detail == q.detail && p.name == q.name
	})
}

// searchText joins the words a query is matched against.
func searchText(parts ...string) string { return strings.ToLower(strings.Join(parts, " ")) }

// filterPalette keeps the entries that contain every word of query in their
// label (in the shown language or in English), heading or aliases
// (case-insensitive). Better matches come first: a label that starts with the
// query, then one with a word that does, then one that contains it, then the
// rest; among equal ones, what can run now before what cannot. The label of a
// choice ("Theme: Dark") starts with its value as well: "dark" finds the
// theme before the commands that only begin with the word. With no query
// the list keeps its group order and leaves out what cannot run here, as the
// context menu does: a command keeps its place in its group whatever is
// selected, and the list is not padded with dimmed rows. A search still finds
// a command that cannot run, dimmed, so it can be told apart from one that
// does not exist.
func filterPalette(all []palEntry, query string) []palEntry {
	words := strings.Fields(strings.ToLower(query))
	type scored struct {
		e     palEntry
		score int
	}
	var hits []scored
	whole := strings.Join(words, " ")
	for _, e := range all {
		if len(words) == 0 && !e.enabled {
			continue
		}
		s := 0
		if len(words) > 0 {
			ok := true
			for _, w := range words {
				if !strings.Contains(e.hay, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			s = 3
			for _, label := range []string{strings.ToLower(e.label), strings.ToLower(e.english)} {
				switch {
				case strings.HasPrefix(label, whole), strings.HasPrefix(choiceValue(label), whole):
					s = min(s, 0)
				case hasWordPrefix(label, whole):
					s = min(s, 1)
				case strings.Contains(label, whole):
					s = min(s, 2)
				}
			}
		}
		hits = append(hits, scored{e, s})
	}
	slices.SortStableFunc(hits, func(x, y scored) int {
		if x.score != y.score {
			return x.score - y.score
		}
		return b2i(!x.e.enabled) - b2i(!y.e.enabled)
	})
	out := make([]palEntry, len(hits))
	for i, h := range hits {
		out[i] = h.e
	}
	return out
}

// choiceValue is what follows the colon in the label of a choice ("Theme:
// Dark", "主题：深色"), or s itself when it has no colon.
func choiceValue(s string) string {
	for _, sep := range []string{": ", "："} {
		if _, v, ok := strings.Cut(s, sep); ok {
			return v
		}
	}
	return s
}

// hasWordPrefix reports whether a word of s (a run of letters or digits) starts
// with prefix.
func hasWordPrefix(s, prefix string) bool {
	for i, r := range s {
		if i == 0 || !unicode.IsLetter(prevRune(s, i)) && !unicode.IsDigit(prevRune(s, i)) {
			if (unicode.IsLetter(r) || unicode.IsDigit(r)) && strings.HasPrefix(s[i:], prefix) {
				return true
			}
		}
	}
	return false
}

func prevRune(s string, i int) rune {
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return r
}
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// stepPalette moves the cursor by d rows (1 or -1), wrapping round and
// skipping the rows that cannot run; with none that can, it stays.
func stepPalette(entries []palEntry, cur, d int) int {
	n := len(entries)
	for i := 1; i <= n; i++ {
		if j := ((cur+d*i)%n + n) % n; entries[j].enabled {
			return j
		}
	}
	return cur
}

// firstEnabled is the first row that can run, 0 when none can.
func firstEnabled(entries []palEntry) int {
	for i, e := range entries {
		if e.enabled {
			return i
		}
	}
	return 0
}

// runPalette closes the palette and runs the entry on the next frame, after
// the dialog has given the keyboard back, so that a command that opens a
// dialog or takes the focus is not undone by the palette closing.
func (a *app) runPalette(e palEntry) {
	if !e.enabled {
		return
	}
	if e.picker != "" {
		a.openPaletteScope(e.picker)
		return
	}
	a.setPalOpen(false)
	a.post(e.run)
}

func (a *app) paletteDialog() {
	c := ui.Current()
	winSize := c.Size()

	modalLayer("palette", a.palOpenSig, ldScrimSoft, func(backdrop, panel ui.Element) {
		p := &a.pal
		querySig := ensureSig(&p.querySig, p.query)
		scopeSig := ensureSig(&p.scopeSig, p.scope)
		curSig := ensureSig(&p.curSig, p.cur)
		if p.scroll == nil {
			p.scroll = ui.NewScrollState()
		}
		scroll := p.scroll
		p.ptrSeen = false
		p.ptrMoved = false
		p.hoverIdx = -1

		entriesMemo := ui.NewMemoFunc(func() []palEntry {
			a.cmdMemo.Get()
			a.bucketsSig.Get() // the buckets, their aliases and the open one
			a.accountsSig.Get()
			a.accountIDSig.Get()
			a.scopeSig.Get()
			a.toolSig.Get()
			a.themeSig.Get()
			q := querySig.Get()
			sc := scopeSig.Get()
			return filterPalette(paletteScoped(a.paletteEntries(), sc, q), q)
		}, samePalEntries)

		var rowEls []ui.Element
		var inputEl *ui.TextInputElement
		revealOnMount := false

		revealRow := func(idx int) {
			if idx >= 0 && idx < len(rowEls) && rowEls[idx] != (ui.Element{}) {
				rowEls[idx].ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		}

		type filterKey struct {
			query string
			scope string
		}
		ui.Watch(func() filterKey {
			return filterKey{query: querySig.Get(), scope: scopeSig.Get()}
		}, func(v, _ filterKey) {
			p.query = v.query
			p.scope = v.scope
			entries := entriesMemo.Peek()
			nextCur := firstEnabled(entries)
			if p.toCurrent {
				p.toCurrent = false
				revealOnMount = true
				for i, e := range entries {
					if e.current {
						nextCur = i
						break
					}
				}
			}
			if len(entries) == 0 {
				nextCur = 0
			} else {
				nextCur = max(0, min(nextCur, len(entries)-1))
			}
			p.cur = nextCur
			curSig.Set(nextCur)
			scroll.ScrollTo(0, 0)
		})

		move := func(d int) {
			entries := entriesMemo.Peek()
			if len(entries) == 0 {
				return
			}
			p.ptrMoved = false
			next := stepPalette(entries, curSig.Peek(), d)
			p.cur = next
			curSig.Set(next)
			revealRow(next)
		}

		ui.Shortcut(0, ui.KeyDown, func() { move(1) })
		ui.Shortcut(0, ui.KeyUp, func() { move(-1) })
		ui.Shortcut(0, ui.KeyPageDown, func() {
			for range 8 {
				move(1)
			}
		})
		ui.Shortcut(0, ui.KeyPageUp, func() {
			for range 8 {
				move(-1)
			}
		})
		ui.Shortcut(ui.Cmd, ui.KeyK, func() { a.setPalOpen(false) })
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyP, func() { a.setPalOpen(false) })

		backdrop.Style(
			style.Justify(style.Start),
			style.Padding(16),
			style.PaddingTop(func() float32 {
				return max(24, min(96, (winSize.Get().Height-paletteMaxH)/4))
			}),
		)
		sz := winSize.Peek()
		dialogFrame(panel, min(paletteW, sz.Width-32), sz.Height)
		panel.Style(
			style.Width(func() float32 { return min(paletteW, winSize.Get().Width-32) }),
			style.MaxHeight(func() float32 { return min(paletteMaxH, max(240, winSize.Get().Height-96)) }),
		)

		ui.Row().Style(style.Height(paletteHeaderH), style.Padding(0, 16), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return scopeSig.Get() != "" }, func() {
				// Back to the whole list; the arrow stands where the search icon was.
				iconButton(icons.Get("arrow-left"), locales.PaletteBack()).Key("palette-back").Style(style.Margin(0, -5)).OnClick(func() {
					a.openPaletteScope("")
					if inputEl != nil {
						inputEl.Focus()
					}
				})
			}, func() {
				ui.Icon(icons.Get("search")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
			})
			in := ui.TextInputBase(querySig).
				Placeholder(func() string {
					if sc := scopeSig.Get(); sc != "" {
						return choiceTitle(locales.In(i18n.Locale()), sc)
					}
					return locales.PaletteSearch()
				}).
				OnSubmit(func() {
					entries := entriesMemo.Peek()
					cur := curSig.Peek()
					if cur >= 0 && cur < len(entries) {
						a.runPalette(entries[cur])
					}
				})
			inputEl = in
			in.Key("palette-input").
				Label(func() string { return locales.PaletteLabel() }).
				Style(style.FontSize(sizeBody), style.Grow(1), style.MinWidth(0)).
				AutoFocus().
				OnKey(func(ev ui.KeyEvent) bool {
					switch {
					case ev.Key == ui.KeyBackspace && ev.Mods == 0 && !ev.Repeat && scopeSig.Peek() != "" && querySig.Peek() == "":
						a.openPaletteScope("")
						return true
					case ev.Key == ui.KeyDown && ev.Mods == 0:
						move(1)
						return true
					case ev.Key == ui.KeyUp && ev.Mods == 0:
						move(-1)
						return true
					case ev.Key == ui.KeyPageDown && ev.Mods == 0:
						for range 8 {
							move(1)
						}
						return true
					case ev.Key == ui.KeyPageUp && ev.Mods == 0:
						for range 8 {
							move(-1)
						}
						return true
					case ev.Key == ui.KeyK && ev.Mods == ui.Cmd,
						ev.Key == ui.KeyP && ev.Mods == ui.Cmd|ui.Shift:
						a.setPalOpen(false)
						return true
					}
					return false
				})
			inLanguage(func() {
				keycap(locales.PaletteEsc())
			})
		})
		hairline().Style(style.NoShrink(true))

		hasEntries := ui.NewMemo(func() bool { return len(entriesMemo.Get()) > 0 })
		ui.Show(hasEntries, func() {
			list := ui.ScrollView().TrackScroll(scroll).
				Style(style.Shrink(1), style.MinHeight(0)).
				ScrollbarInsets(style.Pad(0, scrollBarInset, 0, 0)).
				KeepFocus()
			// The list does not scroll itself, so the pointer's place in it changes
			// only when the pointer moves: that, and not a row scrolling under a
			// resting pointer, hands the cursor to the row under it.
			list.OnPointerMove(func(x, y float32) {
				if p.ptrSeen && x == p.ptr[0] && y == p.ptr[1] {
					return
				}
				p.ptr = [2]float32{x, y}
				p.ptrSeen = true
				p.ptrMoved = true
				if p.hoverIdx >= 0 {
					entries := entriesMemo.Peek()
					if p.hoverIdx < len(entries) && entries[p.hoverIdx].enabled && curSig.Peek() != p.hoverIdx {
						p.cur = p.hoverIdx
						curSig.Set(p.hoverIdx)
					}
				}
			})
			list.Children(func() {
				ui.Dynamic(func() {
					entries := entriesMemo.Get()
					sc := scopeSig.Get()
					browse := strings.TrimSpace(querySig.Get()) == ""
					rowEls = make([]ui.Element, len(entries))
					ui.Column().Style(style.Padding(4, scrollGutter, 4, 8)).Children(func() {
						for i, e := range entries {
							// Browsing: a section label heads each group (only what can run
							// is listed). Searching ranks across groups, so the group is
							// shown beside the command instead.
							// A choice's own scope has no headings: it is one group.
							if sc == "" && browse && (i == 0 || entries[i-1].group != e.group) {
								paletteLabel(e.heading, i == 0)
							}
							// Beside the label: the value a picker has now, or the group
							// where the list does not show it.
							secondary := e.detail
							if !browse && sc == "" {
								secondary = e.heading
							}
							rowEls[i] = a.paletteRow(e, i, secondary, curSig)
						}
					})
					if revealOnMount {
						revealOnMount = false
						revealRow(curSig.Peek())
					}
				})
			})
		}, func() {
			ui.Text(func() string {
				return locales.PaletteNoMatch()
			}).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.TextMuted), style.Padding(24, 16), style.TextAlign(style.Center), style.NoShrink(true))
		})

		ui.Effect(func() {
			cur := curSig.Get()
			entriesMemo.Get()
			if inputEl != nil {
				if cur >= 0 && cur < len(rowEls) && rowEls[cur] != (ui.Element{}) {
					inputEl.ActiveDescendant(rowEls[cur])
				} else {
					inputEl.ActiveDescendant(ui.Element{})
				}
			}
		})
	})
}

// paletteLabel is a section label of the list, upper case as the sidebar's
// (in English), with 12px of room above unless it is the first.
func paletteLabel(text string, first bool) {
	top := float32(12)
	if first {
		top = 4
	}
	sectionLabel(strings.ToUpper(text)).Style(style.Padding(top, 8, 4, 8), style.NoShrink(true))
}

// paletteRow is one row of the list (see listRow). The cursor row is
// highlighted with ActiveFill whether the keyboard or the pointer put it
// there; an active choice (the current theme or language, the open bucket)
// is checked, which is a different cue. A command that cannot run is dimmed,
// ignores the pointer and does not run.
func (a *app) paletteRow(e palEntry, i int, secondary string, curSig *ui.Signal[int]) ui.Element {
	p := &a.pal
	name := e.label
	if e.name != "" {
		name = e.name
	}
	idx := i
	entry := e
	row := ui.ButtonBase().Key("pal:" + e.group + ":" + e.english).Label(name)
	listRow(row, rowSpec{
		Icon: icons.Get(e.icon), Label: e.label, Secondary: secondary, Shortcut: e.shortcut,
		Checked: e.current, Disabled: !e.enabled,
		HighlightedFn: func() bool { return curSig.Get() == idx && entry.enabled },
		Submenu:       e.picker != "",
	})
	row.OnHover(func(in bool) {
		if in {
			p.hoverIdx = idx
			if p.ptrMoved && entry.enabled && curSig.Peek() != idx {
				p.cur = idx
				curSig.Set(idx)
			}
		} else if p.hoverIdx == idx {
			p.hoverIdx = -1
		}
	})
	row.OnClick(func() {
		if entry.enabled {
			a.runPalette(entry)
		}
	})
	return row
}
