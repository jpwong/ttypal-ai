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
	path := fakeCore(t, `cat <<'EOF'
{"version":"0.10.0","protocol":1,"capabilities":["ls-json","web","web-url","web-write"]}
EOF`)
	t.Setenv("TTYPAL_BIN", path)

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
	path := fakeCore(t, `cat <<'EOF'
{"version":"0.9.0","protocol":1,"capabilities":["ls-json","web"]}
EOF`)
	t.Setenv("TTYPAL_BIN", path)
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
