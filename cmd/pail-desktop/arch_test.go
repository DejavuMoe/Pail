package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"strings"
	"testing"
)

// This file turns two architecture rules into tests, so a change that breaks
// one fails go test instead of relying on a reader to remember it:
//
//   - reactive state is read and written on the UI goroutine only;
//   - the Selection colour is for selected text, the drag marquee and drop
//     targets, never for a row or a navigation item.

// ---- reactive state stays on the UI goroutine ------------------------------------------

// reactiveCall reports whether call reads or writes MyGo reactive state: the
// methods Peek, Get (no argument) and Set, Update (one argument) of a Signal,
// Memo, Store or Async. The argument counts keep url.Values.Set, header.Set,
// sync.Pool.Get and the like out.
func reactiveCall(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	switch sel.Sel.Name {
	case "Peek", "Get":
		return sel.Sel.Name, len(call.Args) == 0
	case "Set", "Update":
		return sel.Sel.Name, len(call.Args) == 1
	}
	return "", false
}

// calleeName is the name a call is made through: f in f(x), m in x.m(x).
// A type argument list (ui.NewAsync[T]) is looked through.
func calleeName(call *ast.CallExpr) string {
	fun := call.Fun
	for {
		switch f := fun.(type) {
		case *ast.IndexExpr:
			fun = f.X
			continue
		case *ast.IndexListExpr:
			fun = f.X
			continue
		case *ast.SelectorExpr:
			return f.Sel.Name
		case *ast.Ident:
			return f.Name
		}
		return ""
	}
}

// offThreadViolations returns "file:line: x.Peek()" for each reactive call made
// where it does not run on the UI goroutine: in a go func literal, in the work
// closure of a.bg, or in the fetch closure of ui.NewAsync. What those hand back
// to the UI goroutine is exempt: a literal passed to post, postProgress,
// postQuiet or Post, and the func a bg work closure returns.
func offThreadViolations(fset *token.FileSet, f *ast.File) []string {
	var out []string
	var visit func(n ast.Node, off, retUI bool)
	// lit visits the body of a function literal that runs on or off the UI
	// goroutine. retUI marks the literals its own return statements hand back
	// as UI work (the apply func of a.bg).
	lit := func(l *ast.FuncLit, off, retUI bool) { visit(l.Body, off, retUI) }
	visit = func(root ast.Node, off, retUI bool) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				// A closure keeps the thread of the code that made it, and
				// returns nothing to the UI by itself.
				lit(n, off, false)
				return false
			case *ast.GoStmt:
				if l, ok := n.Call.Fun.(*ast.FuncLit); ok {
					lit(l, true, false)
					for _, arg := range n.Call.Args {
						visit(arg, off, retUI)
					}
					return false
				}
			case *ast.ReturnStmt:
				if !retUI {
					return true
				}
				for _, r := range n.Results {
					if l, ok := r.(*ast.FuncLit); ok {
						lit(l, false, false)
					} else {
						visit(r, off, retUI)
					}
				}
				return false
			case *ast.CallExpr:
				// Which of the literal arguments run where.
				mode := func(arg ast.Expr, i int) (litOff, litRetUI, special bool) { return }
				switch calleeName(n) {
				case "post", "Post", "postProgress", "postQuiet":
					mode = func(ast.Expr, int) (bool, bool, bool) { return false, false, true }
				case "bg":
					mode = func(ast.Expr, int) (bool, bool, bool) { return true, true, true }
				case "NewAsync":
					// NewAsync(key, fetch): only the fetch runs off the thread.
					mode = func(_ ast.Expr, i int) (bool, bool, bool) { return true, false, i == 1 }
				}
				if name, ok := reactiveCall(n); ok && off {
					out = append(out, fmt.Sprintf("%s: %s()", fset.Position(n.Pos()), name))
				}
				visit(n.Fun, off, retUI)
				for i, arg := range n.Args {
					if l, ok := arg.(*ast.FuncLit); ok {
						if litOff, litRetUI, special := mode(arg, i); special {
							lit(l, litOff, litRetUI)
							continue
						}
					}
					visit(arg, off, retUI)
				}
				return false
			}
			return true
		})
	}
	for _, d := range f.Decls {
		visit(d, false, false)
	}
	return out
}

func TestArchNoReactiveStateOffUIThread(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	var bad []string
	for _, f := range files {
		bad = append(bad, offThreadViolations(fset, f)...)
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s: reactive state read or written off the UI goroutine; copy what a worker needs into a snapshot before it starts, and apply the result from a.post or the func a.bg returns", b)
	}
}

