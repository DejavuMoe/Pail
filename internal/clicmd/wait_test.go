package clicmd

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/app"
)

// A task that was printed and that the Service dropped (it retains the last
// 1000 finished) leaves the watcher; the outcome still counts it.
func TestWatcherForgetsPrintedTasksTheServiceDropped(t *testing.T) {
	svc, err := app.New(app.Options{ConfigDir: t.TempDir(), Keyring: app.NewMemoryKeyring()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	var stderr bytes.Buffer
	c := &cli{svc: svc, io: IO{Stderr: &stderr}, g: globals{quiet: true}}
	w := c.watch()
	defer w.close()
	w.id = "g1"
	ev := func(id, group string, st app.Status, removed bool) {
		tk := app.Task{ID: id, GroupID: group, Status: st, Kind: app.KindUpload}
		if st.Finished() {
			tk.Items, tk.ItemsDone, tk.BytesDone = 1, 1, 10
			if st == app.StatusFailed {
				tk.ItemsFailed = 1
			}
		}
		w.onEvent(app.Event{Task: tk, Removed: removed})
	}
	ev("t1", "g1", app.StatusQueued, false)
	ev("t1", "g1", app.StatusSucceeded, false)
	ev("t2", "g1", app.StatusFailed, false)
	ev("t3", "g2", app.StatusSucceeded, false) // another group's
	ev("t1", "g1", app.StatusSucceeded, true)  // dropped before it was printed: kept until then
	if len(w.recs) != 3 {
		t.Fatalf("%d records before the first drain", len(w.recs))
	}
	if w.drain("g1", nil) {
		t.Fatal("drain without a listing reported the end")
	}
	if _, ok := w.recs["t1"]; ok || len(w.recs) != 2 || w.gone.Tasks != 1 {
		t.Fatalf("after the drain: records %d, forgotten %d", len(w.recs), w.gone.Tasks)
	}
	if r := w.recs["t2"]; !r.printed || r.items != nil {
		t.Fatalf("t2: printed=%v items=%v", r.printed, r.items)
	}
	if r := w.recs["t3"]; r.printed || len(w.fresh) != 1 || w.fresh[0] != r {
		t.Fatalf("the other group's task: printed=%v, %d waiting", r.printed, len(w.fresh))
	}
	ev("t2", "g1", app.StatusFailed, true) // printed already: forgotten at once
	ev("t3", "g2", app.StatusSucceeded, true)
	ev("t4", "g1", app.StatusRunning, false)
	if len(w.recs) != 2 || w.gone.Tasks != 2 {
		t.Fatalf("records %d, forgotten %d", len(w.recs), w.gone.Tasks)
	}
	// What collect gave while every record was kept: t1, t2 and t4.
	want := outcome{Tasks: 3, Succeeded: 1, Failed: 1, Bytes: 20, FailedTasks: 1}
	if got := w.collect("g1", false); got != want {
		t.Fatalf("outcome = %+v, want %+v", got, want)
	}
}

// More files than the Service retains: every one is printed once and the
// summary counts them all.
func TestUploadBeyondTaskRetention(t *testing.T) {
	h := newHarness(t)
	const n = 1100
	src := filepath.Join(t.TempDir(), "many")
	for i := 0; i < n; i++ {
		writeFile(t, filepath.Join(src, fmt.Sprintf("d%d", i%7), fmt.Sprintf("f%04d.txt", i)), "x")
	}
	r := h.want(h.run("cp", "-r", src, "s3://bkt/up/", "--json"), exitOK)
	seen := map[string]int{}
	for _, l := range jsonLines(t, r.out) {
		if l["type"] == "item" {
			if l["status"] != string(app.ItemSucceeded) { // JSON decodes it as a plain string
				t.Fatalf("item %v", l)
			}
			seen[l["key"].(string)]++
		}
	}
	if len(seen) != n {
		t.Fatalf("%d different items printed, want %d", len(seen), n)
	}
	for k, c := range seen {
		if c != 1 {
			t.Fatalf("%s printed %d times", k, c)
		}
	}
	sum := lastSummary(t, r.out)
	if sum["succeeded"] != float64(n) || sum["failed"] != float64(0) || sum["bytes"] != float64(n) {
		t.Fatalf("summary %v", sum)
	}
}

// On a terminal the progress line is written while the transfer runs, at most
// once per liveEvery however many events arrive, and cleared at the end.
func TestProgressLineIsThinnedAndCleared(t *testing.T) {
	h := newHarness(t)
	const n = 400
	src := filepath.Join(t.TempDir(), "many")
	for i := 0; i < n; i++ {
		writeFile(t, filepath.Join(src, fmt.Sprintf("f%04d.txt", i)), "x")
	}
	var out, errOut bytes.Buffer
	start := time.Now()
	code := run(context.Background(), []string{"--config-dir", h.dir, "cp", "-r", src, "s3://bkt/up/"},
		IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, StderrTTY: true, Keyring: h.kr})
	elapsed := time.Since(start)
	if code != exitOK {
		t.Fatalf("exit code %d: %s", code, errOut.String())
	}
	const clearLine = "\r\x1b[K"
	lines := strings.Count(errOut.String(), " items, ")
	if lines == 0 {
		t.Fatalf("no progress line was written: %q", errOut.String())
	}
	if most := int(elapsed/liveEvery) + 1; lines > most {
		t.Errorf("%d progress lines in %v, want at most %d", lines, elapsed, most)
	}
	// The line is cleared before the summary, the last thing written.
	last := strings.LastIndex(errOut.String(), clearLine)
	if rest := errOut.String()[last+len(clearLine):]; strings.Contains(rest, " items, ") || !strings.Contains(rest, fmt.Sprint(n)) {
		t.Errorf("after the last clear: %q", rest)
	}
}

func TestDrainWaitsForFreshFinishedSnapshot(t *testing.T) {
	statuses := []app.Status{app.StatusQueued, app.StatusRunning, app.StatusPaused,
		app.StatusSucceeded, app.StatusFailed, app.StatusPartiallyFailed, app.StatusCanceled}
	for i, scan := range statuses {
		for j, file := range statuses {
			listed := []app.Task{
				{ID: "scan", GroupID: "group", Status: scan},
				{ID: "file", GroupID: "group", Status: file},
			}
			for events := range 9 { // for each member: missing, progress, terminal
				w := &watcher{recs: map[string]*rec{}}
				for k, event := range [...]int{events % 3, events / 3} {
					if event != 0 {
						task := listed[k]
						task.Status = app.StatusRunning
						if event == 2 {
							task.Status = app.StatusSucceeded
						}
						w.recs[task.ID] = &rec{task: task, done: event == 2, printed: true}
					}
				}
				want := i >= 3 && j >= 3 && events == 8
				if got := w.drain("group", listed); got != want {
					t.Fatalf("scan=%v file=%v events=%d: drain=%v, want %v", scan, file, events, got, want)
				}
			}
		}
	}
}
