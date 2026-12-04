package main

import "testing"

func TestStartedAsCLI(t *testing.T) {
	for arg0, want := range map[string]bool{
		"pail":                         true,
		"/home/u/.local/bin/pail":      true,
		"PAIL.EXE":                     true,
		"pail-desktop":                 false,
		"/opt/pail/pail-desktop":       false,
		"pail-desktop.exe":             false,
		"Pail.app/Contents/MacOS/pail": true,
		"":                             false,
	} {
		if got := startedAsCLI(arg0); got != want {
			t.Errorf("startedAsCLI(%q) = %v, want %v", arg0, got, want)
		}
	}
}