func TestArchNoReactiveStateOffUIThreadCatchesViolation(t *testing.T) {
	t.Parallel()
	const bad = `package main

func (a *app) f() {
	go func() {
		_ = a.sig.Peek()
	}()
	a.bg(func() func() {
		a.sig.Set(1)
		return func() { a.sig.Set(2) }
	})
	_ = ui.NewAsync(func() any { return a.sig.Get() }, func(ctx context.Context, k any) (int, error) {
		a.store.Update(func(s *state) {})
		return 0, nil
	})
	go func() {
		a.post(func() { a.sig.Set(3) })
		go func() { a.sig.Get() }()
	}()
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "bad.go", bad, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := offThreadViolations(fset, f)
	want := []string{"bad.go:5:", "bad.go:8:", "bad.go:12:", "bad.go:17:"}
	if len(got) != len(want) {
		t.Fatalf("got %d violations %q, want %d at %q", len(got), got, len(want), want)
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Errorf("violation %d = %q, want it at %s", i, got[i], w)
		}
	}
}

// ---- the Selection colour -------------------------------------------------------------

// selectionAllowed lists where the palette Selection colour may be used, as
// "file:function" ("file:*" for a whole file). Selection is for selected text,
// the drag marquee and the drop target; a row, a table or a navigation item
// takes ActiveFill. Add an entry only for another use of those three.
var selectionAllowed = []string{
	"theme.go:*",                   // the palettes and the theme they fill
	"bucket_settings.go:codeTheme", // selected text in the JSON editor
	"objects.go:objects",           // the drop target over the listing
	"objects.go:table",             // the drag marquee over the rows
}

// selectionUses returns the "file:function" and position of each use of the
// palette Selection colour in f: a .Selection selector or a Selection: field
// key. core.Selection, the type of a set of keys, is not the colour.
func selectionUses(fset *token.FileSet, file string, f *ast.File) (funcs []string, at []string) {
	corePkg := ""
	for _, imp := range f.Imports {
		if strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), "/internal/app") {
			corePkg = "app"
			if imp.Name != nil {
				corePkg = imp.Name.Name
			}
		}
	}
	for _, d := range f.Decls {
		fn := "<top>"
		if fd, ok := d.(*ast.FuncDecl); ok {
			fn = fd.Name.Name
		}
		ast.Inspect(d, func(n ast.Node) bool {
			hit := false
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := n.X.(*ast.Ident); ok && n.Sel.Name == "Selection" && corePkg != "" && id.Name == corePkg {
					return true
				}
				hit = n.Sel.Name == "Selection"
			case *ast.KeyValueExpr:
				id, ok := n.Key.(*ast.Ident)
				hit = ok && id.Name == "Selection"
			}
			if hit {
				funcs = append(funcs, file+":"+fn)
				at = append(at, fset.Position(n.Pos()).String())
			}
			return true
		})
	}
	return funcs, at
}

func selectionPermitted(use string) bool {
	file, _, _ := strings.Cut(use, ":")
	return slices.Contains(selectionAllowed, use) || slices.Contains(selectionAllowed, file+":*")
}

func TestArchSelectionColorWhitelist(t *testing.T) {
	t.Parallel()
	fset, files := parseDesktopSources(t)
	used := map[string]bool{}
	for name, f := range files {
		funcs, at := selectionUses(fset, name, f)
		for i, use := range funcs {
			used[use] = true
			if !selectionPermitted(use) {
				t.Errorf("%s: the Selection colour is for selected text, the drag marquee and the drop target; a row, table or navigation item uses ActiveFill (see selectionAllowed)", at[i])
			}
		}
	}
	for _, entry := range selectionAllowed {
		file, _, _ := strings.Cut(entry, ":")
		ok := used[entry]
		if strings.HasSuffix(entry, ":*") {
			for use := range used {
				ok = ok || strings.HasPrefix(use, file+":")
			}
		}
		if !ok {
			t.Errorf("%s no longer uses the Selection colour; update selectionAllowed", entry)
		}
	}
}

func TestArchSelectionColorWhitelistCatchesViolation(t *testing.T) {
	t.Parallel()
	const src = `package main

import core "github.com/DejavuMoe/Pail/internal/app"

func (a *app) sidebarRow(k tokens) {
	_ = k.Selection
}

func (a *app) table(k tokens) {
	_ = k.Selection
}

func (a *app) copyKeys() {
	_ = core.Selection{Keys: nil}
	_ = tokens{Selection: s.Color{}}
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "navrow.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	funcs, _ := selectionUses(fset, "navrow.go", f)
	want := []string{"navrow.go:sidebarRow", "navrow.go:table", "navrow.go:copyKeys"}
	if !slices.Equal(funcs, want) {
		t.Fatalf("uses = %q, want %q (core.Selection is a type, not the colour)", funcs, want)
	}
	var rejected []string
	for _, use := range funcs {
		if !selectionPermitted(use) {
			rejected = append(rejected, use)
		}
	}
	if !slices.Equal(rejected, want) {
		t.Errorf("rejected %q, want all of %q: navrow.go is not on the list", rejected, want)
	}
	if !selectionPermitted("objects.go:table") || !selectionPermitted("theme.go:anything") {
		t.Error("the listed uses must be permitted")
	}
}
