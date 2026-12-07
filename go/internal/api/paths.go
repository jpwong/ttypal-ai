package api

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	// ID identifies one server instance, so an exiting session only cleans up
	// the socket it actually created even when a newer session took the name.
	ID string `json:"id,omitempty"`
	// Token authenticates requests on the loopback TCP endpoint, where file
	// permissions cannot protect the socket. It is omitted for UNIX sockets.
	Token string `json:"token,omitempty"`
}

// WriteSession writes the discovery file used by TtypalClient.
//
// The file is always created fresh with mode 0600: an existing entry (possibly
// a symlink planted by another user in /tmp) is removed first, and O_EXCL makes
// sure we never write through it or inherit its permissions.
func WriteSession(name string, info SessionInfo) error {
	if info.Started == "" {
		info.Started = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	path := SessionPath(name)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Chmod(0o600)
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

// ValidSocket reports whether an endpoint from a session file may be dialled.
// Session files live in a shared directory, so the endpoint is restricted to
// this directory (UNIX socket) or to loopback (TCP).
func ValidSocket(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	if rest, ok := strings.CutPrefix(endpoint, "tcp://"); ok {
		host, _, err := net.SplitHostPort(rest)
		if err != nil {
			return false
		}
		return host == "127.0.0.1" || host == "::1" || host == "localhost"
	}
	if !filepath.IsAbs(endpoint) {
		return false
	}
	return filepath.Dir(filepath.Clean(endpoint)) == filepath.Clean(Dir())
}
