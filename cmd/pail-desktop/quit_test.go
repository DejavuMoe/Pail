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
