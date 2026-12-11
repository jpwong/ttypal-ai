package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/remote"
)

// endpointsResponse is the relay catalog for one connection profile. The
// embedded ListResponse keeps the relay's publish/consume scopes and platforms
// flat in JSON.
type endpointsResponse struct {
	Connection string `json:"connection"`
	protocol.ListResponse
}

// RunEndpoints implements `ttypal endpoints`: ask the relay which platforms and
// endpoints the selected profile may use. GUI shells use this instead of
// reimplementing the TLS/token handshake.
func RunEndpoints(args []string, stdout, stderr io.Writer) int {
	return runEndpoints(args, stdout, stderr, connections.Load, remote.List)
}

func runEndpoints(
	args []string,
	stdout, stderr io.Writer,
	load func(string) (connections.File, error),
	list func(context.Context, remote.ListOptions) (protocol.ListResponse, error),
) int {
	fs := flag.NewFlagSet("ttypal endpoints", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the catalog as JSON")
	connName := fs.String("connection", "", "connection profile (default: connections.toml default)")
	connPath := fs.String("connections", "", "path to connections.toml")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	doc, err := load(*connPath)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal endpoints: %v\n", err)
		return 1
	}
	res, err := doc.Resolve(*connName, "", "", "", "", false)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal endpoints: %v\n", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := list(ctx, remote.ListOptions{
		URL:        res.URL,
		CAFile:     res.CAFile,
		CAPEM:      res.CAPEM,
		ServerName: res.ServerName,
		Insecure:   res.Insecure,
		Token:      res.Token,
		Timeout:    8 * time.Second,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal endpoints: %v\n", err)
		return 1
	}

	if !*asJSON {
		for _, platform := range resp.Platforms {
			for _, endpoint := range platform.Endpoints {
				fmt.Fprintf(stdout, "%s/%s online=%t busy=%t\n",
					platform.PlatformID, endpoint.EndpointID, endpoint.Online, endpoint.Busy)
			}
		}
		return 0
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(endpointsResponse{Connection: res.Name, ListResponse: resp}); err != nil {
		fmt.Fprintf(stderr, "ttypal endpoints: %v\n", err)
		return 1
	}
	return 0
}
