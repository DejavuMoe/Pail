package main

import (
	"encoding/json"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var unweighted = weights{DefaultSeconds: 1}

// counts is how many of names each pattern selects; it fails when a name is
// selected by no pattern or by several.
func counts(t *testing.T, patterns, names []string) []int {
	t.Helper()
	got := make([]int, len(patterns))
	for _, name := range names {
		hits := 0
		for i, p := range patterns {
			if regexp.MustCompile(p).MatchString(name) {
				got[i]++
				hits++
			}
		}
		if hits != 1 {
			t.Errorf("%s is in %d shards", name, hits)
		}
	}
	return got
}

func TestDesktopShardsCoverEveryNameExactlyOnce(t *testing.T) {
	names := []string{"TestA", "TestAAgain", "TestB", "FuzzNames", "ExampleApp", "Test中文"}
	output := strings.Join(append(slices.Clone(names), "ok\t"+desktop+"\t0.01s", ""), "\r\n")
	for count, want := range map[int][]int{2: {3, 3}, 3: {2, 2, 2}} {
		patterns, err := desktopShards(output, unweighted, count)
		if err != nil {
			t.Fatal(err)
		}
		if got := counts(t, patterns, names); !slices.Equal(got, want) {
			t.Errorf("%d shards hold %v tests, want %v", count, got, want)
		}
		for _, p := range patterns {
			if regexp.MustCompile(p).MatchString("TestAExtra") {
				t.Errorf("%s selects a longer name", p)
			}
		}
	}
}

func TestWeightsBalanceTheShardsWithoutChangingCoverage(t *testing.T) {
	names := []string{"TestSlow", "TestA", "TestB", "TestMedium", "TestNew", "TestC"}
	w := weights{DefaultSeconds: 1, Seconds: map[string]float64{"TestSlow": 10, "TestMedium": 6, "TestA": 2, "TestGone": 50}}
	patterns, err := desktopShards(strings.Join(names, "\n"), w, 2)
	if err != nil {
		t.Fatal(err)
	}
	counts(t, patterns, names)
	var loads []float64
	for _, p := range patterns {
		load := 0.0
		for _, name := range names {
			if regexp.MustCompile(p).MatchString(name) {
				if v, ok := w.Seconds[name]; ok {
					load += v
				} else {
					load += w.DefaultSeconds
				}
			}
		}
		loads = append(loads, load)
	}
	if !slices.Equal(loads, []float64{11, 10}) || !strings.Contains(patterns[0], "TestSlow") || !strings.Contains(patterns[1], "TestMedium") {
		t.Fatalf("loads %v from %q", loads, patterns)
	}
}

func TestCheckedInWeights(t *testing.T) {
	w, err := readWeights("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Seconds) == 0 {
		t.Fatal("no weights")
	}
	var names []string
	for name := range w.Seconds {
		if !testName.MatchString(name) {
			t.Errorf("%q is not a test name", name)
		}
		names = append(names, name)
	}
	for name, m := range modes {
		if patterns, err := desktopShards(strings.Join(names, "\n"), w, m.shards); err != nil || len(patterns) != m.shards {
			t.Errorf("%s: %d shards, %v", name, len(patterns), err)
		}
	}
}

func TestBadInventoriesAndWeightsFail(t *testing.T) {
	for _, output := range []string{"", "ok\tpackage", "TestA", "TestA\nTestA"} {
		if _, err := desktopShards(output, unweighted, 2); err == nil {
			t.Errorf("accepted the inventory %q", output)
		}
	}
	for _, w := range []weights{
		{DefaultSeconds: math.NaN()},
		{DefaultSeconds: math.Inf(1)},
		{DefaultSeconds: 1, Seconds: map[string]float64{"TestA": -1}},
	} {
		if _, err := desktopShards("TestA\nTestB", w, 2); err == nil {
			t.Errorf("accepted the weights %+v", w)
		}
	}
	var w weights
	if json.Unmarshal([]byte(`{"defaultSeconds": 1, "seconds": {"TestA": "2"}}`), &w) == nil {
		t.Error("accepted a weight that is not a number")
	}
}

func TestWeightsComeFromTopLevelDesktopResults(t *testing.T) {
	event := func(test, action string, elapsed float64, pkg string) string {
		b, _ := json.Marshal(map[string]any{"Package": pkg, "Test": test, "Action": action, "Elapsed": elapsed})
		return string(b)
	}
	output := strings.Join([]string{
		event("TestSlow", "run", 0, desktop), event("TestSlow/sub", "pass", 9, desktop), event("TestSlow", "pass", 3, desktop),
		event("TestFast", "pass", 0.1, desktop), event("TestFaster", "pass", 0.05, desktop), event("TestFailing", "fail", 0.5, desktop),
		event("TestSkipped", "skip", 0, desktop), event("TestOther", "pass", 99, "example.com/other"), "not json", "",
	}, "\n")
	got, err := weightsFromTestJSON(output)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"defaultSeconds\": 0.075,\n  \"seconds\": {\n    \"TestSlow\": 3,\n    \"TestFailing\": 0.5\n  }\n}\n"
	if string(got) != want {
		t.Errorf("weights:\n%s\nwant:\n%s", got, want)
	}
	var w weights
	if err := json.Unmarshal(got, &w); err != nil || w.Seconds["TestSlow"] != 3 {
		t.Errorf("the file does not read back: %+v, %v", w, err)
	}
	if _, err := weightsFromTestJSON(event("TestOther", "pass", 1, "example.com/other")); err == nil {
		t.Error("accepted output without desktop results")
	}
}

func TestCoreKeepsEveryPackageExceptDesktop(t *testing.T) {
	others := []string{desktop + "/icons", "github.com/DejavuMoe/Pail/internal/app", "github.com/DejavuMoe/Pail/tools/site"}
	got, err := corePackages(strings.Join(append([]string{desktop}, others...), "\n") + "\n")
	if err != nil || !slices.Equal(got, others) {
		t.Fatalf("core = %q, %v", got, err)
	}
	for _, output := range []string{"", strings.Join(others, "\n"), desktop} {
		if _, err := corePackages(output); err == nil {
			t.Errorf("accepted the package list %q", output)
		}
	}
}

// The workflow runs the same flags and parts as this tool.
func TestWorkflowMatchesTheShards(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci := strings.ReplaceAll(string(b), "\r\n", "\n")
	// A target without parts runs every package in one job with the same flags.
	for _, want := range []string{
		"go test " + strings.Join(modes["native"].run, " ") + " ./...\n",
		`go run ./tools/testshard native "$TEST_PART"`,
		`go run ./tools/testshard race "$RACE_PART"`,
	} {
		if !strings.Contains(ci, want) {
			t.Errorf("the workflow lacks %q", want)
		}
	}
	race := regexp.MustCompile(`(?m)^ {8}part: \[([^\]]+)\]$`).FindStringSubmatch(ci)
	if race == nil || !slices.Equal(regexp.MustCompile(`,\s*`).Split(race[1], -1), modes["race"].parts()) {
		t.Errorf("race parts %q, want %q", race, modes["race"].parts())
	}
	native := map[string][]string{}
	for _, m := range regexp.MustCompile(`(?m)^ {10}- \{target: ([^,}]+), runner: [^,}]+, part: ([^,}]+)\}$`).FindAllStringSubmatch(ci, -1) {
		native[m[1]] = append(native[m[1]], m[2])
	}
	if len(native) == 0 {
		t.Error("no sharded native targets")
	}
	for target, parts := range native {
		if !slices.Equal(parts, modes["native"].parts()) {
			t.Errorf("%s runs %q, want %q", target, parts, modes["native"].parts())
		}
	}
}

func TestRaceAndNativeDifferOnlyInTheirFlags(t *testing.T) {
	race, native := modes["race"], modes["native"]
	if !slices.Equal(race.run, []string{"-race", "-shuffle=on", "-count=1", "-timeout", "15m"}) || !slices.Contains(race.list, "-race") {
		t.Errorf("race flags %q, list %q", race.run, race.list)
	}
	// Parallel Testers trip the detector on mygo's package-level state.
	if !slices.Equal(race.desktop, []string{"-parallel", "1"}) || len(native.desktop) != 0 {
		t.Errorf("desktop flags %q and %q", race.desktop, native.desktop)
	}
	if !slices.Contains(native.list, "-vet=all") || !slices.Contains(native.run, "-vet=all") {
		t.Errorf("native flags %q, list %q", native.run, native.list)
	}
	if got := native.parts(); !slices.Equal(got, []string{"core", "desktop-1", "desktop-2"}) {
		t.Errorf("native parts %q", got)
	}
	if got := race.parts(); !slices.Equal(got, []string{"core", "desktop-1", "desktop-2", "desktop-3"}) {
		t.Errorf("race parts %q", got)
	}
}
