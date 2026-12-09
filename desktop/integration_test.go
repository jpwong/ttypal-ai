//go:build integration

package main

import (
	"os"
	"strconv"
	"testing"
)

// TestLiveSession exercises the real core against a real serial port. It is
// opt-in:
//
//	TTYPAL_BIN=/path/to/ttypal TTYPAL_TEST_PORT=/dev/ttyUSB3 \
//	TTYPAL_TEST_BAUD=1500000 \
//	go test -tags 'purego,gtk3 integration' -run TestLiveSession -v .
func TestLiveSession(t *testing.T) {
	port := os.Getenv("TTYPAL_TEST_PORT")
	if port == "" {
		t.Skip("set TTYPAL_TEST_PORT to run the hardware check")
	}
	baud := 1500000
	if v := os.Getenv("TTYPAL_TEST_BAUD"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("TTYPAL_TEST_BAUD = %q", v)
		}
		baud = n
	}
	core, err := findCore()
	if err != nil {
		t.Fatalf("findCore: %v", err)
	}
	m := NewManager(core, nil)
	name := "desktop-it"

	res, err := m.start(StartRequest{Port: port, Baud: baud, Session: name})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = m.stop(name) }()
	if res.Session != name || res.Web == "" {
		t.Fatalf("start result = %+v", res)
	}
	if _, err := core.consoleURL(name); err != nil {
		t.Fatalf("consoleURL: %v", err)
	}
	rows, err := m.list()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.Name == name {
			found = true
			if !row.Owned || !row.Live || row.Web == "" {
				t.Fatalf("row = %+v", row)
			}
		}
	}
	if !found {
		t.Fatalf("started session is not listed: %+v", rows)
	}
	if live := m.ownedLive(); len(live) != 1 || live[0] != name {
		t.Fatalf("ownedLive = %v", live)
	}
}
