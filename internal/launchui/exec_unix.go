//go:build !windows

package launchui

import "syscall"

// execClient replaces the current process: the terminal is already restored
// after the TUI stopped, so the client takes it over directly.
func execClient(path string, args []string, env []string) (int, error) {
	argv := append([]string{path}, args...)
	err := syscall.Exec(path, argv, env)
	return 1, err
}
