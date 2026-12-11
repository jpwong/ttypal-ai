package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeCore writes an executable stub that answers the CLI calls the shell
// makes. Linux/macOS only; Windows uses a .bat stub, which this prototype does
// not need yet.
func fakeCore(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake core uses a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "ttypal")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// isolatePATH points PATH at an empty directory so findCore cannot pick up a
// ttypal binary installed on the developer's machine. Tests that exercise the
// PATH fallback must not depend on the host environment.
func isolatePATH(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func TestParseStartOutput(t *testing.T) {
	out := `session=board pid=4242 port=/dev/ttyUSB0 socket=/tmp/ttypal-board.sock log=/tmp/board.log daemon_log=/tmp/daemon.log
web=http://127.0.0.1:51234/?token=abc
`
	got := parseStartOutput(out)
	if got.Session != "board" || got.PID != 4242 || got.Port != "/dev/ttyUSB0" {
		t.Fatalf("result = %+v", got)
	}
	if got.Web != "http://127.0.0.1:51234/?token=abc" {
		t.Fatalf("web = %q", got.Web)
	}
	if got.Log != "/tmp/board.log" {
		t.Fatalf("log = %q", got.Log)
	}
	if empty := parseStartOutput("nothing here"); empty.Session != "" || empty.Web != "" {
		t.Fatalf("empty = %+v", empty)
	}
}

func TestProbeCore(t *testing.T) {
	path := fakeCore(t, `echo '{"version":"0.10.0","protocol":1,"capabilities":["ls-json","web","web-url","web-write"]}'`)
	t.Setenv("TTYPAL_BIN", path)
	isolatePATH(t)

	core, err := findCore()
	if err != nil {
		t.Fatalf("findCore: %v", err)
	}
	if core.Version != "0.10.0" || core.Protocol != 1 {
		t.Fatalf("core = %+v", core)
	}
	if !core.Has("web-write") || !core.Has("web") {
		t.Fatalf("capabilities = %+v", core.Capabilities)
	}
}

func TestProbeCoreRejectsOldBinary(t *testing.T) {
	path := fakeCore(t, `echo '{"version":"0.9.0","protocol":1,"capabilities":["ls-json","web"]}'`)
	t.Setenv("TTYPAL_BIN", path)
	isolatePATH(t)
	if _, err := findCore(); err == nil || !strings.Contains(err.Error(), "web-url") {
		t.Fatalf("findCore error = %v, want a missing web-url capability", err)
	}
}

func TestCoreListStartStopAndConsoleURL(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
case "$1" in
  ls)
    cat <<'EOF'
[{"session":"board","port":"/dev/ttyUSB3","baud":1500000,"pid":8,"started":"2026-12-09T12:00:00Z","socket":"/tmp/s.sock","web":"http://127.0.0.1:7681/","rx_seq":42,"live":true}]
EOF
    ;;
  client)
    printf '%s\n' "$@" > "$ARGS_FILE"
    echo "session=board pid=9 port=/dev/ttyUSB3 socket=/tmp/s.sock log=/tmp/b.log daemon_log=/tmp/d.log"
    echo "web=http://127.0.0.1:51234/?token=abc"
    ;;
  ports)
    echo '[{"port":"/dev/ttyUSB3","usb":true,"vid":"1a86","pid":"7523"},{"port":"/dev/ttyS0"}]'
    ;;
  defaults)
    echo '{"log_dir":"/home/hjp/.local/state/ttypal/logs"}'
    ;;
  web-url)
    echo "http://127.0.0.1:51234/?token=abc"
    ;;
  stop)
    [ "$2" = "-S" ] && [ "$3" = "board" ] || exit 3
    echo "stopped session=board pid=9"
    ;;
  *)
    exit 2
    ;;
