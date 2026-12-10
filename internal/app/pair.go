package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jpwong/ttypal-ai/internal/connections"
)

// RunPair imports a ttypal://pair/... invite into connections.toml.
func RunPair(args []string, stdout, stderr io.Writer) int {
	args = reorderArgs(args, map[string]bool{
		"-file": true, "-name": true, "-connections": true,
	})
	fs := flag.NewFlagSet("ttypal pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		file            = fs.String("file", "", "read the invite from this file instead of argv")
		name            = fs.String("name", "", "override the profile name from the invite")
		force           = fs.Bool("force", false, "overwrite an existing connection with the same name")
		connectionsPath = fs.String("connections", "", "path to connections.toml")
		asJSON          = fs.Bool("json", false, "print the imported profile as JSON")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	raw := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *file != "" {
		data, err := os.ReadFile(*file)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal pair: %v\n", err)
			return 1
		}
		raw = strings.TrimSpace(string(data))
	}
	if raw == "" {
		fmt.Fprintln(stderr, "ttypal pair: an invite URL or --file is required")
		return 2
	}

	inv, err := connections.DecodeInvite(raw)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal pair: %v\n", err)
		return 1
	}
	profile, caFile, err := connections.Import(*connectionsPath, raw, *name, *force)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal pair: %v\n", err)
		return 1
	}
	path := *connectionsPath
	if path == "" {
		path, _ = connections.Path()
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(struct {
			Profile  string `json:"profile"`
			Relay    string `json:"relay"`
			Config   string `json:"config"`
			CA       string `json:"ca,omitempty"`
			Platform string `json:"platform,omitempty"`
		}{Profile: profile, Relay: inv.Relay, Config: path, CA: caFile, Platform: inv.Platform})
		return 0
	}
	fmt.Fprintf(stdout, "paired %s -> %s\n", profile, inv.Relay)
	fmt.Fprintf(stdout, "config: %s\n", path)
	if caFile != "" {
		fmt.Fprintf(stdout, "ca: %s\n", caFile)
	}
	if inv.Platform != "" {
		fmt.Fprintf(stdout, "platform: %s\n", inv.Platform)
	}
	fmt.Fprintf(stdout, "next: ttypal bridge %s --endpoint <name>\n", profile)
	fmt.Fprintf(stdout, "      ttypal attach %s/<name>\n", profile)
	return 0
}
