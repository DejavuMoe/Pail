package main

import (
	"fmt"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
)

// rowNames says what the rows of the Active tab are, one word each.
func rowNames(rows []trRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		switch r.kind {
		case trGroup:
			out[i] = "group:" + r.g.ID
		case trQueued:
			out[i] = fmt.Sprintf("queued:%s:%d", r.g.ID, r.n)
		case trPaused:
			out[i] = fmt.Sprintf("paused:%s:%d", r.g.ID, r.n)
		default:
			out[i] = r.t.ID
			if r.member {
				out[i] = "member:" + r.t.ID
			}
		}
	}
	return out
}

// The Active tab is cut at maxTaskRows and counts what it leaves out, in the
// same order whether or not the rows beyond the cut are made; the lists are
// filled in place and keep nothing of a longer list they held before.
func TestTransferRowsBeyondTheCut(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	base := time.Unix(1_700_000_000, 0)
	var ts []Task
	var want []string
	// A running group of 60 files with 8 running members and one "queued" line.
	g := core.GroupProgress{ID: "g1", Kind: core.KindUpload, Created: base.Add(-time.Hour), Files: 60, FilesRunning: 8, FilesQueued: 52, Pausable: true}
	want = append(want, "group:g1")
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("m%02d", i)
		ts = append(ts, Task{ID: id, GroupID: "g1", Kind: core.KindUpload, Status: core.StatusRunning, Created: base, Pausable: true})
		want = append(want, "member:"+id)
	}
	want = append(want, "queued:g1:52")
	// 30 running, 40 paused and 400 queued tasks that stand alone, submitted in
	// an order that is not the order shown.
	const running, paused, queued = 30, 40, 400
	add := func(prefix string, n int, st core.Status) {
		for i := n - 1; i >= 0; i-- { // newest first in the list, oldest first on screen
			ts = append(ts, Task{ID: fmt.Sprintf("%s%03d", prefix, i), Kind: core.KindDownload, Status: st, Created: base.Add(time.Duration(i) * time.Second), Pausable: true})
		}
	}
	add("q", queued, core.StatusQueued)
	add("p", paused, core.StatusPaused)
	add("r", running, core.StatusRunning)
	for i := 0; i < running; i++ {
		want = append(want, fmt.Sprintf("r%03d", i))
	}
	for i := 0; i < paused; i++ {
		want = append(want, fmt.Sprintf("p%03d", i))
	}
	for i := 0; i < queued; i++ {
		want = append(want, fmt.Sprintf("q%03d", i))
	}
	// 450 completed and 3 failed ones.
	for i := 0; i < 450; i++ {
		ts = append(ts, Task{ID: fmt.Sprintf("done%03d", i), Kind: core.KindUpload, Status: core.StatusSucceeded, Created: base})
	}
	for i := 0; i < 3; i++ {
		ts = append(ts, Task{ID: fmt.Sprintf("bad%d", i), Kind: core.KindUpload, Status: core.StatusFailed, Created: base})
	}
	check := func(when string) {
		t.Helper()
		v := &h.a.tv
		got := rowNames(v.active)
		if len(got) != maxTaskRows || v.activeMore != len(want)-maxTaskRows {
			t.Fatalf("%s: %d rows and %d more, want %d and %d", when, len(got), v.activeMore, maxTaskRows, len(want)-maxTaskRows)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: row %d is %s, want %s", when, i, got[i], want[i])
			}
		}
		if v.n != [3]int{60 + running + paused + queued, 450, 3} {
			t.Fatalf("%s: tab counts %v", when, v.n)
		}
		if len(v.finished[0]) != maxTaskRows || v.finishedMore[0] != 450-maxTaskRows || v.finished[0][0].ID != "done449" || v.finished[0][maxTaskRows-1].ID != "done250" {
			t.Fatalf("%s: completed tab: %d rows, %d more, first %s", when, len(v.finished[0]), v.finishedMore[0], v.finished[0][0].ID)
		}
		if len(v.finished[1]) != 3 || v.finishedMore[1] != 0 || v.finished[1][0].ID != "bad2" {
			t.Fatalf("%s: failed tab: %d rows, %d more", when, len(v.finished[1]), v.finishedMore[1])
		}
	}
	h.setView(ts, []core.GroupProgress{g})
	check("first build")
	h.a.rebuildTransfers()
	check("built again")

	// A short list after a long one.
	few := []Task{
		{ID: "x1", Kind: core.KindUpload, Status: core.StatusQueued, Created: base},
		{ID: "x2", Kind: core.KindUpload, Status: core.StatusSucceeded, Created: base},
	}
	h.setView(few, nil)
	v := &h.a.tv
	if names := rowNames(v.active); len(names) != 1 || names[0] != "x1" || v.activeMore != 0 {
		t.Fatalf("active %v and %d more", names, v.activeMore)
	}
	if len(v.finished[0]) != 1 || v.finished[0][0].ID != "x2" || v.finishedMore != [2]int{} || len(v.finished[1]) != 0 {
		t.Fatalf("finished %v, more %v", v.finished, v.finishedMore)
	}
	for _, r := range v.active[len(v.active):cap(v.active)] {
		if r != (trRow{}) {
			t.Fatalf("a row of the longer list is still held: %+v", r)
		}
	}
	for _, l := range v.finished {
		for _, tk := range l[len(l):cap(l)] {
			if tk != (Task{}) {
				t.Fatalf("a task of the longer list is still held: %+v", tk)
			}
		}
	}
	// A frame that is drawing the list keeps it through a rebuild that one of
	// its buttons causes.
	drawn := v.active
	h.setView(ts, []core.GroupProgress{g})
	if names := rowNames(drawn); len(names) != 1 || names[0] != "x1" {
		t.Fatalf("the list on screen changed under the frame: %v", names)
	}
	check("the long list again")
}

