//go:build !windows

package sessions

import (
	"fmt"
	"os"
	"syscall"
)

func terminateProcess(pid int) error {
	if pid <= 0 || pid == os.Getpid() {
		return fmt.Errorf("refusing to signal pid %d", pid)
	}
	err := syscall.Kill(pid, syscall.SIGTERM)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
