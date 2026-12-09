package main

import (
	"errors"
	"path/filepath"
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
  stop)
    [ "$2" = "-S" ] && [ "$3" = "board" ] || exit 3
    ;;
  *)
    exit 2
    ;;
esac`)
	core := &Core{
		Path:         path,
		Version:      "0.10.0",
		Capabilities: map[string]bool{"ls-json": true, "web": true, "web-url": true},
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
}
