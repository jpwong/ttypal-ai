//go:build !windows

package app

import "syscall"

// detachSysProcAttr starts the child in a new session, so closing the terminal
// that launched it does not send SIGHUP to the session.
func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
