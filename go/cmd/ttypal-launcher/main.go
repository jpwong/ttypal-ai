// Command ttypal-launcher opens a local configuration page and starts ttypal
// sessions in new terminal windows. Build with -H=windowsgui on Windows so it
// behaves like a normal desktop application (no console window).
package main

import (
	"os"

	"github.com/jpwong/ttypal-ai/go/internal/app"
)

func main() {
	os.Exit(app.RunLaunch(os.Args[1:], os.Stdout, os.Stderr))
}
