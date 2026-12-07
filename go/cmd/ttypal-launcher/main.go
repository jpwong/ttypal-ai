// Command ttypal-launcher opens the local settings form and then switches the
// same terminal window to the client TUI. It needs a real terminal, so build it
// as a console application (do not use -H=windowsgui).
package main

import (
	"os"

	"github.com/jpwong/ttypal-ai/go/internal/app"
)

func main() {
	os.Exit(app.RunLaunch(os.Args[1:], os.Stdout, os.Stderr))
}
