//go:build !windows

package main

import "os/exec"

// hideConsoleWindow is a no-op outside Windows, where a GUI process does not
// open a console window for its children.
func hideConsoleWindow(*exec.Cmd) {}
