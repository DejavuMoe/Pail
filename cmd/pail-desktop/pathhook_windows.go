package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"

	"github.com/DejavuMoe/Pail/internal/winenv"
)

// runInstallerHook does what the installer and its uninstaller ask of the
// program, and does not return then: --register-path puts the folder of the
// program, where pail.exe is, on the PATH of the user, and --unregister-path
// takes it off. The installer cannot do it itself: it reads at most 1024
// characters of a value, and a PATH is often longer.
func runInstallerHook() {
	if len(os.Args) != 2 || os.Args[1] != "--register-path" && os.Args[1] != "--unregister-path" {
		return
	}
	exe, err := os.Executable()
	if err == nil {
		// PAIL_ENV_KEY names another key under HKEY_CURRENT_USER, for tests.
		key := cmp.Or(os.Getenv("PAIL_ENV_KEY"), winenv.UserKey)
		if os.Args[1] == "--register-path" {
			err = winenv.AddToPath(key, filepath.Dir(exe))
		} else {
			err = winenv.RemoveFromPath(key, filepath.Dir(exe))
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pail-desktop:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// syncInstalledVersion keeps the version Settings > Apps shows for an
// installed Pail right after Pail updated itself.
func syncInstalledVersion() {
	if version == "dev" {
		return
	}
	if exe, err := os.Executable(); err == nil {
		winenv.SyncAppVersion(winenv.AppKey, filepath.Dir(exe), version)
	}
}
