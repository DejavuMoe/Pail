package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// topBar is the 44px row across the top of the main area: the command row of
// the object browser, or the header of a tool view. Empty space in it drags
// the window and a double click maximizes it; it keeps clear of the system
// window buttons at its right end.
func (a *app) topBar() {
	ui.Show(func() bool { return a.toolSig.Get() != "" }, func() {
		a.topBarRow(func() string {
			a.langRev.Get()
			return locales.ToolbarTool()
		}, func() { a.toolHeader() }, func() { a.barRight() })
	}, func() {
		a.topBarRow(func() string {
			a.langRev.Get()
			return locales.ToolbarCommands()
		}, func() { a.toolbarCommands() }, func() { a.barRight() })
	})
}

// topBarRow lays out left, a flexible gap, the panel toggles, the "more" menu
// and the room of the window controls.
func (a *app) topBarRow[L ui.StringValue](label L, left, right func()) {
	c := ui.Current()
	bar := c.TitleBar()
	ui.Row().Style(
		s.Height(topBarH), s.NoShrink(true),
		s.Padding(0, 12, 0, 12),
		s.PaddingRight(func() float32 { return 12 + bar.Get().Right }),
		s.Gap(2), s.MinWidth(0), s.Align(s.Center),
		s.Background(s.Palette.Background),
		s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0),
	).Label(label).DragWindow().Children(func() {
		if left != nil {
			left()
		}
		ui.Spacer()
		right()
	})
}

// toolbarCommands is the left side of the browser's top bar: what always
// applies (Upload, New folder), what is about the listing (folder sizes,
// refresh), and last the commands on a selection or on the clipboard, which
// come and go with them. The group being last, its appearing moves nothing.
func (a *app) toolbarCommands() {
	hasSel := ui.NewMemo(func() bool {
		a.listingRev.Get()
		a.selSet.Len()
		return a.selectedCount() > 0
	})
	hasPaste := ui.NewMemo(func() bool {
		a.cmdRev.Get()
		a.scopeSig.Get()
		return a.mg.clip.has()
	})
	showGroup := ui.NewMemo(func() bool {
		return hasSel.Get() || hasPaste.Get()
	})

	a.uploadMenu()
	a.cmdButton("newfolder", true)
	toolbarGap()
	a.cmdButton("foldersizes", false)
	a.cmdButton("refresh", false)
	ui.Show(showGroup, func() {
		toolbarGap()
		ui.Show(hasSel, func() {
			a.cmdButton("download", true)
			a.cmdButton("copy", false)
			a.cmdButton("cut", false)
		})
		ui.Show(hasPaste, func() {
			a.cmdButton("paste", false)
		})
		ui.Show(hasSel, func() {
			a.cmdButton("rename", false)
			a.cmdButton("delete", false)
		})
	})
}

func toolbarGap() { vline(16).Style(s.Margin(0, 6)) }

// uploadMenu is the Upload button with its file/folder menu.
func (a *app) uploadMenu() {
	type key struct {
		compact bool
		lang    uint64
	}
	ui.DynamicOn(func() key {
		return key{compact: a.layout().tbCompact, lang: a.langRev.Get()}
	}, func(k key) {
		files, folder := a.cmd("upload.files"), a.cmd("upload.folder")
		text := locales.ToolbarUpload()
		if k.compact {
			text = ""
		}
		disabled := func() bool {
			a.cmdRev.Get()
			a.scopeSig.Get()
			a.navRev.Get()
			a.deletedModeSig.Get()
			return !a.enabled(files)
		}
		b := ghostButton(icons.Get(files.Icon), text, files.tooltip(), false).
			Disabled(disabled).
			Label(locales.ToolbarUpload())
		a.buttonMenu(b, "upload", locales.ToolbarUpload(), func(m *menuBuilder) {
			m.Command(a, files.ID, "toolbar")
			m.Command(a, folder.ID, "toolbar")
		})
	})
}

// cmdButton is a ghost toolbar button for a command; icon only unless label.
func (a *app) cmdButton(id string, label bool) {
	cmd := a.cmd(id)
	type key struct {
		visible bool
		named   bool
		lang    uint64
	}
	ui.DynamicOn(func() key {
		vis := true
		if cmd.Visible != nil {
			a.cmdRev.Get()
			a.scopeSig.Get()
			a.listingRev.Get()
			a.deletedModeSig.Get()
			a.selSet.Len()
			vis = cmd.Visible(a)
		}
		return key{
			visible: vis,
			named:   label && !a.layout().tbCompact,
			lang:    a.langRev.Get(),
		}
	}, func(k key) {
		if !k.visible {
			return
		}
		a.commandButton(id, k.named, "toolbar")
	})
}

// commandButton is a ghost button for a command, run from from: its icon,
// and its name unless named is false. A command hidden here (Visible) has
// no button: the zero Element.
func (a *app) commandButton(id string, named bool, from string) ui.Element {
	cmd := a.cmd(id)
	if cmd.Visible != nil && !cmd.Visible(a) {
		return ui.Element{}
	}
	text := ""
	if named {
		text = cmd.text()
	}
	disabled := func() bool {
		a.cmdRev.Get()
		a.scopeSig.Get()
		a.listingRev.Get()
		a.navRev.Get()
		a.deletedModeSig.Get()
		a.selSet.Len()
		return !a.enabled(cmd)
	}
	b := ghostButton(icons.Get(cmd.Icon), text, cmd.tooltip(), false).Disabled(disabled)
	if text == "" {
		b.Label(cmd.text())
	}
	return b.OnClick(func() { a.run(id, from) })
}

// toggleButton is an icon-only panel toggle.
func (a *app) toggleButton(id string, on bool) {
	cmd := a.cmd(id)
	toggleIconButton(icons.Get(cmd.Icon), cmd.text(), cmd.tooltip(), on).OnClick(func() { a.run(id, "toolbar") })
}
