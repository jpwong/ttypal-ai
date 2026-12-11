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

func TestRunPairImportsInvite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.toml")
	t.Setenv(connections.EnvPath, path)

	inv := connections.Invite{
		Version: 1,
		Name:    "lab-pc",
		Relay:   "tls://relay.example:7443",
		CAPEM:   "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		Token:   "secret",
	}
	url, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunPair([]string{"--connections", path, url}, &out, &errOut); code != 0 {
		t.Fatalf("pair exit = %d, stderr=%s", code, errOut.String())
	}
	doc, err := connections.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, ok := doc.Connections["lab-pc"]
	if !ok || conn.Token != "secret" {
		t.Fatalf("connection = %+v", conn)
	}
	relay := doc.Relays["lab-pc"]
	if relay.URL != inv.Relay || relay.CAFile == "" {
		t.Fatalf("relay = %+v", relay)
	}
	if _, err := os.Stat(relay.CAFile); err != nil {
		t.Fatalf("CA file not written: %v", err)
	}

	// A second import needs --force.
	if code := RunPair([]string{"--connections", path, url}, &out, &errOut); code == 0 {
		t.Fatal("second import without --force must fail")
	}
	if !strings.Contains(errOut.String(), "--force") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if code := RunPair([]string{"--connections", path, "--force", "--name", "lab2", url}, &out, &errOut); code != 0 {
		t.Fatalf("force pair exit = %d, stderr=%s", code, errOut.String())
	}
	doc, _ = connections.Load(path)
	if _, ok := doc.Connections["lab2"]; !ok {
		t.Fatal("--name did not create the new profile")
	}
}

func TestRunPairJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connections.toml")
	t.Setenv(connections.EnvPath, path)
	inv := connections.Invite{Version: 1, Name: "lab-json", Relay: "tls://relay.example:7443", Token: "secret"}
	url, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := RunPair([]string{"--connections", path, "--json", url}, &out, &errOut); code != 0 {
		t.Fatalf("pair exit = %d, stderr=%s", code, errOut.String())
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatalf("pair --json leaked the token: %s", out.String())
	}
	var got struct {
		Profile string `json:"profile"`
		Relay   string `json:"relay"`
		Config  string `json:"config"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if got.Profile != "lab-json" || got.Relay != inv.Relay || got.Config != path {
		t.Fatalf("response = %+v", got)
	}
}
