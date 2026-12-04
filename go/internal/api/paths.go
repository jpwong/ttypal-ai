package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Dir is where ttypal keeps local sockets and session metadata. POSIX uses
// /tmp for compatibility with the existing Python tools; Windows uses TEMP.
func Dir() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return "/tmp"
}

// SocketPath returns the AF_UNIX socket path for a session name.
func SocketPath(name string) string {
	return filepath.Join(Dir(), "ttypal-"+name+".sock")
}

// SessionPath returns the metadata path for a session name.
func SessionPath(name string) string {
	return filepath.Join(Dir(), "ttypal-"+name+".session")
}

// SessionInfo matches the JSON written by the Python session manager.
type SessionInfo struct {
	Profile  string `json:"profile"`
	Port     string `json:"port"`
	Baudrate int    `json:"baudrate"`
	Socket   string `json:"socket"`
	PID      int    `json:"pid"`
	Started  string `json:"started"`
}

// WriteSession writes the discovery file used by TtypalClient.
func WriteSession(name string, info SessionInfo) error {
	if info.Started == "" {
		info.Started = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(SessionPath(name), data, 0o600)
}

// RemoveSession deletes the discovery file, but only if it belongs to pid.
func RemoveSession(name string, pid int) {
	path := SessionPath(name)
	if pid != 0 {
		data, err := os.ReadFile(path)
		if err == nil {
			var info SessionInfo
			if json.Unmarshal(data, &info) == nil && info.PID != 0 && info.PID != pid {
				return
			}
		}
	}
	_ = os.Remove(path)
}
