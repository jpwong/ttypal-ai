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
// Order: TTYPAL_BIN, the extracted managed copy, ttypal next to the shell
// (unbundled/development layout), then PATH. The first candidate that answers
// `version --json` with the required capabilities wins; probing an old binary
// is not treated as success.
func findCore() (*Core, error) {
	var candidates []string
	if p := os.Getenv("TTYPAL_BIN"); p != "" {
		candidates = append(candidates, p)
	}
	// Release builds carry the core inside the shell and extract it here, so
	// the shell and its core always come from the same release.
	if len(embeddedPayloads) > 0 {
		if dir := managedBinDir(); dir != "" {
			candidates = append(candidates, coreNames(dir)...)
		}
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, coreNames(filepath.Dir(exe))...)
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

// coreNames lists the file names ttypal may use in dir.
func coreNames(dir string) []string {
	names := []string{"ttypal"}
	if runtime.GOOS == "windows" {
		names = []string{"ttypal.exe", "ttypal"}
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(dir, name))
	}
	return paths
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
	hideConsoleWindow(cmd)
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
	hideConsoleWindow(cmd)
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

// SerialPort is one row of `ttypal ports --json`. The USB metadata is
// informational; `port` is what --port accepts.
type SerialPort struct {
	Name         string `json:"port"`
	USB          bool   `json:"usb"`
	VID          string `json:"vid,omitempty"`
	PID          string `json:"pid,omitempty"`
	SerialNumber string `json:"serial_number,omitempty"`
	Product      string `json:"product,omitempty"`
}

// ports asks the core to enumerate serial ports, so the shell does not
// duplicate platform-specific device discovery.
func (c *Core) ports(timeout time.Duration) ([]SerialPort, error) {
	out, errOut, err := c.run(timeout, "ports", "--json")
	if err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	var rows []SerialPort
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("ttypal ports --json: %w", err)
	}
	return rows, nil
}

// Defaults is one row of `ttypal defaults --json`. Paths are the values the
// core uses when the matching flag is empty.
type Defaults struct {
	LogDir string `json:"log_dir"`
}

// ConnectionProfile is one relay profile from `ttypal connections --json`.
type ConnectionProfile struct {
	Name     string `json:"name"`
	Relay    string `json:"relay"`
	RelayURL string `json:"relay_url,omitempty"`
}

// Connections is the `ttypal connections --json` document.
type Connections struct {
	Default     string              `json:"default"`
	Path        string              `json:"path"`
	Connections []ConnectionProfile `json:"connections"`
}

// RemoteScope is one publish/consume scope from `ttypal endpoints --json`.
type RemoteScope struct {
	Platform  string   `json:"platform"`
	Endpoints []string `json:"endpoints"`
	Mode      string   `json:"mode,omitempty"`
}

// RemoteEndpoint is one endpoint advertised by the relay.
type RemoteEndpoint struct {
	ID       string `json:"endpoint_id"`
	Online   bool   `json:"online"`
	SerialOK bool   `json:"serial_ok"`
	Busy     bool   `json:"busy"`
}

// RemotePlatform groups the endpoints of one platform.
type RemotePlatform struct {
	ID        string           `json:"platform_id"`
	Endpoints []RemoteEndpoint `json:"endpoints"`
}

// Endpoints is the `ttypal endpoints --json` document.
type Endpoints struct {
	Connection string           `json:"connection"`
	Credential string           `json:"credential,omitempty"`
	Publish    []RemoteScope    `json:"publish,omitempty"`
	Consume    []RemoteScope    `json:"consume,omitempty"`
	Platforms  []RemotePlatform `json:"platforms"`
}

// PairRequest imports one ttypal://pair/... invite.
type PairRequest struct {
	Invite string `json:"invite"`
	Force  bool   `json:"force,omitempty"`
	Name   string `json:"name,omitempty"`
}

// PairResult is what `ttypal pair --json` reported.
type PairResult struct {
	Profile string `json:"profile"`
	Relay   string `json:"relay"`
	Config  string `json:"config"`
	CA      string `json:"ca,omitempty"`
}

