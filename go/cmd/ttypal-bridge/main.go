// Command ttypal-bridge is kept as an alias for `ttypal bridge`.
package main

import (
	"os"

	"github.com/jpwong/ttypal-ai/go/internal/app"
)

func main() {
	os.Exit(app.RunBridge(os.Args[1:], os.Stdout, os.Stderr))
}
