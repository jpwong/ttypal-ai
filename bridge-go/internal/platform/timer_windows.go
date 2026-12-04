//go:build windows

// Package platform contains small OS-specific helpers used by the bridge.
package platform

import "golang.org/x/sys/windows"

// SetTimerResolution raises the Windows timer resolution for the lifetime of
// the process. High-baud serial on Windows is sensitive to the default 15.6 ms
// timer granularity, so the bridge calls this with 1 ms at startup.
func SetTimerResolution(ms uint32) (restore func(), err error) {
	if err := windows.TimeBeginPeriod(ms); err != nil {
		return nil, err
	}
	return func() { _ = windows.TimeEndPeriod(ms) }, nil
}
