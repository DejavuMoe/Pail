package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestGeneratedCatalogIsCurrent fails when locales/catalog_gen.go no longer
// matches the catalogs: the accessors and the "says ..." comments are
// generated from en.json, so an edit to a catalog without `mygo generate`
// leaves them stale while every other test stays green.
func TestGeneratedCatalogIsCurrent(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go tool not on PATH")
	}
	// The version is the one go.mod pins, as in CI, so the generator cannot
	// drift from the library the app links.
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Version}}", "github.com/egoist/mygo").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	mygo := "github.com/egoist/mygo/cmd/mygo@" + strings.TrimSpace(string(out))
	if b, err := exec.Command("go", "run", mygo, "i18n", "check", "-generated", ".").CombinedOutput(); err != nil {
		t.Fatalf("the catalogs and locales/catalog_gen.go disagree; run `go run %s generate` in cmd/pail-desktop and commit the result:\n%s", mygo, b)
	}
}
