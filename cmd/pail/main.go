// Command pail is the command-line tool of Pail on its own, without the
// desktop app: a static program for servers and containers. The desktop
// program runs the same command line when it is started as pail. See
// docs/cli.md.
package main

import "github.com/DejavuMoe/Pail/internal/clicmd"

func main() {
	clicmd.Standalone = true
	clicmd.Main()
}
