package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/remote"
)

func TestRunEndpointsJSON(t *testing.T) {
	path := writeConnections(t, `
default = "lab"

[relays.lab-relay]
url = "tls://relay.example:7443"

[connections.lab]
relay = "lab-relay"
token = "secret-lab"
`)
	var got remote.ListOptions
	list := func(_ context.Context, opts remote.ListOptions) (protocol.ListResponse, error) {
		got = opts
		return protocol.ListResponse{
			Credential: "lab",
			Publish:    []protocol.Scope{{Platform: "lab-pc", Endpoints: []string{"ps25"}}},
			Consume:    []protocol.Scope{{Platform: "lab-pc", Endpoints: []string{"sv15"}}},
			Platforms: []protocol.PlatformInfo{{
				PlatformID: "lab-pc",
				Endpoints:  []protocol.EndpointInfo{{EndpointID: "sv15", Online: true}},
			}},
		}, nil
	}

	var out, errOut bytes.Buffer
	if code := runEndpoints([]string{"--connections", path, "--json"}, &out, &errOut, connections.Load, list); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got.URL != "tls://relay.example:7443" || got.Token != "secret-lab" {
		t.Fatalf("list options = %+v", got)
	}
	if strings.Contains(out.String(), "secret-lab") {
		t.Fatalf("endpoints --json leaked a token: %s", out.String())
	}
	var resp struct {
		Connection string                  `json:"connection"`
		Platforms  []protocol.PlatformInfo `json:"platforms"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("json: %v", err)
	}
	if resp.Connection != "lab" || len(resp.Platforms) != 1 || resp.Platforms[0].PlatformID != "lab-pc" {
		t.Fatalf("response = %+v", resp)
	}
}

func TestRunEndpointsTextAndErrors(t *testing.T) {
	path := writeConnections(t, `
default = "lab"

[relays.r]
url = "tls://relay.example:7443"

[connections.lab]
relay = "r"
token = "t"

[connections.other]
relay = "r"
token = "t"
`)
	list := func(_ context.Context, _ remote.ListOptions) (protocol.ListResponse, error) {
		return protocol.ListResponse{Platforms: []protocol.PlatformInfo{{
			PlatformID: "p",
			Endpoints:  []protocol.EndpointInfo{{EndpointID: "e", Online: true, Busy: true}},
		}}}, nil
	}
	var out, errOut bytes.Buffer
	if code := runEndpoints([]string{"--connections", path, "--connection", "other"}, &out, &errOut, connections.Load, list); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "p/e online=true busy=true") {
		t.Fatalf("output = %q", out.String())
	}

	errOut.Reset()
	failing := func(_ context.Context, _ remote.ListOptions) (protocol.ListResponse, error) {
		return protocol.ListResponse{}, errors.New("relay down")
	}
	if code := runEndpoints([]string{"--connections", path}, &out, &errOut, connections.Load, failing); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "relay down") {
		t.Fatalf("stderr = %q", errOut.String())
	}

	errOut.Reset()
	if code := runEndpoints([]string{"--connections", path, "--connection", "missing"}, &out, &errOut, connections.Load, list); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "unknown connection") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}
