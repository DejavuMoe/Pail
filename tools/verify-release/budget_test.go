package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeBudget(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "budget.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBudgetCheck(t *testing.T) {
	b := &budget{Targets: map[string]targetBudget{"linux/amd64": {Archive: 1000, Update: 900, Desktop: 3000}}}
	for name, tc := range map[string]struct {
		target  string
		got     sizes
		wantErr []string // all of these must be in the error; none when empty
	}{
		"at the limits":     {"linux/amd64", sizes{1000, 900, 3000}, nil},
		"under the limits":  {"linux/amd64", sizes{10, 10, 10}, nil},
		"archive over":      {"linux/amd64", sizes{1001, 900, 3000}, []string{"linux/amd64", "user archive is 1001 bytes", "0.1% over its budget of 1000"}},
		"update over":       {"linux/amd64", sizes{1000, 990, 3000}, []string{"update archive is 990 bytes", "10.0% over"}},
		"desktop over":      {"linux/amd64", sizes{1000, 900, 3150}, []string{"desktop program is 3150 bytes", "5.0% over"}},
		"all over":          {"linux/amd64", sizes{2000, 1800, 6000}, []string{"user archive", "update archive", "desktop program", "budget.json"}},
		"target not listed": {"linux/arm64", sizes{1, 1, 1}, []string{"linux/arm64", "no size budget"}},
	} {
		err := b.check(tc.target, tc.got)
		if len(tc.wantErr) == 0 {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, want := range tc.wantErr {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q lacks %q", name, err, want)
			}
		}
	}
}

func TestLoadBudgetRejectsLooseFiles(t *testing.T) {
	good := `{"comment":"x","targets":{"linux/amd64":{"archive":1,"update":2,"desktop":3}}}`
	b, err := loadBudget(writeBudget(t, good))
	if err != nil || b.Targets["linux/amd64"] != (targetBudget{1, 2, 3}) {
		t.Fatalf("good budget: %+v, %v", b, err)
	}
	for name, body := range map[string]string{
		"empty":         `{}`,
		"not json":      `archive: 1`,
		"unknown field": `{"targets":{"linux/amd64":{"archive":1,"update":2,"desktop":3,"installer":4}}}`,
		"zero limit":    `{"targets":{"linux/amd64":{"archive":1,"update":0,"desktop":3}}}`,
		"missing limit": `{"targets":{"linux/amd64":{"archive":1,"update":2}}}`,
		"negative":      `{"targets":{"linux/amd64":{"archive":-1,"update":2,"desktop":3}}}`,
	} {
		if _, err := loadBudget(writeBudget(t, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := loadBudget(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("accepted a missing file")
	}
}

// The checked-in budget names every target the release builds, with limits
// that are sizes of a real release and not placeholders.
func TestCheckedInBudgetCoversEveryTarget(t *testing.T) {
	b, err := loadBudget("budget.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range fixtureTargets {
		l, ok := b.Targets[target]
		if !ok {
			t.Errorf("budget.json has no %s", target)
			continue
		}
		// An update archive holds the app alone, so it is not above the
		// user archive's budget; and the program is bigger than its archive.
		if l.Update > l.Archive+(256<<10) || l.Desktop < l.Archive/2 {
			t.Errorf("%s: limits %+v look wrong", target, l)
		}
		if l.Archive < 1<<20 || l.Desktop < 1<<20 {
			t.Errorf("%s: limits %+v are too small for the desktop program", target, l)
		}
	}
	if len(b.Targets) != len(fixtureTargets) {
		t.Errorf("budget.json has %d targets, the release builds %d", len(b.Targets), len(fixtureTargets))
	}
}

func TestDesktopRel(t *testing.T) {
	for osName, want := range map[string]string{
		"windows": "pail-desktop.exe",
		"linux":   "pail-desktop",
		"darwin":  "Pail.app/Contents/MacOS/pail-desktop",
	} {
		if got := desktopRel(osName); got != want {
			t.Errorf("%s: %q, want %q", osName, got, want)
		}
	}
}
