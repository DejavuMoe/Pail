package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"
)

// ---- the task list in submission order ----------------------------------------------------

// tasksBySeq is what Tasks returned before the queue kept its order: the task
// map, sorted.
func tasksBySeq(s *Service) []string {
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	ts := make([]*task, 0, len(s.q.tasks))
	for _, t := range s.q.tasks {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].seq < ts[j].seq })
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = t.pub.ID
	}
	return ids
}

func taskIDs(ts []Task) []string {
	ids := make([]string, len(ts))
	for i, t := range ts {
		ids[i] = t.ID
	}
	return ids
}

// othersIdle waits until no KindOther task is queued or running.
func othersIdle(t *testing.T, s *Service) {
	t.Helper()
	eventually(t, "the other tasks to finish", func() bool {
		s.q.mu.Lock()
		defer s.q.mu.Unlock()
		return s.q.running[KindOther] == 0 && len(s.q.queued[KindOther]) == 0
	})
}

// Tasks stays the task map in submission order through eviction, Clear
// finished, cancels and pauses, and the kept order never holds on to more
// removed tasks than live ones (beyond a small constant).
func TestTasksOrderThroughRemovals(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 1, 1, 4)
	s.q.mu.Lock()
	s.q.maxFinished = 40
	s.q.mu.Unlock()
	check := func(when string) {
		t.Helper()
		othersIdle(t, s) // nothing finishes (and evicts) between the two listings
		if got, want := taskIDs(s.Tasks()), tasksBySeq(s); !slices.Equal(got, want) {
			t.Fatalf("%s: Tasks = %v, want %v", when, got, want)
		}
		s.q.mu.Lock()
		order, dead, live := len(s.q.order), s.q.dead, len(s.q.tasks)
		s.q.mu.Unlock()
		if order-dead != live || dead > max(32, live) {
			t.Fatalf("%s: order holds %d tasks, %d of them removed, for %d live", when, order, dead, live)
		}
	}
	gate := make(chan struct{})
	started := make(chan string, 1)
	blocker := s.submit(taskSpec{Kind: KindUpload, Title: "blocker", Work: gated("blocker", started, gate)})
	<-started
	var queued []string
	for i := 0; i < 300; i++ {
		s.submit(taskSpec{Kind: KindOther, Group: fmt.Sprintf("g%d", i%7), Title: fmt.Sprint(i), Work: okWork})
		if i%10 == 0 { // behind the blocker: stays queued
			queued = append(queued, s.submit(taskSpec{Kind: KindUpload, Title: "q", Saved: &savedTransfer{}, Work: okWork}))
		}
		if i%50 == 49 {
			check(fmt.Sprintf("after %d submits", i+1))
		}
	}
	check("all done")
	if n := len(s.Tasks()); n != 40+len(queued)+1 {
		t.Fatalf("%d tasks listed, want the 40 retained, the %d queued and the blocker", n, len(queued))
	}
	for i, id := range queued {
		switch i % 3 {
		case 0:
			if err := s.Cancel(id); err != nil {
				t.Fatal(err)
			}
		case 1:
			if err := s.Pause(id); err != nil {
				t.Fatal(err)
			}
		}
	}
	check("after cancels and pauses")
	s.ClearFinished()
	check("after ClearFinished")
	s.PauseAll()
	s.ResumeAll()
	check("after PauseAll and ResumeAll")
	close(gate)
	wait(t, s, blocker)
	for i, id := range queued {
		if i%3 != 0 {
			wait(t, s, id)
		}
	}
	s.ClearFinished()
	check("at the end")
	if n := len(s.Tasks()); n != 0 {
		t.Fatalf("%d tasks left", n)
	}
}

