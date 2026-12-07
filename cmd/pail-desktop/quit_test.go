package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
)

// The work after the window has gone is bounded: mygo holds the single
// instance lock until the process exits, and a second launch waits for it
// without a word. Work that ends returns at once; work that hangs is left
// behind once the deadline passes, so main returns and the process exits.
func TestFinishWithinBoundsTheWorkAfterQuit(t *testing.T) {
	t.Parallel()
	ran := false
	start := time.Now()
	if !finishWithin(time.Minute, func() { ran = true }) || !ran {
		t.Fatal("work that ends was not waited for")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("work that ends took %v to return", d)
	}

	hang := make(chan struct{})
	defer close(hang)
	start = time.Now()
	if finishWithin(50*time.Millisecond, func() { <-hang }) {
		t.Fatal("work that hangs reported finished")
	}
	if d := time.Since(start); d < 50*time.Millisecond || d > 10*time.Second {
		t.Errorf("work that hangs returned after %v, want the 50ms deadline", d)
	}
}

// The deadline leaves the shutdown its own timeout to stop transfers
// cleanly, and does not keep a second launch waiting much longer than that.
func TestQuitDeadlineCoversTheShutdown(t *testing.T) {
	t.Parallel()
	if quitDeadline <= shutdownTimeout {
		t.Errorf("quitDeadline %v cuts the shutdown's %v short", quitDeadline, shutdownTimeout)
	}
	if quitDeadline > 15*time.Second {
		t.Errorf("quitDeadline %v keeps a second launch waiting too long", quitDeadline)
	}
}

// One writer still running when the quit's time is up does not hide how the
// other's writes ended: a language write that hangs is reported as unfinished,
// and a settings write that had already failed is reported with it.
func TestDrainReportsATimeoutAndAnotherWritersFailure(t *testing.T) {
	// Not parallel: it switches the language, which tests share (testLocale).
	h := newHarness(t, "light")
	h.a.applySetting("conflict", func(st *core.Settings) { st.Conflict = "no-such-policy" }, nil)
	if err := h.a.flushWrites(5 * time.Second); err == nil || !strings.Contains(err.Error(), "saving conflict") {
		t.Fatalf("the failed settings write was not recorded: %v", err)
	}
	hold := make(chan struct{})
	h.a.langSave = func(string) error { <-hold; return nil }
	h.a.setLanguage("zh-Hans")

	err := h.a.flushWrites(20 * time.Millisecond)
	if !errors.Is(err, errLanguageUnfinished) {
		t.Errorf("the drain reported %v, want the language write unfinished", err)
	}
	if err == nil || !strings.Contains(err.Error(), "saving conflict") {
		t.Errorf("the drain reported %v, want the failed settings write too", err)
	}
	if errors.Is(err, errSettingsUnfinished) {
		t.Errorf("the settings writer, which had ended, is reported unfinished: %v", err)
	}
	close(hold)
	h.a.langSave = func(string) error { return nil }
	h.a.setLanguage("")
	h.settle()
}

// Once a quit is accepted no update may begin to replace files, even while the
// shutdown's writes are still being flushed.
func TestQuitAcceptedRefusesAnUpdateWhileWritesFlush(t *testing.T) {
	// Not parallel: it switches the language, which tests share (testLocale).
	h := newHarness(t, "light")
	hold := make(chan struct{})
	h.a.langSave = func(string) error { <-hold; return nil }
	h.a.setLanguage("zh-Hans")

	flushed := make(chan error, 1)
	h.a.quitAccepted()
	go func() { flushed <- h.a.flushWrites(5 * time.Second) }()
	select {
	case <-flushed:
		t.Fatal("flushWrites returned while the language write was held")
	case <-time.After(50 * time.Millisecond):
	}
	if leave, ok := h.a.upd.fence.Enter(); ok {
		leave()
		t.Error("an update began to replace files after the quit was accepted")
	}
	close(hold)
	if err := <-flushed; err != nil {
		t.Errorf("flushWrites: %v", err)
	}
	h.a.langSave = func(string) error { return nil }
	h.a.setLanguage("")
	h.settle()
}

// The last hook joins an update swap that had begun before returning, and may
// be called again (main calls it too) without waiting a second time.
func TestQuitEndedJoinsACommittedSwap(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	leave, ok := h.a.upd.fence.Enter()
	if !ok {
		t.Fatal("the fence refused a swap before any quit")
	}
	h.a.quitAccepted()

	returned := make(chan struct{})
	go func() {
		h.a.quitEnded()
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("quitEnded returned while a swap was still replacing files")
	case <-time.After(50 * time.Millisecond):
	}
	leave()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("quitEnded did not return after the swap ended")
	}
	done := make(chan struct{})
	go func() { h.a.quitEnded(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a second quitEnded blocked")
	}
	if _, ok := h.a.upd.fence.Enter(); ok {
		t.Error("a swap began after the quit ended")
	}
}
