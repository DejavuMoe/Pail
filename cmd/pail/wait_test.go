package main

import (
	"testing"

	"github.com/DejavuMoe/Pail/internal/app"
)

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
