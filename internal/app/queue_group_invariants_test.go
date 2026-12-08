package app

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// groupTally is the counters of one group, as the queue keeps them or as its
// members say they should be.
type groupTally struct {
	files, queued, running, paused, pausable int
	succeeded, skipped, failed, canceled     int
	scans, scansPaused                       int
	retained, dead                           int
	bytesTotal, bytesFinished                int64
	result                                   TaskGroupResult
}

// checkGroupInvariantsLocked recomputes the bookkeeping of every group (and
// of the queues) from the tasks and returns the first drift it finds. The
// live counters (queued, running, paused, pausable, scans, Pending, the
// retained members) must always match. The whole-life counters (files, the
// finished files, bytes, Succeeded / Failed / Canceled) keep counting the
// members that eviction dropped; exact also asks them to match, which holds
// while no evicted member was compacted out of g.members, and otherwise they
// may only be ahead. Caller holds q.mu.
func (s *Service) checkGroupInvariantsLocked(exact bool) error {
	q := &s.q
	// Queues: a task waits in its queue exactly when it is Queued, once; the
	// running counters are the running tasks.
	var running [3]int
	scanning := 0
	queued := map[*task]int{}
	for k := range q.queued {
		for _, t := range q.queued[k] {
			queued[t]++
		}
	}
	for _, t := range q.scans {
		queued[t]++
	}
	for id, t := range q.tasks {
		st := t.pub.Status
		if n := queued[t]; (st == StatusQueued) != (n == 1) || n > 1 || t.inQueue != (n == 1) {
			return fmt.Errorf("task %s is %v, inQueue %v, %d times in a queue", id, st, t.inQueue, n)
		}
		if _, ok := q.runningSet[t]; ok != (st == StatusRunning) {
			return fmt.Errorf("task %s is %v, in runningSet %v", id, st, ok)
		}
		if st == StatusRunning {
			if t.scan {
				scanning++
			} else {
				running[kindIndex(t.pub.Kind)]++
			}
		}
		if t.pub.GroupID == "" {
			if t.grouped {
				return fmt.Errorf("task %s has no group but is grouped", id)
			}
			continue
		}
		if g := q.groups[t.pub.GroupID]; !t.grouped || g == nil || !slices.Contains(g.members, t) {
			return fmt.Errorf("task %s is not a member of its group %s", id, t.pub.GroupID)
		}
	}
	if running != q.running || scanning != q.scanning {
		return fmt.Errorf("running %v / %d scans, counted %v / %d", running, scanning, q.running, q.scanning)
	}
	if n := running[0] + running[1] + running[2] + scanning; len(q.runningSet) != n {
		return fmt.Errorf("runningSet holds %d tasks, %d run", len(q.runningSet), n)
	}
	for id, g := range q.active {
		if q.groups[id] != g {
			return fmt.Errorf("active group %s is not the group of that id", id)
		}
	}
	for id, g := range q.groups {
		var want groupTally
		files := map[*task]struct{}{}
		for _, t := range g.members {
			st := t.pub.Status
			if !t.grouped || t.pub.GroupID != id {
				return fmt.Errorf("group %s holds task %s of group %q", id, t.pub.ID, t.pub.GroupID)
			}
			if t.removed {
				want.dead++
				if !st.Finished() {
					return fmt.Errorf("group %s: unfinished task %s was removed", id, t.pub.ID)
				}
			} else {
				want.retained++
			}
			switch st {
			case StatusQueued, StatusRunning, StatusPaused:
				want.result.Pending++
			case StatusSucceeded:
				if t.file {
					want.result.Succeeded += t.pub.ItemsDone - t.pub.ItemsFailed - t.pub.ItemsSkipped
				}
			case StatusCanceled:
				want.result.Canceled++
			case StatusFailed, StatusPartiallyFailed:
				want.result.Failed++
			default:
				return fmt.Errorf("group %s: task %s has status %d", id, t.pub.ID, st)
			}
			switch {
			case t.scan && t.file:
				return fmt.Errorf("group %s: scan %s counts as a file", id, t.pub.ID)
			case t.scan:
				if !st.Finished() {
					want.scans++
				}
				if st == StatusPaused {
					want.scansPaused++
				}
			case t.file:
				want.files++
				want.bytesTotal += t.counted
				switch st {
				case StatusQueued:
					want.queued++
				case StatusRunning:
					want.running++
					files[t] = struct{}{}
				case StatusPaused:
					want.paused++
				case StatusSucceeded:
					if t.pub.ItemsSkipped > 0 && t.pub.ItemsSkipped == t.pub.ItemsDone {
						want.skipped++
					} else {
						want.succeeded++
					}
				case StatusCanceled:
					want.canceled++
				default:
					want.failed++
				}
				if st.Finished() {
					want.bytesFinished += t.counted
				}
				if t.spec.Saved != nil && (st == StatusQueued || st == StatusRunning) {
					want.pausable++
				}
			}
		}
		got := groupTally{
			files: g.files, queued: g.queued, running: g.running, paused: g.paused, pausable: g.pausable,
			succeeded: g.succeeded, skipped: g.skipped, failed: g.failed, canceled: g.canceled,
			scans: g.scans, scansPaused: g.scansPaused, retained: g.retained, dead: g.dead,
			bytesTotal: g.bytesTotal, bytesFinished: g.bytesFinished, result: g.result,
		}
		type field struct {
			name      string
			got, want int64
			whole     bool // counts evicted members too
		}
		for _, f := range []field{
			{"queued", int64(got.queued), int64(want.queued), false},
			{"running", int64(got.running), int64(want.running), false},
			{"paused", int64(got.paused), int64(want.paused), false},
			{"pausable", int64(got.pausable), int64(want.pausable), false},
			{"scans", int64(got.scans), int64(want.scans), false},
			{"scansPaused", int64(got.scansPaused), int64(want.scansPaused), false},
			{"retained", int64(got.retained), int64(want.retained), false},
			{"dead", int64(got.dead), int64(want.dead), false},
			{"Pending", int64(got.result.Pending), int64(want.result.Pending), false},
			{"files", int64(got.files), int64(want.files), true},
			{"succeeded", int64(got.succeeded), int64(want.succeeded), true},
			{"skipped", int64(got.skipped), int64(want.skipped), true},
			{"failed", int64(got.failed), int64(want.failed), true},
			{"canceled", int64(got.canceled), int64(want.canceled), true},
			{"bytesTotal", got.bytesTotal, want.bytesTotal, true},
			{"bytesFinished", got.bytesFinished, want.bytesFinished, true},
			{"result.Succeeded", int64(got.result.Succeeded), int64(want.result.Succeeded), true},
			{"result.Failed", int64(got.result.Failed), int64(want.result.Failed), true},
			{"result.Canceled", int64(got.result.Canceled), int64(want.result.Canceled), true},
		} {
			if f.got == f.want || (f.whole && !exact && f.got > f.want) {
				continue
			}
			return fmt.Errorf("group %s: %s = %d, its members say %d", id, f.name, f.got, f.want)
		}
		if sum := got.queued + got.running + got.paused + got.succeeded + got.skipped + got.failed + got.canceled; sum != got.files {
			return fmt.Errorf("group %s: %d files, %d in a state", id, got.files, sum)
		}
		if got.bytesFinished > got.bytesTotal || got.scansPaused > got.scans || got.pausable > got.queued+got.running {
			return fmt.Errorf("group %s: inconsistent counters %+v", id, got)
		}
		if len(g.runningSet) != len(files) {
			return fmt.Errorf("group %s: runningSet holds %d files, %d run", id, len(g.runningSet), len(files))
		}
		for t := range files {
			if _, ok := g.runningSet[t]; !ok {
				return fmt.Errorf("group %s: running file %s is not in runningSet", id, t.pub.ID)
			}
		}
		if _, ok := q.active[id]; ok != (got.result.Pending > 0) {
			return fmt.Errorf("group %s: active %v with %d pending", id, ok, got.result.Pending)
		}
		if got.retained == 0 {
			return fmt.Errorf("group %s outlived its last retained member", id)
		}
	}
	return nil
}

