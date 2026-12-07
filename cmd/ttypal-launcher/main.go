// Command ttypal-launcher opens the settings UI and then hands the same
// terminal window to the raw console. It is the only binary that links the TUI
// toolkit, so the ttypal CLI stays free of terminal setup.
package main

import (
	"os"

	"github.com/jpwong/ttypal-ai/internal/launchui"
)

func main() {
	os.Exit(launchui.Run(os.Args[1:], os.Stdout, os.Stderr))
}
