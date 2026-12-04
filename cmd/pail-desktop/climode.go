package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/DejavuMoe/Pail/internal/clicmd"
)

// cliEnv, set to 1, makes the program run as the command line tool whatever
// its name: the pail launcher of Windows starts it that way.
const cliEnv = "PAIL_CLI"

// startedAsCLI reports whether a program started as arg0 is the command line
// tool: the releases install the one program under two names, pail-desktop
// and, as a link to it, pail.
func startedAsCLI(arg0 string) bool {
	name := strings.ToLower(filepath.Base(arg0))
	return strings.TrimSuffix(name, ".exe") == "pail"
}

// runAsCLI runs the command line tool, and does not return, when the program
// was started as pail.
func runAsCLI() {
	if os.Getenv(cliEnv) != "1" && !startedAsCLI(os.Args[0]) {
		return
	}
	os.Unsetenv(cliEnv) // not for the programs the tool starts
	attachConsole()
	clicmd.Main()
}
