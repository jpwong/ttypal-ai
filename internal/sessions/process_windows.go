//go:build windows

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
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	// Windows keeps the process object - and its pid - alive while any handle
	// is open. Stopping could never observe the exit while this handle stayed
	// open, so release it as soon as the kill is issued.
	defer p.Release()
	return p.Kill()
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const processQueryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(h)
	return true
}
