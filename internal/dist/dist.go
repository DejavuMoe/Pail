// Package dist holds what the release tools agree on about the files of a
// release.
package dist

// CLIScript is the file pail of the Linux and macOS releases. The command
// line tool is part of the desktop program, which runs it when PAIL_CLI is 1;
// the script starts the pail-desktop next to it, through the links that lead
// to the script, such as ~/.local/bin/pail.
const CLIScript = `#!/bin/sh
# pail, the command line tool of Pail. It is part of the desktop program
# next to this file, which this script starts as the command line tool.
self=$0
while [ -L "$self" ]; do
	link=$(readlink "$self")
	case $link in
	/*) self=$link ;;
	*) self=$(dirname "$self")/$link ;;
	esac
done
PAIL_CLI=1 exec "$(dirname "$self")/pail-desktop" "$@"
`

// LauncherPackage is the main package of pail.exe of the Windows releases,
// which starts pail-desktop.exe as the command line tool.
const LauncherPackage = "github.com/DejavuMoe/Pail/cmd/pail-launcher"

// DesktopPackage is the main package of the desktop program.
const DesktopPackage = "github.com/DejavuMoe/Pail/cmd/pail-desktop"
