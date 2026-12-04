//go:build !windows

// Package platform contains small OS-specific helpers used by the bridge.
package platform

// SetTimerResolution is a no-op outside Windows.
func SetTimerResolution(uint32) (restore func(), err error) {
	return func() {}, nil
}
