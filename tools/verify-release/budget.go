package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// budget is the most bytes each target of a release may weigh, from the file
// given with -budget (tools/verify-release/budget.json). It catches a build
// that grows by more than its headroom before the release is published.
type budget struct {
	Comment string                  `json:"comment"`
	Targets map[string]targetBudget `json:"targets"`
}

// targetBudget is the limits of one target, in bytes: its user archive, its
// update archive, and the desktop program inside them, as it is unpacked.
type targetBudget struct {
	Archive int64 `json:"archive"`
	Update  int64 `json:"update"`
	Desktop int64 `json:"desktop"`
}

// loadBudget reads a budget file. A file that names an unknown field or a limit
// that is not positive is refused: it would let a size go unchecked.
func loadBudget(path string) (*budget, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var bud budget
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bud); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(bud.Targets) == 0 {
		return nil, fmt.Errorf("%s: no targets", path)
	}
	for target, t := range bud.Targets {
		if t.Archive <= 0 || t.Update <= 0 || t.Desktop <= 0 {
			return nil, fmt.Errorf("%s: %s: every limit must be positive", path, target)
		}
	}
	return &bud, nil
}

// sizes are the measured sizes of a target.
type sizes struct{ archive, update, desktop int64 }

// check reports every size of target that is over its limit. A target with no
// limits fails too: a new target must not go out unchecked.
func (b *budget) check(target string, got sizes) error {
	limit, ok := b.Targets[target]
	if !ok {
		return fmt.Errorf("%s: no size budget; add it to budget.json", target)
	}
	var over []string
	for _, m := range []struct {
		what       string
		got, limit int64
	}{
		{"user archive", got.archive, limit.Archive},
		{"update archive", got.update, limit.Update},
		{"desktop program", got.desktop, limit.Desktop},
	} {
		if m.got > m.limit {
			over = append(over, fmt.Sprintf("the %s is %d bytes, %.1f%% over its budget of %d", m.what, m.got, 100*float64(m.got-m.limit)/float64(m.limit), m.limit))
		}
	}
	if len(over) == 0 {
		return nil
	}
	return fmt.Errorf("%s: %s; fix the growth, or raise the budget in tools/verify-release/budget.json if it is meant", target, strings.Join(over, ", "))
}

// desktopRel is where the archive of an OS holds the desktop program.
func desktopRel(osName string) string {
	switch osName {
	case "windows":
		return "pail-desktop.exe"
	case "darwin":
		return "Pail.app/Contents/MacOS/pail-desktop"
	}
	return "pail-desktop"
}
