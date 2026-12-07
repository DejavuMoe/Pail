package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

func parseDesktopSources(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	parsed := make(map[string]*ast.File, len(files))
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed[name] = f
	}
	return fset, parsed
}

func selectorCallName(call *ast.CallExpr) (recvIdent, selName string, ok bool) {
	sel, isSel := call.Fun.(*ast.SelectorExpr)
	if !isSel {
		return "", "", false
	}
	if id, isID := sel.X.(*ast.Ident); isID {
		return id.Name, sel.Sel.Name, true
	}
	return "", sel.Sel.Name, true
}

func TestDesignLintFontWeights(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	allowedWeightNames := map[string]bool{
		"Normal":   true,
		"Medium":   true,
		"Semibold": true,
	}
	for name, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			_, sel, ok := selectorCallName(call)
			if !ok || sel != "FontWeight" || len(call.Args) != 1 {
				return true
			}
			switch arg := call.Args[0].(type) {
			case *ast.BasicLit:
				if arg.Kind != token.INT {
					return true
				}
				w, err := strconv.Atoi(arg.Value)
				if err != nil || (w != 400 && w != 500 && w != 600) {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d: FontWeight(%s) violates 400/500/600 weight scale", name, pos.Line, arg.Value)
				}
			case *ast.SelectorExpr:
				if !allowedWeightNames[arg.Sel.Name] {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d: FontWeight(%s) violates 400/500/600 weight scale", name, pos.Line, arg.Sel.Name)
				}
			}
			return true
		})
	}
}

func TestDesignLintShadowsOnlyInOverlayAndSwitch(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	for name, f := range files {
		if name == "overlay.go" || name == "controls.go" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if _, sel, ok := selectorCallName(call); ok && sel == "Shadow" {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d: Shadow() is allowed only in overlay.go and controls.go", name, pos.Line)
			}
			return true
		})
	}
}

func TestDesignLintNoCustomTooltipBase(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	for name, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, isID := sel.X.(*ast.Ident); isID && id.Name == "ui" && sel.Sel.Name == "TooltipBase" {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d: custom ui.TooltipBase is forbidden; use Element.Tooltip", name, pos.Line)
			}
			return true
		})
	}
}

func TestDesignLintSplitOnlyThroughAppSplit(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	for name, f := range files {
		if name == "layout.go" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, isID := sel.X.(*ast.Ident); isID && id.Name == "ui" &&
				(sel.Sel.Name == "Split" || sel.Sel.Name == "SplitVertical" || sel.Sel.Name == "SplitPercent" || sel.Sel.Name == "SplitVerticalPercent") {
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d: ui.%s must go through (*app).split in layout.go", name, pos.Line, sel.Sel.Name)
			}
			return true
		})
	}
}

func TestDesignLintScrollAreasReserveGutter(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	for name, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var hasScroll, hasInsets bool
			var scrollLine int
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				recv, sel, ok := selectorCallName(call)
				if !ok {
					return true
				}
				if recv == "ui" && (sel == "ScrollView" || sel == "Scroll") {
					hasScroll = true
					scrollLine = fset.Position(call.Pos()).Line
				}
				if sel == "ScrollbarInsets" {
					hasInsets = true
				}
				return true
			})
			if hasScroll && !hasInsets {
				t.Errorf("%s:%d: %s calls ui.ScrollView without ScrollbarInsets", name, scrollLine, fn.Name.Name)
			}
		}
	}
}

func TestDesignLintNoAppSetMenuOutsideMain(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	for name, f := range files {
		if name == "main.go" || name == "tray.go" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if _, sel, ok := selectorCallName(call); ok && sel == "SetMenu" {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d: SetMenu is restricted to main.go and tray.go", name, pos.Line)
			}
			return true
		})
	}
}

func isHardcodedUserCopy(s string) bool {
	if s == "" || s == "Pail" || s == "Esc" {
		return false
	}
	asciiLetters := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			asciiLetters++
		}
	}
	return asciiLetters >= 2
}