// ResumeAll queues the paused tasks again in submission order, not in the
// order they were paused.
func TestResumeAllKeepsSubmissionOrder(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 1, 1, 1)
	gate := make(chan struct{})
	started := make(chan string, 16)
	s.submit(taskSpec{Kind: KindUpload, Title: "blocker", Work: gated("blocker", started, gate)})
	<-started
	var ids []string
	for i := 0; i < 8; i++ {
		ids = append(ids, s.submit(taskSpec{Kind: KindUpload, Title: fmt.Sprint(i), Saved: &savedTransfer{},
			Work: gated(fmt.Sprint(i), started, gate)}))
	}
	for _, i := range []int{5, 1, 7, 3, 0, 6, 2, 4} {
		if err := s.Pause(ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	s.ResumeAll()
	close(gate)
	for i := 0; i < 8; i++ {
		if got := <-started; got != fmt.Sprint(i) {
			t.Fatalf("start %d was task %s", i, got)
		}
	}
}

// Task and TasksOf give what filtering Tasks gives.
func TestTaskAndTasksOfMatchTasks(t *testing.T) {
	s := newTestService(t, nil)
	setLimits(t, s, 1, 1, 2)
	s.q.mu.Lock()
	s.q.maxFinished = 10
	s.q.mu.Unlock()
	gate := make(chan struct{})
	defer close(gate)
	started := make(chan string, 1)
	s.submit(taskSpec{Kind: KindUpload, Title: "blocker", Work: gated("blocker", started, gate)})
	<-started
	var alone string
	var done []string
	for i := 0; i < 60; i++ {
		group := []string{"ga", "gb", ""}[i%3]
		if i%2 == 0 {
			id := s.submit(taskSpec{Kind: KindOther, Group: group, Title: fmt.Sprint(i), Work: okWork})
			done = append(done, id)
		} else {
			id := s.submit(taskSpec{Kind: KindUpload, Group: group, Title: fmt.Sprint(i), Work: okWork})
			if group == "" {
				alone = id
			}
		}
	}
	othersIdle(t, s)
	all := s.Tasks()
	for _, id := range []string{"ga", "gb", alone, done[len(done)-1], done[0], "nothing"} {
		var want []string
		for _, tk := range all {
			if tk.ID == id || tk.GroupID == id {
				want = append(want, tk.ID)
			}
		}
		got := s.TasksOf(id)
		if !slices.Equal(taskIDs(got), want) {
			t.Errorf("TasksOf(%q) = %v, want %v", id, taskIDs(got), want)
		}
		if (got == nil) != (len(want) == 0) {
			t.Errorf("TasksOf(%q): nil=%v for %d tasks", id, got == nil, len(want))
		}
	}
	for _, tk := range all {
		got, ok := s.Task(tk.ID)
		if !ok || got.ID != tk.ID || got.Status != tk.Status || got.GroupID != tk.GroupID || got.Title != tk.Title {
			t.Errorf("Task(%q) = %+v, %v; listed as %+v", tk.ID, got, ok, tk)
		}
	}
	// Which of the finished ones were evicted depends on the order they
	// finished in: the listing says.
	evicted := 0
	for _, id := range done {
		if slices.ContainsFunc(all, func(tk Task) bool { return tk.ID == id }) {
			continue
		}
		evicted++
		if _, ok := s.Task(id); ok {
			t.Errorf("Task finds the evicted %s", id)
		}
		if got := s.TasksOf(id); got != nil {
			t.Errorf("TasksOf finds the evicted %s: %v", id, taskIDs(got))
		}
	}
	if evicted != len(done)-10 {
		t.Errorf("%d tasks were evicted, want %d", evicted, len(done)-10)
	}
	if _, ok := s.Task("ga"); ok {
		t.Error("Task finds a group")
	}
}

// ---- the event buffer -------------------------------------------------------------------------

// busWaiting is the number of events sent and not yet handed to the dispatcher.
func busWaiting(b *eventBus) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.buf) - b.head
}

