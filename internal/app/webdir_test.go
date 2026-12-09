package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// consoleProbeServer is a minimal console status endpoint: it validates the
// token and reports the console mode.
func consoleProbeServer(t *testing.T, token string, readOnly bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("token") != token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"read_only": readOnly, "rx_seq": 7})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProbeConsole(t *testing.T) {
	ro := consoleProbeServer(t, "tok", true)
	if reachable, writable := probeConsole(ro.URL, "tok"); !reachable || writable {
		t.Fatalf("read-only console = reachable %v writable %v", reachable, writable)
	}

	rw := consoleProbeServer(t, "tok", false)
	if reachable, writable := probeConsole(rw.URL+"/", "tok"); !reachable || !writable {
		t.Fatalf("writable console = reachable %v writable %v", reachable, writable)
	}

	if reachable, writable := probeConsole(ro.URL, "wrong"); reachable || writable {
		t.Fatalf("wrong token = reachable %v writable %v", reachable, writable)
	}
	if reachable, writable := probeConsole("http://127.0.0.1:1/", "tok"); reachable || writable {
		t.Fatalf("closed port = reachable %v writable %v", reachable, writable)
	}
	if reachable, writable := probeConsole("://bad", "tok"); reachable || writable {
		t.Fatalf("bad URL = reachable %v writable %v", reachable, writable)
	}
}

func TestListConsoleSessions(t *testing.T) {
	isolateRuntimeDir(t)
	console := consoleProbeServer(t, "wtok", true)
	startContractSession(t, "board", console.URL+"/", "wtok")
	startContractSession(t, "serial-only", "", "")

	rows, err := listConsoleSessions()
	if err != nil {
		t.Fatalf("listConsoleSessions: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want two live sessions", rows)
	}

	byName := map[string]bool{}
	for _, row := range rows {
		byName[row.Name] = true
		switch row.Name {
		case "board":
			if row.Web != console.URL+"/" || row.WebToken != "wtok" {
				t.Fatalf("board web = %q token = %q", row.Web, row.WebToken)
			}
			if !row.Reachable || row.Writable {
				t.Fatalf("board console = reachable %v writable %v", row.Reachable, row.Writable)
			}
			if row.Port != "/dev/ttyUSB9" || row.Baud != 115200 {
				t.Fatalf("board = %+v", row)
			}
		case "serial-only":
			if row.Web != "" || row.Reachable {
				t.Fatalf("serial-only = %+v", row)
			}
		}
	}
	if !byName["board"] || !byName["serial-only"] {
		t.Fatalf("rows = %+v", rows)
	}
}
