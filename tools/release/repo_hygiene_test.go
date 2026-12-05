package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestToolchainPinsAgree(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Skipf("not run from repository: %v", err)
	}
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	modMatch := regexp.MustCompile(`(?m)^go ([0-9]+\.[0-9]+\.[0-9]+)\s*$`).FindSubmatch(goMod)
	if modMatch == nil {
		t.Fatal("could not parse Go version from go.mod")
	}
	wantGo := string(modMatch[1])

	mise, err := os.ReadFile(filepath.Join(root, "mise.toml"))
	if err != nil {
		t.Fatal(err)
	}
	miseMatch := regexp.MustCompile(`(?m)^go\s*=\s*"([^"]+)"`).FindSubmatch(mise)
	if miseMatch == nil || string(miseMatch[1]) != wantGo {
		t.Errorf("mise.toml Go pin = %q, want %q (from go.mod)", miseMatch, wantGo)
	}

	// The website build and the advisory lint use the same builder image.
	wantImg := "image: golang:" + wantGo + "-bookworm@"
	for _, name := range []string{"site.yml", "lint.yml"} {
		woodpecker, err := os.ReadFile(filepath.Join(root, ".woodpecker", name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(woodpecker), wantImg) {
			t.Errorf(".woodpecker/%s missing pinned builder image prefix %q", name, wantImg)
		}
		for i, line := range strings.Split(string(woodpecker), "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "image: golang:"); ok && !strings.HasPrefix("image: golang:"+rest, wantImg) {
				t.Errorf(".woodpecker/%s:%d: Go image %q does not match go.mod %s", name, i+1, strings.TrimSpace(line), wantGo)
			}
		}
	}
}

func TestWorkflowPinsAndSecretsSafety(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Skipf("not run from repository: %v", err)
	}
	shaPin := regexp.MustCompile(`@[0-9a-f]{40}(?:\s+#.*)?$`)
	digestPin := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

	wfFiles, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range wfFiles {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for i, raw := range strings.Split(string(b), "\n") {
			line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
			if strings.Contains(line, "PAIL_EXT_") {
				t.Errorf("%s:%d: CI workflows must never set or reference PAIL_EXT_*", p, i+1)
			}
			if rest, ok := strings.CutPrefix(line, "- uses:"); ok {
				val := strings.TrimSpace(rest)
				if !shaPin.MatchString(val) {
					t.Errorf("%s:%d: action %q must be pinned to a 40-char commit SHA", p, i+1, val)
				}
			} else if rest, ok := strings.CutPrefix(line, "uses:"); ok {
				val := strings.TrimSpace(rest)
				if !shaPin.MatchString(val) {
					t.Errorf("%s:%d: action %q must be pinned to a 40-char commit SHA", p, i+1, val)
				}
			}
		}
	}

	wpFiles, err := filepath.Glob(filepath.Join(root, ".woodpecker", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range wpFiles {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for i, raw := range strings.Split(string(b), "\n") {
			line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
			if strings.Contains(line, "PAIL_EXT_") {
				t.Errorf("%s:%d: Woodpecker pipeline must never set or reference PAIL_EXT_*", p, i+1)
			}
			if rest, ok := strings.CutPrefix(line, "image:"); ok {
				val := strings.TrimSpace(rest)
				if !digestPin.MatchString(val) {
					t.Errorf("%s:%d: container image %q must be pinned by @sha256 digest", p, i+1, val)
				}
			}
		}
	}
}

func TestScriptsNoHardcodedLocalPaths(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Skipf("not run from repository: %v", err)
	}
	badPath := regexp.MustCompile(`[A-Za-z]:\\|/Users/|/home/`)
	err = filepath.WalkDir(filepath.Join(root, "scripts"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch filepath.Ext(d.Name()) {
		case ".sh", ".ps1", ".mjs":
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, raw := range strings.Split(string(b), "\n") {
			line := strings.TrimSuffix(raw, "\r")
			if badPath.MatchString(line) {
				t.Errorf("%s:%d: script contains hardcoded local machine path: %s", p, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestNoDanglingDocReferences fails when a comment, script, pipeline or agent
// guide names a Markdown file that is not in the repository: a pointer to a
// deleted document sends its reader nowhere.
func TestNoDanglingDocReferences(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Skipf("not run from repository: %v", err)
	}
	urlRE := regexp.MustCompile(`[a-z]+://\S+`)
	mdRE := regexp.MustCompile(`[\w./-]*[\w-]\.md\b`)
	// A name without a directory is checked only in Go comments: elsewhere it
	// is as often a file the script writes.
	check := func(rel, text string, bare bool) {
		text = urlRE.ReplaceAllString(text, "")
		for _, loc := range mdRE.FindAllStringIndex(text, -1) {
			if loc[0] > 0 && strings.ContainsRune("*<{}$", rune(text[loc[0]-1])) {
				continue // a pattern such as docs/guide/*.md or README*.md
			}
			ref := strings.TrimLeft(text[loc[0]:loc[1]], "./")
			if !bare && !strings.Contains(ref, "/") {
				continue
			}
			found := false
			for _, base := range []string{root, filepath.Join(root, filepath.Dir(rel))} {
				if _, err := os.Stat(filepath.Join(base, filepath.FromSlash(ref))); err == nil {
					found = true
				}
			}
			if !found {
				t.Errorf("%s names %s, which does not exist", rel, ref)
			}
		}
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "build", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(rel)
		switch {
		case ext == ".go":
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			for _, g := range f.Comments {
				check(rel, g.Text(), true)
			}
			return nil
		case strings.HasSuffix(rel, ".test.mjs"):
			return nil // fixtures name made-up files
		case ext == ".mjs", ext == ".sh", ext == ".ps1", ext == ".yml", ext == ".toml", ext == ".svg", ext == ".tmpl",
			rel == "AGENTS.md", rel == "CONTRIBUTING.md", strings.HasPrefix(rel, "docs/dev/"):
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		check(rel, string(b), false)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
