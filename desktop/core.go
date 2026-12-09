// Package main is the ttypal desktop shell.
//
// The shell never imports the ttypal core: it executes the bundled ttypal
// binary and consumes the documented JSON interfaces (`version --json`,
// `ls --json`, `web-url`) plus the startup line of `client --headless --web`.
// That keeps the core pure Go and freely cross-compiled while the shell owns
// the GTK/WebKit dependency.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// requiredCapabilities is the minimum core contract this shell understands.
// `web-write` is optional: without it the UI hides the write toggle.
var requiredCapabilities = []string{"ls-json", "web", "web-url"}

// Core is one probed ttypal binary.
type Core struct {
	Path         string
	Version      string
	Protocol     int
	Capabilities map[string]bool
}

// Has reports whether the core advertises a capability.
func (c *Core) Has(name string) bool { return c.Capabilities[name] }

// findCore locates the bundled or configured ttypal binary.
//
// Order: TTYPAL_BIN, ttypal next to the shell (bundled release), then PATH.
// The first candidate that answers `version --json` with the required
// capabilities wins; probing an old binary is not treated as success.
func findCore() (*Core, error) {
	var candidates []string
	if p := os.Getenv("TTYPAL_BIN"); p != "" {
		candidates = append(candidates, p)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		names := []string{"ttypal"}
		if runtime.GOOS == "windows" {
			names = []string{"ttypal.exe", "ttypal"}
		}
		for _, name := range names {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	candidates = append(candidates, "ttypal")

	var problems []string
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		core, err := probeCore(candidate)
		if err == nil {
			return core, nil
		}
		problems = append(problems, fmt.Sprintf("%s: %v", candidate, err))
	}
	return nil, fmt.Errorf("no usable ttypal binary: %s", strings.Join(problems, "; "))
}

func probeCore(path string) (*Core, error) {
	if !strings.ContainsRune(path, os.PathSeparator) {
		if _, err := exec.LookPath(path); err != nil {
			return nil, errors.New("not found")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("version --json failed: %w", err)
	}
	var v struct {
		Version      string   `json:"version"`
		Protocol     int      `json:"protocol"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("version --json is not JSON: %w", err)
	}
	core := &Core{
		Path:         path,
		Version:      v.Version,
		Protocol:     v.Protocol,
		Capabilities: make(map[string]bool, len(v.Capabilities)),
	}
	for _, c := range v.Capabilities {
		core.Capabilities[c] = true
	}
	for _, need := range requiredCapabilities {
		if !core.Has(need) {
			return nil, fmt.Errorf("ttypal %q is too old: missing capability %q", v.Version, need)
		}
	}
	return core, nil
}

func (c *Core) run(timeout time.Duration, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Path, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

// Session is one row of `ttypal ls --json` plus shell-local state.
type Session struct {
	Name    string `json:"session"`
	Port    string `json:"port"`
	Baud    int    `json:"baud"`
	PID     int    `json:"pid"`
	Started string `json:"started"`
	Socket  string `json:"socket"`
	Log     string `json:"log,omitempty"`
	Share   string `json:"share,omitempty"`
	// Web is the console root without a token; use web-url for a link that
	// opens. Empty means the session was started without --web.
	Web  string `json:"web,omitempty"`
	RX   uint64 `json:"rx_seq,omitempty"`
	Live bool   `json:"live"`
	// Owned means the shell started this session and offers to stop it on quit.
	Owned bool `json:"owned"`
}

// list returns the live sessions, sorted by name.
func (c *Core) list(timeout time.Duration) ([]Session, error) {
	out, errOut, err := c.run(timeout, "ls", "--json")
	if err != nil {
		return nil, fmt.Errorf("ttypal ls: %w: %s", err, strings.TrimSpace(errOut))
	}
	var rows []Session
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("ttypal ls --json: %w", err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows, nil
}

// StartRequest is the form submitted by the shell.
type StartRequest struct {
	Port    string `json:"port"`
	Baud    int    `json:"baud"`
	Session string `json:"session"`
	Write   bool   `json:"write"`
}

// StartResult is what the headless startup line reported.
type StartResult struct {
	Session string `json:"session"`
	Port    string `json:"port"`
	PID     int    `json:"pid"`
	Web     string `json:"web"`
	Log     string `json:"log"`
}

// start launches a detached session with its own browser console.
//
// `--web 0` picks a free port, and the headless parent prints the concrete
// `web=` URL once the child is ready, so the shell never guesses a port.
func (c *Core) start(req StartRequest) (StartResult, error) {
	req.Port = strings.TrimSpace(req.Port)
	req.Session = strings.TrimSpace(req.Session)
	if req.Port == "" {
		return StartResult{}, errors.New("port is required (for example /dev/ttyUSB0)")
	}
	if req.Baud <= 0 {
		return StartResult{}, errors.New("baud must be positive")
	}

	args := []string{
		"client",
		"--port", req.Port,
		"--baud", strconv.Itoa(req.Baud),
		"--headless",
		"--web", "127.0.0.1:0",
	}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	if req.Write {
		if !c.Has("web-write") {
			return StartResult{}, errors.New("this ttypal binary does not support --web-write")
		}
		args = append(args, "--web-write")
	}

	out, errOut, err := c.run(30*time.Second, args...)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = err.Error()
		}
		return StartResult{}, errors.New(msg)
	}
	res := parseStartOutput(out)
	if res.Session == "" || res.Web == "" {
		return StartResult{}, fmt.Errorf("ttypal started but reported no console URL: %s", strings.TrimSpace(out))
	}
	return res, nil
}

// parseStartOutput reads the two lines printed by a headless start:
//
//	session=board pid=42 port=/dev/ttyUSB0 socket=... log=... daemon_log=...
//	web=http://127.0.0.1:7681/?token=...
func parseStartOutput(out string) StartResult {
	var res StartResult
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		for _, field := range strings.Fields(line) {
			key, value, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			switch key {
			case "session":
				res.Session = value
			case "port":
				res.Port = value
			case "pid":
				res.PID, _ = strconv.Atoi(value)
			case "web":
				res.Web = value
			case "log":
				res.Log = value
			}
		}
	}
	return res
}

func (c *Core) stop(name string) error {
	_, errOut, err := c.run(15*time.Second, "stop", "-S", name)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

// consoleURL asks the core for a console address that already contains the
// token, then double-checks that it is loopback: a planted discovery file must
// not turn the shell into a browser for a remote page.
func (c *Core) consoleURL(name string) (string, error) {
	out, errOut, err := c.run(5*time.Second, "web-url", "-S", name)
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	raw := strings.TrimSpace(out)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("ttypal web-url returned an invalid address %q", raw)
	}
	if !isLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("refusing non-loopback console address %q", raw)
	}
	return raw, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
