package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	headlessEnv       = "TTYPAL_HEADLESS_CHILD"
	headlessStatusEnv = "TTYPAL_HEADLESS_STATUS"
)

// headlessStatus is how the detached child reports that the session is ready
// (or why it could not start). The parent writes it to a temp file and polls.
type headlessStatus struct {
	OK      bool   `json:"ok"`
	PID     int    `json:"pid"`
	Session string `json:"session"`
	Port    string `json:"port"`
	Socket  string `json:"socket"`
	Log     string `json:"log"`
	// Web is the browser console URL, including its token, when --web is set.
	Web   string `json:"web,omitempty"`
	Error string `json:"error"`
}

func headlessChild() bool { return os.Getenv(headlessEnv) == "1" }

// writeHeadlessStatus publishes the child result atomically so the parent never
// reads a partial JSON document.
func writeHeadlessStatus(st headlessStatus) {
	path := os.Getenv(headlessStatusEnv)
	if path == "" {
		return
	}
	if st.PID == 0 {
		st.PID = os.Getpid()
	}
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// startHeadless re-executes the same binary with the same subcommand, detached
// from the terminal, and waits until the child reports that the session is up.
func startHeadless(subcommand string, args []string, label, logDir string, stdout, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal: resolve executable: %v\n", err)
		return 1
	}

	if logDir == "" {
		logDir = defaultLogDir()
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "ttypal: create log dir: %v\n", err)
		return 1
	}
	daemonLog := filepath.Join(logDir, "headless-"+sanitizeName(label)+".log")
	logFile, err := os.OpenFile(daemonLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal: open %s: %v\n", daemonLog, err)
		return 1
	}

	statusFile, err := os.CreateTemp("", "ttypal-headless-*.json")
	if err != nil {
		_ = logFile.Close()
		fmt.Fprintf(stderr, "ttypal: create status file: %v\n", err)
		return 1
	}
	statusPath := statusFile.Name()
	_ = statusFile.Close()
	defer os.Remove(statusPath)

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		_ = logFile.Close()
		fmt.Fprintf(stderr, "ttypal: open %s: %v\n", os.DevNull, err)
		return 1
	}
	defer devNull.Close()

	childArgs := append([]string{subcommand}, args...)
	cmd := exec.Command(exe, childArgs...)
	cmd.Env = append(os.Environ(),
		headlessEnv+"=1",
		headlessStatusEnv+"="+statusPath,
	)
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachSysProcAttr()

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		fmt.Fprintf(stderr, "ttypal: start background session: %v\n", err)
		return 1
	}
	// The child owns its copy of the file descriptor from here on.
	_ = logFile.Close()

	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()

	st, ok := waitHeadlessStatus(statusPath, exited, 15*time.Second)
	if !ok {
		_ = cmd.Process.Kill()
		fmt.Fprintf(stderr, "ttypal: background session did not start; see %s\n", daemonLog)
		return 1
	}
	if !st.OK {
		fmt.Fprintf(stderr, "ttypal: %s\n", st.Error)
		fmt.Fprintf(stderr, "ttypal: see %s\n", daemonLog)
		return 1
	}

	fmt.Fprintf(stdout, "session=%s pid=%d port=%s socket=%s log=%s daemon_log=%s\n",
		st.Session, st.PID, st.Port, st.Socket, st.Log, daemonLog)
	if st.Web != "" {
		fmt.Fprintf(stdout, "web=%s\n", st.Web)
	}
	return 0
}

// waitHeadlessStatus polls the status file until the child publishes a result.
// It returns early when the child exits without writing one.
func waitHeadlessStatus(path string, exited <-chan struct{}, timeout time.Duration) (headlessStatus, bool) {
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			var st headlessStatus
			if json.Unmarshal(data, &st) == nil {
				return st, true
			}
		}
		select {
		case <-exited:
			// Read once more: the child may have written the status just before
			// exiting.
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				var st headlessStatus
				if json.Unmarshal(data, &st) == nil {
					return st, true
				}
			}
			return headlessStatus{}, false
		default:
		}
		if time.Now().After(deadline) {
			return headlessStatus{}, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