// What one batch of task events costs the UI thread when the list holds many
// tasks: the finished files of a folder transfer, or queued tasks that each
// stand alone.
func BenchmarkRebuildTransfers(b *testing.B) {
	base := time.Unix(1_700_000_000, 0)
	for _, shape := range []string{"group", "standalone"} {
		for _, n := range []int{1100, 10000} {
			b.Run(fmt.Sprintf("%s/%d", shape, n), func(b *testing.B) {
				a := &app{taskIdx: map[string]int{}}
				for i := 0; i < n; i++ {
					t := Task{ID: fmt.Sprintf("t%06d", i), GroupID: "g1", Kind: core.KindUpload, Status: core.StatusSucceeded, Created: base.Add(time.Duration(i) * time.Second)}
					if shape == "standalone" {
						t.GroupID, t.Status, t.Pausable = "", core.StatusQueued, true
					}
					a.tasks = append(a.tasks, t)
				}
				a.reindexTasks()
				if shape == "group" {
					a.tv.groups = []core.GroupProgress{{ID: "g1", Kind: core.KindUpload, Created: base, Files: n, FilesSucceeded: n}}
				}
				b.ReportAllocs()
				for b.Loop() {
					a.rebuildTransfers()
				}
			})
		}
	}
}

// A batch of task events costs the view no allocation that grows with the
// task list: the lists are filled in place.
func TestRebuildTransfersAllocatesLittle(t *testing.T) {
	h := newHarness(t, "light")
	base := time.Unix(1_700_000_000, 0)
	var ts []Task
	for i := 0; i < 1000; i++ {
		ts = append(ts, Task{ID: fmt.Sprintf("done%04d", i), GroupID: "g1", Kind: core.KindUpload, Status: core.StatusSucceeded, Created: base})
	}
	for i := 0; i < 72; i++ {
		st := core.StatusQueued
		if i < 8 {
			st = core.StatusRunning
		}
		ts = append(ts, Task{ID: fmt.Sprintf("f%02d", i), GroupID: "g1", Kind: core.KindUpload, Status: st, Created: base, Pausable: true})
	}
	g := core.GroupProgress{ID: "g1", Kind: core.KindUpload, Created: base, Files: 5000, FilesRunning: 8, FilesQueued: 64, FilesSucceeded: 1000, Scanning: true, Pausable: true}
	h.setView(ts, []core.GroupProgress{g})
	if n := testing.AllocsPerRun(50, h.a.rebuildTransfers); n > 8 {
		t.Errorf("%v allocations per rebuild of a folder transfer's view", n)
	}
}
