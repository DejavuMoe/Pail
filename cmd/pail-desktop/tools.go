package main

import (
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolInfo is the title of each tool view: functions, because the language can
// change at runtime. Use toolText to read one.
var toolInfo = map[string]struct{ title, line func() string }{
	"sync":       {locales.ToolsSyncTitle, locales.ToolsSyncLine},
	"cloudfront": {locales.ToolsCloudfrontTitle, locales.ToolsCloudfrontLine},
	"rules":      {locales.ToolsRulesTitle, locales.ToolsRulesLine},
	"mime":       {locales.ToolsMimeTitle, locales.ToolsMimeLine},
	"multipart":  {locales.ToolsMultipartTitle, locales.ToolsMultipartLine},
	"settings":   {locales.ToolsSettingsTitle, locales.ToolsSettingsLine},
}

// toolText is the title and the subtitle line of tool id in the language shown
// now; an unknown tool shows its id.
func toolText(id string) (title, line string) {
	info, ok := toolInfo[id]
	if !ok {
		return id, ""
	}
	return info.title(), info.line()
}

// toolState is the state of the tool views; each part lives in its own file.
type toolState struct {
	active  string // the tool whose state is loaded
	rules   rulesState
	mime    mimeState
	mp      mpState
	cf      cfState
	sync    syncState
	secrets secretsState
	tr      trAuto
}

// toolSync loads the state of the tool that just opened and releases the one
// that closed. It runs from tool and navigation handlers before the reactive
// views observe the change.
func (a *app) toolSync(id string) {
	if a.tl.active == id {
		return
	}
	a.tl.active = id
	switch id {
	case "rules":
		a.rulesEnter()
	case "mime":
		a.mimeEnter()
	case "multipart":
		a.mpEnter()
	case "cloudfront":
		a.cfEnter()
	case "sync":
		a.syncEnter()
	}
}

// toolHeader is the left end of the top bar while a tool is open: a back
// affordance, the tool's icon and its title.
func (a *app) toolHeader() {
	ui.Dynamic(func() {
		tool := a.toolSig.Get()
		scope := a.scopeSig.Get()
		title, _ := toolText(tool)
		cmd := a.cmd("tool." + tool)
		back := locales.ToolsBackToBrowser()
		if scope.Bucket != "" {
			back = locales.ToolsBackTo(a.bucketLabel(scope.Bucket))
		}
		ghostButton(icons.Get("arrow-left"), locales.CommonBack(), back, false).OnClick(func() {
			if a.toolSig.Peek() == "sync" {
				a.syncGuard(a.closeTool)
			} else {
				a.closeTool()
			}
		})
		vline(16).Style(s.Margin(0, 4))
		// The tool's name reads as the current place, as the last breadcrumb of
		// the path bar does: 13px / 600 beside the 13px Back button and the
		// toolbar's 14px icons, not a 15px heading.
		ui.Row().Style(s.Gap(6), s.Padding(0, 4), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			if cmd != nil {
				ui.Icon(icons.Get(cmd.Icon)).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			}
			ui.Text(title).Style(s.FontSize(sizeBody), s.FontWeight(600), s.TextColor(s.Palette.Text), shrinkLine)
		})
	})
}

// toolView replaces the browser in the main area, below the top bar.
func (a *app) toolView() {
	// A tool's own state and reads are the view's: this rebuilds only when the
	// tool changes, and the old tool's reads are cancelled with it.
	ui.DynamicOn(a.toolSig.Get, func(tool string) {
		switch tool {
		case "settings":
			a.settingsView()
		case "rules":
			a.rulesView()
		case "mime":
			a.mimeView()
		case "multipart":
			a.mpView()
		case "cloudfront":
			a.cfView()
		case "sync":
			a.syncView()
		default:
			title, line := toolText(tool)
			emptyBlock("info", title, line, 0)
		}
		a.toolDialogs(tool)
	})
}

// toolDialogs draws the dialogs that belong to the open tool.
func (a *app) toolDialogs(tool string) {
	switch tool {
	case "rules":
		a.secretsDialog()
	case "cloudfront":
		a.invalidateDialog()
	}
}

// refChoices lists the secret references as select options, led by none.
func (a *app) refChoices(none, current string) []choice {
	out := []choice{{"", none}}
	seen := current == ""
	for _, r := range a.svc.SecretRefs() {
		out = append(out, choice{r, r})
		if r == current {
			seen = true
		}
	}
	if !seen {
		out = append(out, choice{current, locales.ToolsMissing(current)})
	}
	return out
}