// StartRequest is the form submitted by the shell. Mode selects the client,
// attach or bridge form; the remaining fields mirror the core flags exposed by
// the launcher pages. Nil keeps the core default.
type StartRequest struct {
	// Mode is "client" (local serial), "attach" (remote endpoint) or "bridge"
	// (local serial published to a relay). Empty means client.
	Mode string `json:"mode,omitempty"`

	Port    string `json:"port"`
	Baud    int    `json:"baud"`
	Session string `json:"session"`
	Write   bool   `json:"write"`

	Connection string `json:"connection,omitempty"`
	Platform   string `json:"platform,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	RemoteMode string `json:"remote_mode,omitempty"`
	Share      string `json:"share,omitempty"`

	VID          string `json:"vid,omitempty"`
	PID          string `json:"pid,omitempty"`
	SerialNumber string `json:"serial_number,omitempty"`

	LogDir        string  `json:"log_dir,omitempty"`
	LogRotateMB   *int    `json:"log_rotate_mb,omitempty"`
	LogKeep       *int    `json:"log_keep,omitempty"`
	LogTimestamps *bool   `json:"log_timestamps,omitempty"`
	LogTimeFormat string  `json:"log_time_format,omitempty"`
	LastN         *uint64 `json:"last_n,omitempty"`
	NoAPI         bool    `json:"no_api,omitempty"`
	Duration      string  `json:"duration,omitempty"`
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
// `web=` URL once the child is ready, so the shell never guesses a port. The
// same startup contract covers client, attach and client --bridge.
func (c *Core) start(req StartRequest) (StartResult, error) {
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	if req.Mode == "" {
		req.Mode = "client"
	}
	req.Port = strings.TrimSpace(req.Port)
	req.Session = strings.TrimSpace(req.Session)
	req.Connection = strings.TrimSpace(req.Connection)
	req.Platform = strings.TrimSpace(req.Platform)
	req.Endpoint = strings.TrimSpace(req.Endpoint)
	req.RemoteMode = strings.ToLower(strings.TrimSpace(req.RemoteMode))
	req.Share = strings.ToLower(strings.TrimSpace(req.Share))

	switch req.Mode {
	case "client", "bridge":
		if req.Port == "" {
			req.Port = "auto"
		}
		if req.Baud <= 0 {
			return StartResult{}, errors.New("baud must be positive")
		}
	case "attach":
		if req.Connection == "" {
			return StartResult{}, errors.New("a connection profile is required for attach")
		}
		if req.Platform == "" || req.Endpoint == "" {
			return StartResult{}, errors.New("platform and endpoint are required for attach")
		}
		if req.RemoteMode == "" {
			req.RemoteMode = "rw"
		}
		if req.RemoteMode != "rw" && req.RemoteMode != "ro" {
			return StartResult{}, errors.New("attach mode must be rw or ro")
		}
		if req.Write && req.RemoteMode == "ro" {
			return StartResult{}, errors.New("a read-only attach cannot allow browser typing")
		}
	default:
		return StartResult{}, fmt.Errorf("unknown start mode %q", req.Mode)
	}
	if req.Mode == "bridge" {
		if req.Connection == "" || req.Platform == "" || req.Endpoint == "" {
			return StartResult{}, errors.New("connection, platform and endpoint are required for bridge")
		}
		if req.Share == "" {
			req.Share = "rw"
		}
		if req.Share != "rw" && req.Share != "ro" {
			return StartResult{}, errors.New("share mode must be rw or ro")
		}
	}
	if req.LogRotateMB != nil && *req.LogRotateMB < 0 {
		return StartResult{}, errors.New("log rotation size must not be negative")
	}
	if req.LogKeep != nil && *req.LogKeep < 0 {
		return StartResult{}, errors.New("log keep count must not be negative")
	}
	if req.Duration != "" {
		if _, err := time.ParseDuration(req.Duration); err != nil {
			return StartResult{}, fmt.Errorf("duration: %w", err)
		}
	}

	var args []string
	if req.Mode == "attach" {
		args = []string{
			"attach",
			"--connection", req.Connection,
			"--platform", req.Platform,
			"--endpoint", req.Endpoint,
			"--mode", req.RemoteMode,
			"--headless",
			"--web", "127.0.0.1:0",
		}
	} else {
		args = []string{
			"client",
			"--port", req.Port,
			"--baud", strconv.Itoa(req.Baud),
			"--headless",
			"--web", "127.0.0.1:0",
		}
		if req.Mode == "bridge" {
			args = append(args,
				"--bridge",
				"--bridge-connection", req.Connection,
				"--bridge-platform", req.Platform,
				"--bridge-endpoint", req.Endpoint,
				"--share", req.Share,
			)
		}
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
	if req.Mode != "attach" {
		if v := strings.TrimSpace(req.VID); v != "" {
			args = append(args, "--vid", v)
		}
		if v := strings.TrimSpace(req.PID); v != "" {
			args = append(args, "--pid", v)
		}
		if v := strings.TrimSpace(req.SerialNumber); v != "" {
			args = append(args, "--serial", v)
		}
	}
	if v := strings.TrimSpace(req.LogDir); v != "" {
		args = append(args, "--log-dir", v)
	}
	if req.LogRotateMB != nil {
		args = append(args, "--log-rotate-mb", strconv.Itoa(*req.LogRotateMB))
	}
	if req.LogKeep != nil {
		args = append(args, "--log-keep", strconv.Itoa(*req.LogKeep))
	}
	if req.LogTimestamps != nil {
		// Go's flag package accepts bool flags as --flag=value only.
		args = append(args, fmt.Sprintf("--log-timestamps=%t", *req.LogTimestamps))
	}
	if v := strings.TrimSpace(req.LogTimeFormat); v != "" {
		args = append(args, "--log-time-format", v)
	}
	if req.LastN != nil {
		args = append(args, "--last-n", strconv.FormatUint(*req.LastN, 10))
	}
	if req.NoAPI {
		args = append(args, "--no-api")
	}
	if req.Duration != "" {
		args = append(args, "--duration", req.Duration)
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

// defaults asks the core for the paths and values it uses when a flag is empty.
func (c *Core) defaults(timeout time.Duration) (Defaults, error) {
	out, errOut, err := c.run(timeout, "defaults", "--json")
	if err != nil {
		return Defaults{}, commandError("defaults", out, errOut, err)
	}
	var res Defaults
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return Defaults{}, fmt.Errorf("ttypal defaults --json: %w", err)
	}
	return res, nil
}

// connections lists the relay profiles imported by `ttypal pair`.
func (c *Core) connections(timeout time.Duration) (Connections, error) {
	out, errOut, err := c.run(timeout, "connections", "--json")
	if err != nil {
		return Connections{}, commandError("connections", out, errOut, err)
	}
	var res Connections
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return Connections{}, fmt.Errorf("ttypal connections --json: %w", err)
	}
	return res, nil
}

// endpoints asks the relay which platforms and endpoints the profile may use.
func (c *Core) endpoints(connection string, timeout time.Duration) (Endpoints, error) {
	args := []string{"endpoints", "--json"}
	if connection = strings.TrimSpace(connection); connection != "" {
		args = append(args, "--connection", connection)
	}
	out, errOut, err := c.run(timeout, args...)
	if err != nil {
		return Endpoints{}, commandError("endpoints", out, errOut, err)
	}
	var res Endpoints
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return Endpoints{}, fmt.Errorf("ttypal endpoints --json: %w", err)
	}
	return res, nil
}

// pair imports one invite into connections.toml.
func (c *Core) pair(req PairRequest, timeout time.Duration) (PairResult, error) {
	req.Invite = strings.TrimSpace(req.Invite)
	if req.Invite == "" {
		return PairResult{}, errors.New("an invite URL is required")
	}
	args := []string{"pair", "--json"}
	if req.Force {
		args = append(args, "--force")
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		args = append(args, "--name", name)
	}
	args = append(args, req.Invite)
	out, errOut, err := c.run(timeout, args...)
	if err != nil {
		return PairResult{}, commandError("pair", out, errOut, err)
	}
	var res PairResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return PairResult{}, fmt.Errorf("ttypal pair --json: %w", err)
	}
	return res, nil
}

func commandError(command, stdout, stderr string, err error) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		msg = strings.TrimSpace(stdout)
	}
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("ttypal %s: %s", command, msg)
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
