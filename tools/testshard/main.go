// Command testshard runs one part of the test suite, so that slow CI runners
// and the race detector split the work across jobs.
//
//	go run ./tools/testshard <race|native> <core|desktop-N>
//	go run ./tools/testshard weights <go test -json output>
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const desktop = "github.com/DejavuMoe/Pail/cmd/pail-desktop"

// weightsFile is relative to the repository root.
const weightsFile = "tools/testshard/weights.json"

// Tests at or above this many seconds keep their own weight; faster ones
// share the measured average, so ordinary test additions need no update.
const weightThreshold = 0.2

// mode holds the flags shared by every shard of a mode; desktop is added for
// the desktop shards. Under -race the desktop tests run one at a time: mygo
// keeps package-level state (the z-order painters set by ZIndex, the
// frame-stats switch) that one UI thread writes in the app but parallel
// Testers write at once, which the detector reports although no app code
// races. list builds the same test binary that run executes, so the inventory
// and the shard agree. shards is the number of desktop parts: the detector
// makes the race run several times longer, so it takes one more.
type mode struct {
	shards             int
	list, run, desktop []string
}

var modes = map[string]mode{
	"race":   {3, []string{"-race"}, []string{"-race", "-shuffle=on", "-count=1", "-timeout", "15m"}, []string{"-parallel", "1"}},
	"native": {2, []string{"-vet=all"}, []string{"-vet=all", "-shuffle=on", "-count=1", "-timeout", "10m"}, nil},
}

func (m mode) parts() []string {
	parts := []string{"core"}
	for i := range m.shards {
		parts = append(parts, fmt.Sprintf("desktop-%d", i+1))
	}
	return parts
}

// weights are measured test durations. They only balance the shards; the
// discovered inventory decides coverage.
type weights struct {
	DefaultSeconds float64            `json:"defaultSeconds"`
	Seconds        map[string]float64 `json:"seconds"`
}

func (w weights) check() error {
	if !(w.DefaultSeconds >= 0) || math.IsInf(w.DefaultSeconds, 0) {
		return errors.New("invalid defaultSeconds")
	}
	for name, v := range w.Seconds {
		if !(v >= 0) || math.IsInf(v, 0) {
			return fmt.Errorf("invalid weight for %s", name)
		}
	}
	return nil
}

// corePackages is every package of `go list ./...` except the desktop one.
func corePackages(output string) ([]string, error) {
	packages := strings.Fields(output)
	if !slices.Contains(packages, desktop) {
		return nil, errors.New("desktop package missing from go list")
	}
	core := slices.DeleteFunc(packages, func(name string) bool { return name == desktop })
	if len(core) == 0 {
		return nil, errors.New("no remaining packages")
	}
	return core, nil
}

var testName = regexp.MustCompile(`^(Test|Fuzz|Example)\S*$`)

// desktopShards splits the names that `go test -list` printed into count -run
// patterns: heaviest first, each to the lightest shard; ties keep Go's
// discovered order.
func desktopShards(output string, w weights, count int) ([]string, error) {
	if err := w.check(); err != nil {
		return nil, err
	}
	type test struct {
		name   string
		index  int
		weight float64
	}
	var tests []test
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		name := strings.TrimSuffix(line, "\r")
		if !testName.MatchString(name) {
			continue
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate test name %s", name)
		}
		seen[name] = true
		weight, ok := w.Seconds[name]
		if !ok {
			weight = w.DefaultSeconds
		}
		tests = append(tests, test{name, len(tests), weight})
	}
	slices.SortFunc(tests, func(a, b test) int {
		return cmp.Or(cmp.Compare(b.weight, a.weight), cmp.Compare(a.index, b.index))
	})
	loads, shards := make([]float64, count), make([][]test, count)
	for _, t := range tests {
		i := slices.Index(loads, slices.Min(loads))
		loads[i] += t.weight
		shards[i] = append(shards[i], t)
	}
	patterns := make([]string, count)
	for i, shard := range shards {
		if len(shard) == 0 {
			return nil, errors.New("empty desktop shard")
		}
		slices.SortFunc(shard, func(a, b test) int { return cmp.Compare(a.index, b.index) })
		names := make([]string, len(shard))
		for j, t := range shard {
			names[j] = t.name
		}
		patterns[i] = "^(" + strings.Join(names, "|") + ")$"
	}
	return patterns, nil
}