func TestDesignLintNoHardcodedUIStrings(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	// Map call name -> argument indices holding user-visible UI strings.
	checkedSelectors := map[string][]int{
		"Tooltip":     {0},
		"Placeholder": {0},
	}
	checkedFuncs := map[string][]int{
		"fieldLabel":          {0},
		"sectionLabel":        {0},
		"sectionTitle":        {0},
		"mutedText":           {0},
		"subtleText":          {0},
		"emptyBlock":          {1, 2}, // arg 0 is icon name
		"emptyLines":          {1, 2}, // arg 0 is icon name
		"primaryButton":       {0},
		"secondaryButton":     {0},
		"dangerButton":        {0},
		"dangerOutlineButton": {0},
		"ghostButton":         {1, 2}, // arg 0 is icon
	}

	for name, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var indices []int
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if id, isID := fn.X.(*ast.Ident); isID && id.Name == "ui" && fn.Sel.Name == "Text" {
					indices = []int{0}
				} else if idx, ok := checkedSelectors[fn.Sel.Name]; ok {
					indices = idx
				}
			case *ast.Ident:
				if idx, ok := checkedFuncs[fn.Name]; ok {
					indices = idx
				}
			}
			for _, idx := range indices {
				if idx >= len(call.Args) {
					continue
				}
				lit, ok := call.Args[idx].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				if isHardcodedUserCopy(val) {
					pos := fset.Position(lit.Pos())
					t.Errorf("%s:%d: hardcoded UI copy %q; move to locales/*.json", name, pos.Line, val)
				}
			}
			return true
		})
	}
}

func TestDesignLintNeutralHierarchy(t *testing.T) {
	t.Parallel()
	for name, k := range map[string]tokens{"paper": lightTokens, "graphite": darkTokens} {
		if !(luminance(k.Sidebar) < luminance(k.Background) && luminance(k.Background) < luminance(k.Surface)) {
			t.Errorf("%s: expected luminance(Sidebar) < luminance(Background) < luminance(Surface), got %.4f, %.4f, %.4f",
				name, luminance(k.Sidebar), luminance(k.Background), luminance(k.Surface))
		}
	}
}

// confirmingFuncs are the functions that open the confirmation dialog. A
// confirmation is for an operation that deletes data or cannot be undone:
// removing an account, a secret, a bucket configuration, versions or
// multipart uploads, a sync that deletes, making an ACL public, switching a
// distribution. Copying, moving, renaming, restoring and uploading do not
// ask. Add a function here only when its operation belongs to the first kind.
var confirmingFuncs = []string{
	"acctform.go:askRemoveAccount",
	"bucket_settings.go:askRemoveCfg",
	"cloudfront_tool.go:cfConfirmToggle",
	"edit_acl.go:chooseCanned",
	"multipart_tool.go:mpAskAbort",
	"secrets_dialog.go:secretAskDelete",
	"sync_tool.go:syncAskDelete",
	"sync_tool.go:syncAskRun",
	"versions_view.go:askDeleteVersions",
}

func TestDesignLintConfirmationsAreListed(t *testing.T) {
	t.Parallel()
	_, files := parseDesktopSources(t)
	var got []string
	for name, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			opens := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.CompositeLit); ok {
					if id, ok := lit.Type.(*ast.Ident); ok && id.Name == "confirmState" && len(lit.Elts) > 0 {
						opens = true
					}
				}
				return !opens
			})
			if opens {
				got = append(got, name+":"+fn.Name.Name)
			}
		}
	}
	slices.Sort(got)
	for _, fn := range got {
		if !slices.Contains(confirmingFuncs, fn) {
			t.Errorf("%s opens a confirmation dialog: confirm only what deletes data or cannot be undone (see confirmingFuncs); a copy, move, rename, restore or upload starts at once", fn)
		}
	}
	for _, fn := range confirmingFuncs {
		if !slices.Contains(got, fn) {
			t.Errorf("%s no longer opens a confirmation dialog; update confirmingFuncs", fn)
		}
	}
}
