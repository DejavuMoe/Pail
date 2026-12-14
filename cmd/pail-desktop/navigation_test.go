package main

import (
	"testing"
)

// A bucket containing objects whose keys begin with "/" or hold consecutive
// slashes ("/abc.txt", "a//x.txt") produces folder prefixes like "/" and "a//".
// Going up from those folders must return to the parent prefix instead of
// panicking or skipping a level.
func TestUpFromLeadingAndConsecutiveSlashPrefixes(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	bkt := h.a.scopeSig.Peek().Bucket
	h.env.Srv.PutObject(bkt, "/abc.txt", []byte("hi"), "text/plain", nil)
	h.env.Srv.PutObject(bkt, "/sub/leaf.txt", []byte("hi"), "text/plain", nil)
	h.env.Srv.PutObject(bkt, "a//x.txt", []byte("hi"), "text/plain", nil)

	// Entering "/" and going up returns to the bucket root without panicking.
	h.a.openPrefix("/")
	h.settle()
	if !h.a.canGoUp() {
		t.Fatal("canGoUp() = false at prefix \"/\"")
	}
	if !h.a.up() {
		t.Fatal("up() = false at prefix \"/\"")
	}
	h.settle()
	if got := h.a.scopeSig.Peek().Prefix; got != "" {
		t.Fatalf("up() from \"/\" went to %q, want \"\"", got)
	}

	// Going up from "/sub/" lands on "/", then on "".
	h.a.openPrefix("/sub/")
	h.settle()
	if !h.a.up() {
		t.Fatal("up() = false at prefix \"/sub/\"")
	}
	h.settle()
	if got := h.a.scopeSig.Peek().Prefix; got != "/" {
		t.Fatalf("up() from \"/sub/\" went to %q, want \"/\"", got)
	}

	// Going up from "a//" lands on "a/", not the bucket root.
	h.a.openPrefix("a//")
	h.settle()
	if !h.a.up() {
		t.Fatal("up() = false at prefix \"a//\"")
	}
	h.settle()
	if got := h.a.scopeSig.Peek().Prefix; got != "a/" {
		t.Fatalf("up() from \"a//\" went to %q, want \"a/\"", got)
	}
}
