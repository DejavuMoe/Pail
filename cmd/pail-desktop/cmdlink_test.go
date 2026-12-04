package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkCommand(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app", "pail")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "bin", "pail")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "old"), link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if cmdLinked(link, target) {
		t.Fatal("a link to another program counts as installed")
	}
	// A link to an older copy is replaced, and a second install changes nothing.
	for range 2 {
		if err := linkCommand(link, target); err != nil {
			t.Fatal(err)
		}
		if !cmdLinked(link, target) {
			t.Fatal("not linked")
		}
	}

	// A program that is not a link is left alone.
	other := filepath.Join(dir, "bin2", "pail")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkCommand(other, target); err == nil {
		t.Fatal("replaced a file that is not a link")
	}
	if b, _ := os.ReadFile(other); string(b) != "mine" {
		t.Fatal("the file changed")
	}
}
