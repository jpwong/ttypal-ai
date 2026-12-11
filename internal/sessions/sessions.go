// Package sessions lists and stops running ttypal sessions. It does not depend
// on the console or the launcher UI.
package sessions

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
)

// Row is one discovery record merged with its live API status.
type Row struct {
	Name    string
	Port    string
	Baud    int
	PID     int
	Started string
	Socket  string
	Log     string
	Share   string
	// Web is the browser console root recorded at startup, without its token.
	Web  string
	RX   uint64
	Live bool
}

// List reads every discovery file and probes the endpoint, so a session counts
// as live only when its API answers.
func List(timeout time.Duration) ([]Row, error) {
	entries, err := os.ReadDir(api.Dir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", api.Dir(), err)
	}
	var rows []Row
	for _, e := range entries {
		name := strings.TrimPrefix(e.Name(), "ttypal-")
		if name == e.Name() || !strings.HasSuffix(name, ".session") {
			continue
		}
		name = strings.TrimSuffix(name, ".session")
		info, ok := api.LoadSession(name)
		if !ok {
			continue
		}
		row := Row{
			Name:    name,
			Port:    info.Port,
			Baud:    info.Baudrate,
			PID:     info.PID,
			Started: info.Started,
			Socket:  info.Socket,
			Web:     info.Web,
		}
		resp, err := api.NewClientWithToken(info.Socket, info.Token, timeout).
			Request(map[string]any{"cmd": "status"})
		if err == nil && resp["status"] == "ok" {
			row.Live = true
			if data, ok := resp["data"].(map[string]any); ok {
				row.Port = stringField(data, "port", row.Port)
				row.Log = stringField(data, "log", "")
				row.Share = stringField(data, "share", "")
				if f, ok := data["baud"].(float64); ok {
					row.Baud = int(f)
				}
				if f, ok := data["rx_seq"].(float64); ok {
					row.RX = uint64(f)
				}
			}
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows, nil
}

// Prune removes discovery files whose process is gone and returns the rows that
// were kept.
func Prune(rows []Row) []Row {
	kept := rows[:0]
	for _, r := range rows {
		if r.Live {
			kept = append(kept, r)
			continue
		}
		_ = os.Remove(api.SessionPath(r.Name))
		_ = os.Remove(api.SocketPath(r.Name))
	}
	return kept
}

// Stop asks a session to shut down and waits for it to disappear.
func Stop(name string, pid int, timeout time.Duration) error {
	if pid <= 0 {
		return fmt.Errorf("session %q has no pid", name)
	}
	if err := terminateProcess(pid); err != nil {
		return fmt.Errorf("signal pid %d: %w", pid, err)
	}
	deadline := time.Now().Add(timeout)
	for {
		if !processAlive(pid) {
			// A hard kill on Windows cannot run the session's cleanup, so the
			// discovery file can outlive the process; remove it here, but only
			// while it still belongs to this pid.
			api.RemoveSession(name, pid)
			return nil
		}
		if _, err := os.Stat(api.SessionPath(name)); os.IsNotExist(err) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %s (pid %d) did not exit within %s", name, pid, timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func stringField(m map[string]any, key, fallback string) string {
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	return fallback
}
