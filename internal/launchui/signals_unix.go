//go:build !windows

package launchui

import (
	"os"
	"syscall"
)

// stopSignals are turned into a clean tview shutdown so the terminal is
// restored even when the launcher is killed from outside.
func stopSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
}
