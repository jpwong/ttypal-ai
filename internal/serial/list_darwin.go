//go:build darwin

package serial

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// listPorts scans /dev for serial device nodes.
//
// go.bug.st/serial v1.6.4 ships no enumerator implementation for macOS (its
// enumerator package does not even compile for GOOS=darwin), so USB metadata is
// unavailable here: IsUSB is false and VID/PID/serial number are empty. As a
// consequence `port = "auto"` cannot resolve a port on macOS and an explicit
// device name (or a selection in the launcher form) is required.
func listPorts() ([]Info, error) {
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return nil, err
	}
	var infos []Info
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "tty.") && !strings.HasPrefix(name, "cu.") {
			continue
		}
		// Skip the virtual console and Bluetooth pseudo-ports.
		if name == "tty.Bluetooth-Incoming-Port" || strings.HasPrefix(name, "cu.debug") {
			continue
		}
		infos = append(infos, Info{Name: filepath.Join("/dev", name)})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}
