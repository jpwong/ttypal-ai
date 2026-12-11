package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/sessions"
)

type sessionRow struct {
	Name    string `json:"session"`
	Port    string `json:"port"`
	Baud    int    `json:"baud"`
	PID     int    `json:"pid"`
	Started string `json:"started"`
	Socket  string `json:"socket"`
	Log     string `json:"log,omitempty"`
	Share   string `json:"share,omitempty"`
	// Web is the browser console root without its token; use `web-url` for a
	// URL that opens.
	Web  string `json:"web,omitempty"`
	RX   uint64 `json:"rx_seq,omitempty"`
	Live bool   `json:"live"`
}

// RunList implements `ttypal ls`: list every live session, foreground or
// headless. Stale discovery files are hidden unless --all is used.
func RunList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the sessions as JSON")
	all := fs.Bool("all", false, "include session files whose process is gone")
	prune := fs.Bool("prune", false, "remove stale session files")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	rows, err := sessions.List(400 * time.Millisecond)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal ls: %v\n", err)
		return 1
	}
	if *prune {
		rows = sessions.Prune(rows)
	}
	if !*all {
		live := rows[:0]
		for _, r := range rows {
			if r.Live {
				live = append(live, r)
			}
		}
		rows = live
	}

	if *asJSON {
		out := make([]sessionRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, sessionRow{
				Name: r.Name, Port: r.Port, Baud: r.Baud, PID: r.PID,
				Started: r.Started, Socket: r.Socket, Log: r.Log,
				Share: r.Share, Web: r.Web, RX: r.RX, Live: r.Live,
			})
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "no active ttypal sessions")
		return 0
	}

	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SESSION\tPORT\tBAUD\tPID\tSTARTED\tSTATE")
	for _, r := range rows {
		state := "live"
		if !r.Live {
			state = "stale"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\n",
			r.Name, r.Port, r.Baud, r.PID, displayStarted(r.Started), state)
	}
	_ = w.Flush()
	return 0
}

func displayStarted(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04:05")
}