esac`)
	core := &Core{
		Path:         path,
		Version:      "0.10.0",
		Protocol:     1,
		Capabilities: map[string]bool{"ls-json": true, "web": true, "web-url": true, "web-write": true},
	}

	rows, err := core.list(3 * time.Second)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "board" || rows[0].RX != 42 || !rows[0].Live {
		t.Fatalf("rows = %+v", rows)
	}

	t.Setenv("ARGS_FILE", argsFile)
	res, err := core.start(StartRequest{Port: "/dev/ttyUSB3", Baud: 1500000, Session: "board", Write: true})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if res.Session != "board" || res.Web == "" || res.PID != 9 {
		t.Fatalf("start result = %+v", res)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(args)
	for _, want := range []string{"client", "--port\n/dev/ttyUSB3", "--baud\n1500000", "--headless", "--web\n127.0.0.1:0", "--session\nboard", "--web-write"} {
		if !strings.Contains(got, want) {
			t.Fatalf("start args missing %q:\n%s", want, got)
		}
	}

	url, err := core.consoleURL("board")
	if err != nil {
		t.Fatalf("consoleURL: %v", err)
	}
	if !strings.Contains(url, "token=abc") {
		t.Fatalf("console URL = %q", url)
	}

	ports, err := core.ports(3 * time.Second)
	if err != nil {
		t.Fatalf("ports: %v", err)
	}
	if len(ports) != 2 || ports[0].Name != "/dev/ttyUSB3" || !ports[0].USB || ports[1].USB {
		t.Fatalf("ports = %+v", ports)
	}

	defaults, err := core.defaults(3 * time.Second)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if defaults.LogDir != "/home/hjp/.local/state/ttypal/logs" {
		t.Fatalf("defaults = %+v", defaults)
	}

	if err := core.stop("board"); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestCoreStartReadOnlySkipsWebWrite(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
printf '%s\n' "$@" > "$ARGS_FILE"
echo "session=board pid=9 port=/dev/ttyUSB0 socket=/tmp/s.sock log=/tmp/b.log"
echo "web=http://127.0.0.1:51234/?token=abc"`)
	core := &Core{Path: path, Capabilities: map[string]bool{"web-write": true}}

	t.Setenv("ARGS_FILE", argsFile)
	if _, err := core.start(StartRequest{Port: "/dev/ttyUSB0", Baud: 115200}); err != nil {
		t.Fatalf("start: %v", err)
	}
	args, _ := os.ReadFile(argsFile)
	if strings.Contains(string(args), "--web-write") {
		t.Fatalf("read-only start passed --web-write:\n%s", args)
	}
}