// A subscriber that falls behind by more than the buffer compacts at gets the
// events in the order of the slots they were sent to: a progress event
// replaces the undelivered one of its task where that one waits, a final
// event takes that slot over, and a removal always has a slot of its own.
func TestEventBusBacklogOrderAndCoalescing(t *testing.T) {
	b := newEventBus()
	defer b.close(context.Background())
	var mu sync.Mutex
	var got []string
	hold := make(chan struct{})
	name := func(e Event) string {
		return fmt.Sprintf("%s %v %d removed=%v", e.Task.ID, e.Task.Status, e.Task.BytesDone, e.Removed)
	}
	b.subscribe(func(e Event) {
		<-hold
		mu.Lock()
		got = append(got, name(e))
		mu.Unlock()
	})
	const n = 3 * busCompactAt
	ev := func(i int, st Status, bytes int64, removed bool) Event {
		return Event{Task: Task{ID: fmt.Sprintf("t%d", i), Status: st, BytesDone: bytes}, Removed: removed}
	}
	var want []string
	for i := 0; i < n; i++ {
		b.send(ev(i, StatusQueued, 0, false), false)
	}
	// The subscriber takes the first half; the dispatcher then holds the next
	// event, which nothing can replace any more.
	half := n / 2
	for i := 0; i <= half; i++ {
		want = append(want, name(ev(i, StatusQueued, 0, false)))
	}
	for i := 0; i < half; i++ {
		hold <- struct{}{}
	}
	eventually(t, "the dispatcher to hold the next event", func() bool { return busWaiting(b) == n-half-1 })
	// Two reports per task: for the tasks still waiting they replace the queued
	// event in its slot; the others get a new slot at the end. Then every third
	// task ends, in the slot of its report, and is removed.
	for i := 0; i < n; i++ {
		b.send(ev(i, StatusRunning, 1, false), false)
		b.send(ev(i, StatusRunning, 2, false), false)
	}
	for i := 0; i < n; i += 3 {
		b.send(ev(i, StatusSucceeded, 3, false), true)
		b.send(ev(i, StatusSucceeded, 3, true), true)
	}
	last := func(i int) string {
		if i%3 == 0 {
			return name(ev(i, StatusSucceeded, 3, false))
		}
		return name(ev(i, StatusRunning, 2, false))
	}
	for i := half + 1; i < n; i++ {
		want = append(want, last(i))
	}
	for i := 0; i <= half; i++ {
		want = append(want, last(i))
	}
	for i := 0; i < n; i += 3 {
		want = append(want, name(ev(i, StatusSucceeded, 3, true)))
	}
	if waiting := busWaiting(b); waiting != len(want)-half-1 {
		t.Fatalf("%d events wait, want %d", waiting, len(want)-half-1)
	}
	close(hold)
	eventually(t, "every event", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= len(want) })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, want) {
		for i := range want {
			if i >= len(got) || got[i] != want[i] {
				t.Fatalf("event %d of %d: got %q, want %q", i, len(want), got[min(i, len(got)-1)], want[i])
			}
		}
		t.Fatalf("%d events, want %d", len(got), len(want))
	}
	b.mu.Lock()
	left, pend := len(b.buf)-b.head, len(b.pend)
	b.mu.Unlock()
	if left != 0 || pend != 0 {
		t.Fatalf("%d events and %d coalescing entries left in the bus", left, pend)
	}
}

// The buffer of a bus that was drained is used again, and one that held a
// large backlog is given back.
func TestEventBusReusesItsBuffer(t *testing.T) {
	b := newEventBus()
	defer b.close(context.Background())
	var mu sync.Mutex
	n := 0
	gate := make(chan struct{})
	b.subscribe(func(Event) {
		<-gate
		mu.Lock()
		n++
		mu.Unlock()
	})
	count := func() int { mu.Lock(); defer mu.Unlock(); return n }
	burst := func(k int) (capacity int) {
		t.Helper()
		before := count()
		for i := 0; i < k; i++ {
			b.send(Event{Task: Task{ID: fmt.Sprintf("t%d", i), Status: StatusSucceeded}}, true)
		}
		b.mu.Lock()
		capacity = cap(b.buf)
		b.mu.Unlock()
		for i := 0; i < k; i++ {
			gate <- struct{}{}
		}
		eventually(t, "the burst", func() bool { return count() == before+k && busWaiting(b) == 0 })
		return capacity
	}
	first := burst(100)
	if again := burst(100); again != first {
		t.Errorf("the second burst of 100 used a buffer of %d events, the first %d", again, first)
	}
	b.mu.Lock()
	if len(b.buf) != 0 || b.head != 0 || cap(b.buf) != first {
		t.Errorf("drained: len %d head %d cap %d, want an empty buffer of %d", len(b.buf), b.head, cap(b.buf), first)
	}
	b.mu.Unlock()
	burst(busKeepCap + 10)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf != nil {
		t.Errorf("a buffer of %d events was kept after the backlog", cap(b.buf))
	}
}

// Subscribing and unsubscribing from inside a callback changes who gets the
// next event, not the one being delivered, and loses nothing for the others.
func TestSubscribeAndUnsubscribeDuringDelivery(t *testing.T) {
	b := newEventBus()
	defer b.close(context.Background())
	var mu sync.Mutex
	counts := map[string]int{}
	hit := func(name string) func(Event) {
		return func(Event) { mu.Lock(); counts[name]++; mu.Unlock() }
	}
	var unsubA func()
	var once sync.Once
	unsubA = b.subscribe(func(e Event) {
		hit("a")(e)
		once.Do(func() {
			unsubA()
			b.subscribe(hit("late"))
		})
	})
	b.subscribe(hit("b"))
	for i := 0; i < 50; i++ {
		b.send(Event{Task: Task{ID: fmt.Sprintf("t%d", i), Status: StatusSucceeded}}, true)
	}
	eventually(t, "the events", func() bool { mu.Lock(); defer mu.Unlock(); return counts["b"] == 50 && counts["late"] == 49 })
	mu.Lock()
	defer mu.Unlock()
	if counts["a"] != 1 {
		t.Errorf("the unsubscribed callback ran %d times", counts["a"])
	}
}
