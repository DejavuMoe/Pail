package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// asyncRig mounts one viewAsync in a tester, its fetches released by the test.
type asyncRig struct {
	t       *testing.T
	a       *app
	tt      *ui.Tester
	key     *ui.Signal[string]
	mounted *ui.Signal[bool]
	read    viewRead[string]
	gates   map[string]chan error
	started chan string
}

func newAsyncRig(t *testing.T) *asyncRig {
	t.Helper()
	ui.TakeTurn(t)
	r := &asyncRig{t: t, a: &app{}, key: ui.NewSignal("A"), mounted: ui.NewSignal(true),
		gates: map[string]chan error{}, started: make(chan string, 16)}
	for _, k := range []string{"A", "B", "C"} {
		r.gates[k] = make(chan error, 4)
	}
	r.tt = ui.NewTester(func() {
		ui.Show(r.mounted, func() {
			r.read = viewAsync(r.a, time.Minute, r.key.Get, func(ctx context.Context, k string) (string, error) {
				r.started <- k
				select {
				case err := <-r.gates[k]:
					return "value " + k, err
				case <-ctx.Done():
					return "", ctx.Err()
				}
			})
			ui.Text(func() string {
				v, err := r.read.value()
				if err != nil {
					return "error " + err.Error()
				}
				return v
			})
		})
	}, 300, 100)
	return r
}

// started waits for the fetch of k to begin.
func (r *asyncRig) waitStart(k string) {
	r.t.Helper()
	select {
	case got := <-r.started:
		if got != k {
			r.t.Fatalf("fetch of %q started, want %q", got, k)
		}
	case <-time.After(5 * time.Second):
		r.t.Fatalf("the fetch of %q never started", k)
	}
}

// settle draws frames until nothing is counted, as the harness's settle does.
func (r *asyncRig) settle() {
	r.t.Helper()
	for i := 0; i < 2000; i++ {
		r.tt.Frame()
		if r.a.busyOps.Load() == 0 {
			r.tt.Frame()
			return
		}
		time.Sleep(time.Millisecond)
	}
	r.t.Fatalf("still %d counted", r.a.busyOps.Load())
}

// The count holds from the key's change on the UI thread until the answer is
// applied, so a settled test sees the answer.
func TestViewAsyncCountsUntilTheAnswerShows(t *testing.T) {
	r := newAsyncRig(t)
	if n := r.a.busyOps.Load(); n != 1 {
		t.Fatalf("counted %d once mounted, want 1 (before any goroutine ran)", n)
	}
	r.waitStart("A")
	r.gates["A"] <- nil
	r.settle()
	if !r.tt.HasText("value A") {
		t.Fatalf("settled without the answer: %q", r.tt.Texts())
	}
}

// Slow A, then B: A is canceled and dropped, the count holds until B shows,
// and once B shows nothing is counted.
func TestViewAsyncSupersededFetchRetiresWithTheNewAnswer(t *testing.T) {
	r := newAsyncRig(t)
	r.waitStart("A")
	r.key.Set("B")
	r.tt.Frame()
	r.waitStart("B")
	if n := r.a.busyOps.Load(); n != 2 {
		t.Fatalf("counted %d with A and B asked, want 2", n)
	}
	r.gates["B"] <- nil
	r.settle()
	if !r.tt.HasText("value B") || r.tt.HasText("value A") {
		t.Fatalf("texts %q, want B's answer alone", r.tt.Texts())
	}
	// A comes back late: MyGo drops it, and it counts nothing.
	r.gates["A"] <- nil
	for range 5 {
		r.tt.Frame()
	}
	if n := r.a.busyOps.Load(); n != 0 || !r.tt.HasText("value B") {
		t.Fatalf("after A's late answer: counted %d, texts %q", n, r.tt.Texts())
	}
}

// A failure lands as an answer, counted like a value; a refresh is counted
// until its answer shows.
func TestViewAsyncErrorsAndRefreshesAreCounted(t *testing.T) {
	r := newAsyncRig(t)
	r.waitStart("A")
	r.gates["A"] <- errors.New("boom")
	r.settle()
	if !r.tt.HasText("error boom") {
		t.Fatalf("texts %q, want the error", r.tt.Texts())
	}
	r.read.refresh()
	if n := r.a.busyOps.Load(); n != 1 {
		t.Fatalf("a refresh counted %d, want 1", n)
	}
	r.waitStart("A")
	r.gates["A"] <- nil
	r.settle()
	if !r.tt.HasText("value A") {
		t.Fatalf("texts %q after the refresh", r.tt.Texts())
	}
}

// The view going (a tool switch, the window to the tray) cancels the fetch and
// retires its count at once; its late answer is dropped.
func TestViewAsyncUnmountRetiresWhatItHeld(t *testing.T) {
	r := newAsyncRig(t)
	r.waitStart("A")
	r.mounted.Set(false)
	r.tt.Frame()
	if n := r.a.busyOps.Load(); n != 0 {
		t.Fatalf("counted %d after the view went, want 0", n)
	}
	for range 5 {
		r.tt.Frame()
	}
	if n := r.a.busyOps.Load(); n != 0 {
		t.Fatalf("the canceled fetch's answer counted %d", n)
	}
}

// A panic in a fetch is its error, not a crash of what reads it.
func TestViewAsyncPanicIsAnError(t *testing.T) {
	ui.TakeTurn(t)
	a := &app{}
	tt := ui.NewTester(func() {
		rd := viewAsync(a, time.Minute, zeroKey, func(context.Context, int) (int, error) { panic("bad") })
		ui.Text(func() string { _, err := rd.value(); return fmt.Sprint(err) })
	}, 300, 100)
	for i := 0; i < 2000 && a.busyOps.Load() != 0; i++ {
		tt.Frame()
		time.Sleep(time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("bad") {
		t.Fatalf("texts %q, want the panic as the error", tt.Texts())
	}
}

func zeroKey() int { return 0 }

// A view's reads are numbered as they start; a save that lands fences those
// already started, whose answers may show what was there before it, and a
// read started after it is taken again.
func TestReadEpochFencesReadsASaveOvertook(t *testing.T) {
	t.Parallel()
	var e readEpoch
	e.start() // the first read
	if e.stale() {
		t.Fatal("the first read is stale")
	}
	e.saved() // a save lands while it is on its way
	if !e.stale() {
		t.Fatal("a read the save overtook is taken")
	}
	e.start() // read again
	if e.stale() {
		t.Fatal("the read after the save is stale")
	}
	e.start() // a new key: the newest read is the one that lands
	e.saved()
	e.saved() // twice is once
	e.start()
	if e.stale() {
		t.Fatal("a read after two saves is stale")
	}
}
