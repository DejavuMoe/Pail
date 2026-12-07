package main

import (
	"fmt"
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// bucketsHarness is the app over an account of n empty buckets, bkt-00000 and
// on, none of them open.
func bucketsHarness(t *testing.T, n int) *harness {
	t.Helper()
	env, err := newDemoEnv(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	for i := range n {
		env.Srv.CreateBucket(bucketName(i), false)
	}
	h := attach(t, env, "light")
	h.waitFor("the buckets", func() bool { return len(h.a.bucketsSig.Peek()) == n })
	h.settle()
	return h
}

func bucketName(i int) string { return fmt.Sprintf("bkt-%05d", i) }

// TestPerfSidebarVirtualizesBuckets: the sidebar makes the bucket rows in view
// and two beyond each edge, however many buckets the account holds. Mounting
// it and jumping to its far end make no more rows than that window, and no
// more nodes than an account of 256 buckets does. The last bucket opens with a
// click, and the filter, used from the keyboard, finds one at the tail, opens
// it, and gives the whole list back with it chosen and in view.
func TestPerfSidebarVirtualizesBuckets(t *testing.T) {
	t.Parallel()
	// The nodes an account of 256 buckets makes as the view mounts, and as the
	// list jumps to its far end.
	var budget, jumpBudget int
	for _, n := range []int{256, 5001, 10001} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			h := bucketsHarness(t, n)
			a := h.a
			// The rows the list may make: those its viewport shows, one more
			// for a row cut at each edge, and the overscan of two each side.
			window := func() int {
				vh := a.bucketRows.LayoutBounds().H
				if vh <= 0 {
					t.Fatalf("the bucket list has no height")
				}
				return int(math.Ceil(float64(vh)/sidebarRowH)) + 1 + 2*2
			}
			rowsWithin := func(what string, made int) {
				t.Helper()
				if v := window(); made > v || a.vc.bucketRowsLive > v {
					t.Fatalf("%s: made %d bucket rows, %d live, want at most %d", what, made, a.vc.bucketRowsLive, v)
				}
			}

			// Mounting: the view taken down, and up again.
			h.unmount()
			made, rows := h.tt.Stats().Made, a.vc.builds.bucketRows
			h.remount()
			h.settle()
			if a.bucketRows == nil {
				t.Fatal("the sidebar has no bucket list")
			}
			mounted := h.tt.Stats().Made - made
			t.Logf("%d buckets: mounting made %d nodes, %d bucket rows (window %d)", n, mounted, a.vc.builds.bucketRows-rows, window())
			rowsWithin("mounting", a.vc.builds.bucketRows-rows)
			if n == 256 {
				budget = mounted
			}
			if mounted == 0 || mounted > budget {
				t.Fatalf("mounting the view over %d buckets made %d nodes, want 1..%d (256 buckets)", n, mounted, budget)
			}
			// The first bucket, which the app opened, shows in its row and above
			// the objects.
			firstShown := count(h.tt.Texts(), bucketName(0))
			if firstShown == 0 {
				t.Fatalf("the first bucket does not show")
			}

			// A jump to the far end makes the rows there, and lets the first go.
			made, rows = h.tt.Stats().Made, a.vc.builds.bucketRows
			a.bucketRows.ScrollTo(n-1, s.End)
			h.tt.Frame()
			h.settle()
			rowsWithin("jumping to the end", a.vc.builds.bucketRows-rows)
			jumped := h.tt.Stats().Made - made
			t.Logf("%d buckets: jumping to the end made %d nodes", n, jumped)
			if n == 256 {
				jumpBudget = jumped
			}
			if jumped == 0 || jumped > jumpBudget {
				t.Fatalf("jumping to the end made %d nodes, want 1..%d (256 buckets)", jumped, jumpBudget)
			}
			if first, end := a.bucketRows.Visible(); end != n || first == 0 {
				t.Fatalf("after the jump the list shows rows %d..%d, want through the last, %d, and not the first", first, end-1, n-1)
			}
			if c := count(h.tt.Texts(), bucketName(0)); c != firstShown-1 {
				t.Fatalf("after the jump the first bucket shows %d times, want %d: its row gone", c, firstShown-1)
			}
			h.mustClick(bucketName(n - 1))
			if a.scopeSig.Peek().Bucket != bucketName(n-1) || !a.isNavSel("b:"+bucketName(n-1)) {
				t.Fatalf("clicking the last bucket opened %q (chosen %q), want %s", a.scopeSig.Peek().Bucket, a.navSelSig.Peek(), bucketName(n-1))
			}

			// The filter, from the keyboard: type, Tab past its Clear, Enter.
			tail := bucketName(n - 2)
			if err := h.tt.Focus("Filter buckets"); err != nil {
				t.Fatal(err)
			}
			h.tt.Type(tail)
			h.settle()
			if first, end := a.bucketRows.Visible(); first != 0 || end != 1 {
				t.Fatalf("filtering to %s shows rows %d..%d, want its one", tail, first, end-1)
			}
			h.mustHave(tail)
			h.tt.Key(0, ui.KeyTab)
			h.tt.Key(0, ui.KeyTab)
			if !h.tt.Focused(tail) {
				t.Fatalf("Tab from the filter did not reach the row of %s", tail)
			}
			h.tt.Key(0, ui.KeyEnter)
			h.settle()
			if a.scopeSig.Peek().Bucket != tail {
				t.Fatalf("Enter on the filtered row opened %q, want %s", a.scopeSig.Peek().Bucket, tail)
			}

			// Cleared, the list is whole again, the bucket chosen in view.
			rows = a.vc.builds.bucketRows
			h.mustClick("Clear")
			if got := a.bucketFilterSig.Peek(); got != "" {
				t.Fatalf("the filter still holds %q", got)
			}
			rowsWithin("clearing the filter", a.vc.builds.bucketRows-rows)
			if first, end := a.bucketRows.Visible(); n-2 < first || n-2 >= end {
				t.Fatalf("after clearing the filter the list shows rows %d..%d, not the chosen %d", first, end-1, n-2)
			}
			if !h.tt.Checked(tail) {
				t.Fatalf("after clearing the filter the row of %s is not checked", tail)
			}
		})
	}
}
