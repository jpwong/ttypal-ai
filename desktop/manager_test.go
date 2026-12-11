package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

var errNoCore = errors.New("no core")

func TestManagerTracksOwnedSessions(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	path := fakeCore(t, `
case "$1" in
  ls)
    cat <<'EOF'
[{"session":"board","port":"/dev/ttyUSB3","baud":1500000,"pid":8,"web":"http://127.0.0.1:7681/","rx_seq":42,"live":true},
 {"session":"stale","port":"/dev/ttyUSB0","live":false}]
EOF
    ;;
  client)
    printf '%s\n' "$@" > "$ARGS_FILE"
    echo "session=board pid=9 port=/dev/ttyUSB3 socket=/tmp/s.sock log=/tmp/b.log"
    echo "web=http://127.0.0.1:51234/?token=abc"
    ;;
  ports)
    echo '[{"port":"/dev/ttyUSB3","usb":true,"vid":"1a86","pid":"7523"}]'
    ;;
  defaults)
    echo '{"log_dir":"/tmp/ttypal/logs"}'
    ;;
  connections)
    echo '{"default":"lab","path":"/tmp/connections.toml","connections":[{"name":"lab","relay":"r","relay_url":"tls://relay:7443"}]}'
    ;;
  endpoints)
    echo '{"connection":"lab","publish":[{"platform":"lab-pc","endpoints":["ps25"]}],"platforms":[]}'
    ;;
  pair)
    echo '{"profile":"lab","relay":"tls://relay:7443","config":"/tmp/connections.toml"}'
    ;;
  web-url)
    echo "http://127.0.0.1:51234/?token=abc"
    ;;
  stop)
    [ "$2" = "-S" ] && [ "$3" = "board" ] || exit 3
    ;;
  *)
    exit 2
    ;;
esac`)
	core := &Core{
		Path:    path,
		Version: "0.10.0",
		Capabilities: map[string]bool{
			"ls-json": true, "ports-json": true, "defaults-json": true, "connections-json": true,
			"endpoints-json": true, "pair-json": true, "web": true, "web-url": true,
		},
	}
	m := NewManager(core, nil)

	rows, err := m.list()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "board" || rows[0].Owned {
		t.Fatalf("initial rows = %+v", rows)
	}

	t.Setenv("ARGS_FILE", argsFile)
	if _, err := m.start(StartRequest{Port: "/dev/ttyUSB3", Baud: 1500000}); err != nil {
		t.Fatalf("start: %v", err)
	}
	rows, err = m.list()
	if err != nil {
		t.Fatalf("list after start: %v", err)
	}
	if !rows[0].Owned {
		t.Fatal("a started session must be marked owned")
	}
	if live := m.ownedLive(); len(live) != 1 || live[0] != "board" {
		t.Fatalf("ownedLive = %v", live)
	}

	url, err := m.consoleURL("board")
	if err != nil {
		t.Fatalf("consoleURL: %v", err)
	}
	if url != "http://127.0.0.1:51234/?token=abc" {
		t.Fatalf("consoleURL = %q", url)
	}

	ports, err := m.ports()
	if err != nil {
		t.Fatalf("ports: %v", err)
	}
	if len(ports) != 1 || ports[0].Name != "/dev/ttyUSB3" {
		t.Fatalf("ports = %+v", ports)
	}

	defaults, err := m.defaults()
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if defaults.LogDir != "/tmp/ttypal/logs" {
		t.Fatalf("defaults = %+v", defaults)
	}

	profiles, err := m.connections()
	if err != nil {
		t.Fatalf("connections: %v", err)
	}
	if profiles.Default != "lab" || len(profiles.Connections) != 1 {
		t.Fatalf("profiles = %+v", profiles)
	}

	cat, err := m.endpoints("lab")
	if err != nil {
		t.Fatalf("endpoints: %v", err)
	}
	if cat.Connection != "lab" || len(cat.Publish) != 1 {
		t.Fatalf("catalog = %+v", cat)
	}

	paired, err := m.pair(PairRequest{Invite: "ttypal://pair/abc"})
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if paired.Profile != "lab" {
		t.Fatalf("pair = %+v", paired)
	}

	if err := m.stop("board"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if live := m.ownedLive(); len(live) != 0 {
		t.Fatalf("ownedLive after stop = %v", live)
	}
}

func TestManagerWithoutCore(t *testing.T) {
	m := NewManager(nil, errNoCore)
	if _, err := m.list(); err == nil {
		t.Fatal("list without a core should fail")
	}
	if st := m.status(); st.Ready || st.Error == "" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := m.start(StartRequest{Port: "/dev/ttyUSB0"}); err == nil {
		t.Fatal("start without a core should fail")
	}
	if _, err := m.consoleURL("board"); err == nil {
		t.Fatal("consoleURL without a core should fail")
	}
	if _, err := m.ports(); err == nil {
		t.Fatal("ports without a core should fail")
	}
	if _, err := m.defaults(); err == nil {
		t.Fatal("defaults without a core should fail")
	}
	if _, err := m.connections(); err == nil {
		t.Fatal("connections without a core should fail")
	}
	if _, err := m.endpoints("lab"); err == nil {
		t.Fatal("endpoints without a core should fail")
	}
	if _, err := m.pair(PairRequest{Invite: "x"}); err == nil {
		t.Fatal("pair without a core should fail")
	}
}

func TestQuitMessageListsEveryLiveSession(t *testing.T) {
	live := []Session{
		{Name: "board", Port: "/dev/ttyUSB0", Baud: 115200, PID: 42, Live: true, Owned: true},
		{Name: "lab-pc_sv15", Port: "/dev/ttyS1", Baud: 1500000, PID: 43, Live: true},
		{Name: "no-port", Live: true, Owned: true},
	}
	message := quitMessage(live)
	for _, want := range []string{
		"3 session(s) still running",
		"board — /dev/ttyUSB0 @ 115200 (pid 42)",
		"lab-pc_sv15 — /dev/ttyS1 @ 1500000 (pid 43) · started outside this window",
		"no-port — unknown port",
		"Stop all of them before quitting?",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("quitMessage missing %q:\n%s", want, message)
		}
	}
	if strings.Contains(message, "board — /dev/ttyUSB0 @ 115200 (pid 42) · started") {
		t.Fatalf("owned session marked as external:\n%s", message)
	}
}

func TestQuitMessageSingleSession(t *testing.T) {
	message := quitMessage([]Session{{Name: "board", Port: "/dev/ttyUSB0", Baud: 115200, Live: true}})
	if !strings.Contains(message, "1 session(s)") {
		t.Fatalf("message = %q", message)
	}
}
