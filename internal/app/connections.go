package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
)

// connectionRow is one relay profile. Tokens and token files stay out of the
// machine-readable output.
type connectionRow struct {
	Name     string `json:"name"`
	Relay    string `json:"relay"`
	RelayURL string `json:"relay_url,omitempty"`
}

type connectionsResponse struct {
	Default     string          `json:"default,omitempty"`
	Path        string          `json:"path"`
	Connections []connectionRow `json:"connections"`
}

// RunConnections implements `ttypal connections`: list the relay profiles that
// `pair` imported, so GUI shells do not parse connections.toml themselves.
func RunConnections(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal connections", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the profiles as JSON")
	connPath := fs.String("connections", "", "path to connections.toml")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	path := *connPath
	if path == "" {
		p, err := connections.Path()
		if err != nil {
			fmt.Fprintf(stderr, "ttypal connections: %v\n", err)
			return 1
		}
		path = p
	}
	doc, err := connections.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal connections: %v\n", err)
		return 1
	}

	rows := make([]connectionRow, 0, len(doc.Connections))
	for name, conn := range doc.Connections {
		rows = append(rows, connectionRow{
			Name:     name,
			Relay:    conn.Relay,
			RelayURL: doc.Relays[conn.Relay].URL,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	if !*asJSON {
		for _, row := range rows {
			fmt.Fprintln(stdout, row.Name)
		}
		return 0
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(connectionsResponse{Default: doc.Default, Path: path, Connections: rows}); err != nil {
		fmt.Fprintf(stderr, "ttypal connections: %v\n", err)
		return 1
	}
	return 0
}