func TestCoreStartAdvancedFlags(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
printf '%s
' "$@" > "$ARGS_FILE"
echo "session=board pid=9 port=/dev/ttyUSB3 socket=/tmp/s.sock log=/tmp/b.log"
echo "web=http://127.0.0.1:51234/?token=abc"`)
	core := &Core{Path: path, Capabilities: map[string]bool{"web-write": true}}

	rotate, keep := 20, 3
	stamps := false
	lastN := uint64(4096)
	t.Setenv("ARGS_FILE", argsFile)
	_, err := core.start(StartRequest{
		Port:          "auto",
		Baud:          115200,
		VID:           "1d6b",
		PID:           "0104",
		SerialNumber:  "SN1",
		LogDir:        "/tmp/logs",
		LogRotateMB:   &rotate,
		LogKeep:       &keep,
		LogTimestamps: &stamps,
		LogTimeFormat: "15:04:05",
		LastN:         &lastN,
		NoAPI:         true,
		Duration:      "30m",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	args, _ := os.ReadFile(argsFile)
	got := string(args)
	for _, want := range []string{
		"--port\nauto", "--vid\n1d6b", "--pid\n0104", "--serial\nSN1",
		"--log-dir\n/tmp/logs", "--log-rotate-mb\n20", "--log-keep\n3",
		"--log-timestamps=false", "--log-time-format\n15:04:05",
		"--last-n\n4096", "--no-api", "--duration\n30m",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("start args missing %q:\n%s", want, got)
		}
	}
}

func TestCoreStartAttach(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
printf '%s\n' "$@" > "$ARGS_FILE"
echo "session=remote pid=9 port=lab-pc/sv15 socket=/tmp/s.sock log=/tmp/r.log"
echo "web=http://127.0.0.1:51234/?token=abc"`)
	core := &Core{Path: path, Capabilities: map[string]bool{"web-write": true}}

	t.Setenv("ARGS_FILE", argsFile)
	_, err := core.start(StartRequest{
		Mode:       "attach",
		Connection: "lab",
		Platform:   "lab-pc",
		Endpoint:   "sv15",
		RemoteMode: "ro",
		Session:    "remote",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	args, _ := os.ReadFile(argsFile)
	got := string(args)
	for _, want := range []string{
		"attach", "--connection\nlab", "--platform\nlab-pc", "--endpoint\nsv15",
		"--mode\nro", "--headless", "--web\n127.0.0.1:0", "--session\nremote",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("attach args missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "--port") || strings.Contains(got, "--baud") {
		t.Fatalf("attach must not pass serial flags:\n%s", got)
	}
}

func TestCoreStartAttachRejectsWriteWhenReadOnly(t *testing.T) {
	core := &Core{Path: "unused", Capabilities: map[string]bool{"web-write": true}}
	if _, err := core.start(StartRequest{
		Mode: "attach", Connection: "lab", Platform: "p", Endpoint: "e",
		RemoteMode: "ro", Write: true,
	}); err == nil {
		t.Fatal("read-only attach with browser typing should fail")
	}
}

func TestCoreStartBridge(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
printf '%s\n' "$@" > "$ARGS_FILE"
echo "session=ps25 pid=9 port=/dev/ttyUSB3 socket=/tmp/s.sock log=/tmp/b.log"
echo "web=http://127.0.0.1:51234/?token=abc"`)
	core := &Core{Path: path, Capabilities: map[string]bool{"web-write": true}}

	t.Setenv("ARGS_FILE", argsFile)
	_, err := core.start(StartRequest{
		Mode:       "bridge",
		Port:       "/dev/ttyUSB3",
		Baud:       1500000,
		Connection: "tester",
		Platform:   "lab-pc",
		Endpoint:   "ps25",
		Share:      "ro",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	args, _ := os.ReadFile(argsFile)
	got := string(args)
	for _, want := range []string{
		"client", "--port\n/dev/ttyUSB3", "--baud\n1500000", "--headless",
		"--bridge", "--bridge-connection\ntester", "--bridge-platform\nlab-pc",
		"--bridge-endpoint\nps25", "--share\nro",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("bridge args missing %q:\n%s", want, got)
		}
	}
}

func TestCoreStartRejectsUnknownMode(t *testing.T) {
	core := &Core{Path: "unused", Capabilities: map[string]bool{}}
	if _, err := core.start(StartRequest{Mode: "tray", Port: "auto", Baud: 115200}); err == nil {
		t.Fatal("unknown mode should fail")
	}
}

func TestCoreConnectionsEndpointsPair(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
case "$1" in
  connections)
    echo '{"default":"lab","path":"/tmp/connections.toml","connections":[{"name":"lab","relay":"r","relay_url":"tls://relay:7443"}]}'
    ;;
  endpoints)
    printf '%s\n' "$@" > "$ARGS_FILE"
    echo '{"connection":"lab","consume":[{"platform":"lab-pc","endpoints":["sv15"]}],"platforms":[{"platform_id":"lab-pc","endpoints":[{"endpoint_id":"sv15","online":true}]}]}'
    ;;
  pair)
    printf '%s\n' "$@" > "$ARGS_FILE"
    echo '{"profile":"lab","relay":"tls://relay:7443","config":"/tmp/connections.toml"}'
    ;;
  *)
    exit 2
    ;;
esac`)
	core := &Core{Path: path}

	profiles, err := core.connections(3 * time.Second)
	if err != nil {
		t.Fatalf("connections: %v", err)
	}
	if profiles.Default != "lab" || len(profiles.Connections) != 1 || profiles.Connections[0].Name != "lab" {
		t.Fatalf("profiles = %+v", profiles)
	}

	t.Setenv("ARGS_FILE", argsFile)
	cat, err := core.endpoints("lab", 3*time.Second)
	if err != nil {
		t.Fatalf("endpoints: %v", err)
	}
	if cat.Connection != "lab" || len(cat.Platforms) != 1 || cat.Platforms[0].Endpoints[0].ID != "sv15" {
		t.Fatalf("catalog = %+v", cat)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), "--connection\nlab") {
		t.Fatalf("endpoints args = %s", args)
	}

	paired, err := core.pair(PairRequest{Invite: "ttypal://pair/abc", Force: true, Name: "lab2"}, 3*time.Second)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if paired.Profile != "lab" || paired.Config != "/tmp/connections.toml" {
		t.Fatalf("pair result = %+v", paired)
	}
	args, _ = os.ReadFile(argsFile)
	got := string(args)
	for _, want := range []string{"pair", "--json", "--force", "--name\nlab2", "ttypal://pair/abc"} {
		if !strings.Contains(got, want) {
			t.Fatalf("pair args missing %q:\n%s", want, got)
		}
	}
}

func TestCoreStartRejectsBadDuration(t *testing.T) {
	core := &Core{Path: "unused", Capabilities: map[string]bool{}}
	if _, err := core.start(StartRequest{Port: "auto", Baud: 115200, Duration: "soon"}); err == nil {
		t.Fatal("start with an invalid duration should fail")
	}
}

func TestCoreStartRejectsWriteWithoutCapability(t *testing.T) {
	core := &Core{Path: "unused", Capabilities: map[string]bool{}}
	if _, err := core.start(StartRequest{Port: "/dev/ttyUSB0", Baud: 115200, Write: true}); err == nil {
		t.Fatal("start with write on an old core should fail")
	}
}

func TestConsoleURLRejectsRemoteAddress(t *testing.T) {
	path := fakeCore(t, `echo "http://evil.example:7681/?token=abc"`)
	core := &Core{Path: path}
	if _, err := core.consoleURL("board"); err == nil {
		t.Fatal("non-loopback console URL should be refused")
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		if !isLoopbackHost(host) {
			t.Fatalf("%q should be loopback", host)
		}
	}
	for _, host := range []string{"", "evil.example", "10.0.0.1"} {
		if isLoopbackHost(host) {
			t.Fatalf("%q should not be loopback", host)
		}
	}
}