// checkGroups fails t on any drift of the group counters.
func checkGroups(t *testing.T, s *Service, exact bool) {
	t.Helper()
	s.q.mu.Lock()
	err := s.checkGroupInvariantsLocked(exact)
	s.q.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

// groupOf returns the counters of group id (false when it was released).
func groupOf(s *Service, id string) (groupTally, bool) {
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	g := s.q.groups[id]
	if g == nil {
		return groupTally{}, false
	}
	return groupTally{
		files: g.files, queued: g.queued, running: g.running, paused: g.paused, pausable: g.pausable,
		succeeded: g.succeeded, skipped: g.skipped, failed: g.failed, canceled: g.canceled,
		scans: g.scans, scansPaused: g.scansPaused, retained: g.retained, dead: g.dead,
		bytesTotal: g.bytesTotal, bytesFinished: g.bytesFinished, result: g.result,
	}, true
}

// ending is how a steered Work ends its run.
type ending struct {
	items []ItemResult
	err   error
}

// steered returns a Work that reports each start on started (when not nil)
// and then ends as the test says on end, or with ctx. A paused task runs it
// again on Resume, and waits for the next ending.
func steered(name string, started chan<- string, end <-chan ending) func(context.Context, *run) error {
	return func(ctx context.Context, r *run) error {
		if started != nil {
			started <- name
		}
		select {
		case e := <-end:
			for _, it := range e.items {
				r.Item(it)
			}
			return e.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// stubborn returns a Work that reports items, then ignores ctx until the test
// sends on end, and only then returns ctx.Err() if ctx ended: a pause or
// cancel lands while the task still runs.
func stubborn(items []ItemResult, end <-chan struct{}) func(context.Context, *run) error {
	return func(ctx context.Context, r *run) error {
		for _, it := range items {
			r.Item(it)
		}
		<-end
		return ctx.Err()
	}
}

func fileSpec(group string, saved bool, work func(context.Context, *run) error) taskSpec {
	spec := taskSpec{Kind: KindUpload, Group: group, SizeHint: 10, Work: work}
	if saved {
		spec.Saved = &savedTransfer{}
	}
	return spec
}

// Every transition of a group's members — submit, run, pause and resume of
// files and of the scan, success, a skipped file, failure, cancel, retry and
// eviction — keeps the group's counters equal to what its members say.
func TestGroupCountersFollowEveryTransition(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 1, 1, 4)
	s.q.mu.Lock()
	s.q.maxFinished = 2 // evicts as the members finish (no compaction: few)
	s.q.mu.Unlock()
	group := s.newGroupID()
	started := make(chan string, 16)
	ends := map[string]chan ending{}
	newEnd := func(name string) chan ending {
		ends[name] = make(chan ending, 1)
		return ends[name]
	}

	scan := s.submit(taskSpec{Kind: KindOther, Group: group, Scan: true, Work: steered("scan", started, newEnd("scan"))})
	if got := <-started; got != "scan" {
		t.Fatalf("started %s", got)
	}
	checkGroups(t, s, true)
	ids := map[string]string{}
	for _, name := range []string{"a", "b", "c"} {
		ids[name] = s.submit(fileSpec(group, true, steered(name, started, newEnd(name))))
		checkGroups(t, s, true)
	}
	other := s.submit(taskSpec{Kind: KindOther, Group: group, Work: steered("other", started, newEnd("other"))})
	for range 2 {
		<-started // a and other
	}
	checkGroups(t, s, true)
	if g, _ := groupOf(s, group); g.files != 3 || g.running != 1 || g.queued != 2 || g.pausable != 3 || g.scans != 1 || g.result.Pending != 5 {
		t.Fatalf("submitted: %+v", g)
	}

	// Pausing the group pauses the scan and every file; the other member runs on.
	if err := s.PauseGroup(group); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	eventually(t, "the group paused", func() bool {
		g, _ := groupOf(s, group)
		return g.paused == 3 && g.scansPaused == 1
	})
	checkGroups(t, s, true)
	if g, _ := groupOf(s, group); g.pausable != 0 || g.running != 0 || g.queued != 0 {
		t.Fatalf("paused: %+v", g)
	}
	if err := s.ResumeGroup(group); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	for range 2 {
		<-started // the scan and a again
	}
	checkGroups(t, s, true)

	// a skips its only item, b fails, c is canceled as it runs.
	ends["a"] <- ending{items: []ItemResult{{Key: "a", Status: ItemSkipped}}}
	wait(t, s, ids["a"])
	checkGroups(t, s, true)
	<-started // b
	ends["b"] <- ending{err: errors.New("boom")}
	wait(t, s, ids["b"])
	checkGroups(t, s, true)
	<-started // c
	if err := s.Cancel(ids["c"]); err != nil {
		t.Fatal(err)
	}
	wait(t, s, ids["c"])
	checkGroups(t, s, true)

	// Retrying b submits a new file into the same group.
	b2, err := s.Retry(ids["b"])
	if err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	<-started // b again
	ends["b"] <- ending{items: []ItemResult{{Key: "b", Status: ItemSucceeded}}}
	wait(t, s, b2)
	checkGroups(t, s, true)
	ends["other"] <- ending{}
	ends["scan"] <- ending{}
	wait(t, s, other)
	wait(t, s, scan)
	checkGroups(t, s, true)

	g, ok := groupOf(s, group)
	want := groupTally{files: 4, succeeded: 1, skipped: 1, failed: 1, canceled: 1, retained: 2, dead: 4,
		bytesTotal: 40, bytesFinished: 40, result: TaskGroupResult{Succeeded: 1, Failed: 1, Canceled: 1}}
	if !ok || g != want {
		t.Fatalf("finished: %+v, want %+v", g, want)
	}
	s.ClearFinished()
	checkGroups(t, s, true)
	if _, ok := groupOf(s, group); ok {
		t.Fatal("the group outlived its members")
	}
}

// A pause that lands while a file still runs: Resume before it stopped queues
// it again as soon as it is paused; a file that already reported items is
// canceled rather than paused. A partial failure counts as failed.
func TestGroupCountersPauseWhileRunning(t *testing.T) {
	s := newTestService(t, nil)
	group := s.newGroupID()

	// Paused and resumed before the Work returned.
	release := make(chan struct{})
	var runs int
	resumed := s.submit(fileSpec(group, true, func(ctx context.Context, r *run) error {
		runs++
		if runs == 1 {
			<-release
			return ctx.Err()
		}
		r.Item(ItemResult{Key: "x", Status: ItemSucceeded})
		r.Item(ItemResult{Key: "y", Status: ItemFailed})
		return nil
	}))
	eventually(t, "running", func() bool { return statusOf(t, s, resumed) == StatusRunning })
	if err := s.Pause(resumed); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	if err := s.Resume(resumed); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	close(release)
	if tk := wait(t, s, resumed); tk.Status != StatusPartiallyFailed {
		t.Fatalf("%+v", tk)
	}
	checkGroups(t, s, true)

	// Paused after it reported an item: canceled.
	end := make(chan struct{})
	itemized := s.submit(fileSpec(group, true, stubborn([]ItemResult{{Key: "z", Status: ItemSucceeded}}, end)))
	eventually(t, "the item", func() bool { tk, _ := taskByID(s, itemized); return tk.ItemsDone == 1 })
	if err := s.Pause(itemized); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	close(end)
	if tk := wait(t, s, itemized); tk.Status != StatusCanceled {
		t.Fatalf("%+v", tk)
	}
	checkGroups(t, s, true)
	if g, _ := groupOf(s, group); g.failed != 1 || g.canceled != 1 || g.files != 2 || g.result != (TaskGroupResult{Succeeded: 0, Failed: 1, Canceled: 1}) {
		t.Fatalf("%+v", g)
	}
}

// Files submitted into a paused group start paused (pausable ones) or run;
// into a canceled group, or after Shutdown, they end canceled at once. Shutdown
// cancels the queued, paused and running members alike.
func TestGroupCountersSubmitIntoPausedCanceledAndClosedGroups(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 1, 1, 4)
	group := s.newGroupID()
	started := make(chan string, 8)
	scanEnd := make(chan ending, 1)
	s.submit(taskSpec{Kind: KindOther, Group: group, Scan: true, Work: steered("scan", started, scanEnd)})
	<-started
	if err := s.PauseGroup(group); err != nil {
		t.Fatal(err)
	}
	pausedFile := s.submit(fileSpec(group, true, okWork))
	plain := s.submit(fileSpec(group, false, okWork))
	checkGroups(t, s, true)
	if st := statusOf(t, s, pausedFile); st != StatusPaused {
		t.Fatalf("a pausable file submitted into a paused group is %v", st)
	}
	wait(t, s, plain)
	checkGroups(t, s, true)
	if err := s.CancelGroup(group); err != nil {
		t.Fatal(err)
	}
	late := s.submit(fileSpec(group, true, okWork))
	if tk := wait(t, s, late); tk.Status != StatusCanceled {
		t.Fatalf("%+v", tk)
	}
	eventually(t, "the group canceled", func() bool { g, _ := groupOf(s, group); return g.result.Pending == 0 })
	checkGroups(t, s, true)

	// Shutdown with a running, a queued and a paused file.
	other := s.newGroupID()
	end := make(chan ending, 1)
	running := s.submit(fileSpec(other, true, steered("running", started, end)))
	<-started
	queued := s.submit(fileSpec(other, true, okWork))
	paused := s.submit(fileSpec(other, true, okWork))
	if err := s.Pause(paused); err != nil {
		t.Fatal(err)
	}
	checkGroups(t, s, true)
	if err := s.Shutdown(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{running, queued, paused} {
		if st := statusOf(t, s, id); st != StatusCanceled {
			t.Fatalf("%s is %v after shutdown", id, st)
		}
	}
	checkGroups(t, s, true)
	closed := s.submit(fileSpec(other, true, okWork))
	if st := statusOf(t, s, closed); st != StatusCanceled {
		t.Fatalf("submitted after shutdown: %v", st)
	}
	checkGroups(t, s, true)
	if g, _ := groupOf(s, other); g.canceled != 4 || g.files != 4 || g.result != (TaskGroupResult{Canceled: 4}) {
		t.Fatalf("%+v", g)
	}
}

// A scan is not a file of its group whatever its kind: it used to be counted
// in files (and its items in Succeeded) while count kept it out of every file
// state, so files was ahead of the states for the group's whole life.
func TestGroupScanIsNeverAFile(t *testing.T) {
	s := newTestService(t, nil)
	group := s.newGroupID()
	scan := s.submit(taskSpec{Kind: KindUpload, Group: group, Scan: true, Work: func(_ context.Context, r *run) error {
		r.Item(ItemResult{Key: "k", Status: ItemSucceeded})
		return nil
	}})
	checkGroups(t, s, true)
	wait(t, s, scan)
	checkGroups(t, s, true)
	if g, _ := groupOf(s, group); g.files != 0 || g.result != (TaskGroupResult{}) {
		t.Fatalf("%+v", g)
	}
}

// Finished members evicted and compacted out of the group stay counted.
func TestGroupCountersSurviveCompaction(t *testing.T) {
	s := newTestService(t, nil)
	s.q.mu.Lock()
	s.q.maxFinished = 1
	s.q.mu.Unlock()
	group := s.newGroupID()
	scanEnd := make(chan ending, 1)
	started := make(chan string, 1)
	scan := s.submit(taskSpec{Kind: KindOther, Group: group, Scan: true, Work: steered("scan", started, scanEnd)})
	<-started
	const n = 80
	for i := range n {
		id := s.submit(fileSpec(group, true, func(_ context.Context, r *run) error {
			r.Item(ItemResult{Key: fmt.Sprint(i), Status: ItemSucceeded})
			return nil
		}))
		wait(t, s, id)
		checkGroups(t, s, false)
	}
	g, _ := groupOf(s, group)
	s.q.mu.Lock()
	members := len(s.q.groups[group].members)
	s.q.mu.Unlock()
	if members > n/2 {
		t.Fatalf("%d members kept: no compaction", members)
	}
	if g.files != n || g.succeeded != n || g.result != (TaskGroupResult{Pending: 1, Succeeded: n}) || g.bytesTotal != 10*n || g.bytesFinished != 10*n {
		t.Fatalf("after compaction: %+v", g)
	}
	scanEnd <- ending{}
	wait(t, s, scan)
	checkGroups(t, s, false)
}

// Random operations on three groups, the counters checked after every one:
// whatever the interleaving with the running Work, the counters never drift.
func TestGroupCountersUnderRandomOperations(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 2, 2, 2)
	rng := rand.New(rand.NewPCG(1, 2))
	groups := []string{s.newGroupID(), s.newGroupID(), s.newGroupID()}
	var ids []string
	ends := map[string]chan ending{}
	retryable := func(failed []ItemResult) (taskSpec, bool) {
		end := make(chan ending, 1)
		return taskSpec{Kind: KindUpload, Saved: &savedTransfer{}, Work: steered("", nil, end)}, true
	}
	outcome := func() ending {
		switch rng.IntN(5) {
		case 0:
			return ending{err: errors.New("boom")}
		case 1:
			return ending{items: []ItemResult{{Key: "k", Status: ItemSkipped}}}
		case 2:
			return ending{items: []ItemResult{{Key: "k", Status: ItemSucceeded}, {Key: "l", Status: ItemFailed}}}
		}
		return ending{items: []ItemResult{{Key: "k", Status: ItemSucceeded}}}
	}
	send := func(ch chan ending, e ending) {
		select {
		case ch <- e:
		default:
		}
	}
	for range 400 {
		g := groups[rng.IntN(len(groups))]
		var id string
		if len(ids) > 0 {
			id = ids[rng.IntN(len(ids))]
		}
		switch op := rng.IntN(13); {
		case op < 3 || id == "":
			end := make(chan ending, 1)
			spec := fileSpec(g, rng.IntN(4) > 0, steered("", nil, end))
			spec.Retry = retryable
			if rng.IntN(8) == 0 {
				spec = taskSpec{Kind: KindOther, Group: g, Scan: true, RetryEmpty: true, Retry: retryable, Work: steered("", nil, end)}
			}
			id = s.submit(spec)
			ids = append(ids, id)
			ends[id] = end
		case op < 6:
			send(ends[id], outcome())
		case op == 6:
			_ = s.Pause(id)
		case op == 7:
			_ = s.Resume(id)
		case op == 8:
			if rng.IntN(2) == 0 {
				_ = s.PauseGroup(g)
			} else {
				_ = s.ResumeGroup(g)
			}
		case op == 9:
			if rng.IntN(3) == 0 {
				_ = s.CancelGroup(g)
			} else {
				_ = s.Cancel(id)
			}
		case op == 10:
			if next, err := s.Retry(id); err == nil {
				ids = append(ids, next)
				ends[next] = make(chan ending, 1) // its Work waits on a channel of its own: ctx ends it
			}
		case op == 11:
			if rng.IntN(2) == 0 {
				s.PauseAll()
			} else {
				s.ResumeAll()
			}
		default:
			s.ClearFinished()
		}
		checkGroups(t, s, false)
	}
	// Everything ends: resumed, its Work told to finish, or canceled.
	s.ResumeAll()
	for _, id := range ids {
		send(ends[id], ending{})
	}
	for _, g := range groups {
		_ = s.CancelGroup(g)
	}
	for _, id := range ids {
		if _, ok := taskByID(s, id); ok {
			wait(t, s, id)
		}
	}
	checkGroups(t, s, false)
	for _, g := range groups {
		if tally, ok := groupOf(s, g); ok && (tally.result.Pending != 0 || tally.queued+tally.running+tally.paused+tally.scans != 0) {
			t.Fatalf("group %s still has unfinished members: %+v", g, tally)
		}
	}
}

// Retry of a task that is not finished reports its status read under q.mu:
// it read it after unlocking, racing with the Work that finishes the task
// (go test -race).
func TestRetryOfAnUnfinishedTaskReadsItsStatusUnderTheLock(t *testing.T) {
	s := newTestService(t, nil)
	for range 50 {
		gate := make(chan struct{})
		id := s.submit(taskSpec{Kind: KindOther, Work: func(context.Context, *run) error { <-gate; return nil }})
		eventually(t, "running", func() bool { return statusOf(t, s, id) == StatusRunning })
		close(gate)
		if _, err := s.Retry(id); err == nil {
			t.Fatal("retried a task that did not fail")
		}
		wait(t, s, id)
	}
}
