package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
)

func writeConnections(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "connections.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(connections.EnvPath, path)
	return path
}

func TestRunConnectionsJSON(t *testing.T) {
	path := writeConnections(t, `
default = "lab"

[relays.lab-relay]
url = "tls://relay.example:7443"

[connections.tester]
relay = "lab-relay"
token = "secret-tester"

[connections.lab]
relay = "lab-relay"
token = "secret-lab"
`)
	var out, errOut bytes.Buffer
	if code := RunConnections([]string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatalf("connections --json leaked a token: %s", out.String())
	}
	var got connectionsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if got.Default != "lab" || got.Path != path {
		t.Fatalf("response = %+v", got)
	}
	if len(got.Connections) != 2 || got.Connections[0].Name != "lab" || got.Connections[1].Name != "tester" {
		t.Fatalf("connections = %+v", got.Connections)
	}
	if got.Connections[0].RelayURL != "tls://relay.example:7443" {
		t.Fatalf("relay url = %q", got.Connections[0].RelayURL)
	}
}

func TestRunConnectionsText(t *testing.T) {
	writeConnections(t, `
[relays.r]
url = "tls://relay.example:7443"

[connections.b]
relay = "r"

[connections.a]
relay = "r"
`)
	var out, errOut bytes.Buffer
	if code := RunConnections(nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := strings.Fields(out.String()); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRunConnectionsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.toml")
	t.Setenv(connections.EnvPath, path)
	var out, errOut bytes.Buffer
	if code := RunConnections([]string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var got connectionsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if got.Path != path || got.Connections == nil || len(got.Connections) != 0 {
		t.Fatalf("response = %+v", got)
	}
}