// weightsFromTestJSON converts `go test -json` output for the desktop package
// into the weights file.
func weightsFromTestJSON(text string) ([]byte, error) {
	elapsed := map[string]float64{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Package, Test, Action string
			Elapsed               float64
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, err
		}
		if event.Package == desktop && event.Test != "" && !strings.Contains(event.Test, "/") &&
			(event.Action == "pass" || event.Action == "fail") {
			elapsed[event.Test] = event.Elapsed
		}
	}
	if len(elapsed) == 0 {
		return nil, fmt.Errorf("no %s test results", desktop)
	}
	var heavy []string
	var light, lightCount float64
	for name, v := range elapsed {
		if v >= weightThreshold {
			heavy = append(heavy, name)
		} else {
			light, lightCount = light+v, lightCount+1
		}
	}
	slices.SortFunc(heavy, func(a, b string) int {
		return cmp.Or(cmp.Compare(elapsed[b], elapsed[a]), cmp.Compare(a, b))
	})
	w := weights{Seconds: map[string]float64{}}
	if lightCount > 0 {
		w.DefaultSeconds = math.Round(light/lightCount*1000) / 1000
	}
	// The file lists the slowest test first, which a JSON object of a Go map
	// would not keep.
	var b bytes.Buffer
	fmt.Fprintf(&b, "{\n  \"defaultSeconds\": %v,\n  \"seconds\": {", w.DefaultSeconds)
	for i, name := range heavy {
		w.Seconds[name] = elapsed[name]
		key, _ := json.Marshal(name)
		fmt.Fprintf(&b, "%s\n    %s: %v", strings.Repeat(",", min(i, 1)), key, elapsed[name])
	}
	if len(heavy) > 0 {
		b.WriteString("\n  ")
	}
	b.WriteString("}\n}\n")
	return b.Bytes(), w.check()
}

func readWeights(root string) (weights, error) {
	var w weights
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(weightsFile)))
	if err != nil {
		return w, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return w, fmt.Errorf("%s: %w", weightsFile, err)
	}
	return w, w.check()
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(b), "module github.com/DejavuMoe/Pail\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run inside the Pail repository")
		}
		dir = parent
	}
}

func run(args []string) error {
	const usage = "usage: testshard <race|native> <core|desktop-N>, or testshard weights <go test -json output>"
	if len(args) != 2 {
		return errors.New(usage)
	}
	if args[0] == "weights" {
		text, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		out, err := weightsFromTestJSON(string(text))
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(out)
		return err
	}
	m, ok := modes[args[0]]
	if !ok {
		return errors.New(usage)
	}
	part := slices.Index(m.parts(), args[1])
	if part < 0 {
		return fmt.Errorf("%s; %s has %s", usage, args[0], strings.Join(m.parts(), ", "))
	}
	root, err := findRoot()
	if err != nil {
		return err
	}
	capture := func(args ...string) (string, error) {
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Stderr = root, os.Stderr
		out, err := cmd.Output()
		return string(out), err
	}
	test := append([]string{"test"}, m.run...)
	if part == 0 {
		list, err := capture("list", "./...")
		if err != nil {
			return err
		}
		core, err := corePackages(list)
		if err != nil {
			return err
		}
		test = append(test, core...)
	} else {
		w, err := readWeights(root)
		if err != nil {
			return err
		}
		inventory, err := capture(slices.Concat([]string{"test"}, m.list, []string{"-list", "^(Test|Fuzz|Example)", desktop})...)
		if err != nil {
			return err
		}
		patterns, err := desktopShards(inventory, w, m.shards)
		if err != nil {
			return err
		}
		test = slices.Concat(test, m.desktop, []string{"-run", patterns[part-1], desktop})
	}
	cmd := exec.Command("go", test...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = root, os.Stdout, os.Stderr
	return cmd.Run()
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode()) // go test already printed why
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
