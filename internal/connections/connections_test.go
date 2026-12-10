package connections

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadAndResolve(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.toml")
	f := File{
		Default: "lab",
		Relays: map[string]Relay{
			"lab": {URL: "tls://relay.example:7443", CAFile: "/tmp/ca.pem"},
		},
		Connections: map[string]Connection{
			"lab": {Relay: "lab", Token: "file-token"},
		},
	}
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := got.Resolve("", "", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "lab" || res.URL != "tls://relay.example:7443" || res.Token != "file-token" {
		t.Fatalf("resolved = %+v", res)
	}
	if res.CAFile != "/tmp/ca.pem" {
		t.Fatalf("ca_file = %q", res.CAFile)
	}
}

func TestResolvePrecedence(t *testing.T) {
	f := File{
		Relays: map[string]Relay{
			"lab": {URL: "tls://relay:7443", CAFile: "~/ca.pem", ServerName: "relay.example"},
		},
		Connections: map[string]Connection{
			"lab": {Relay: "lab", TokenEnv: "LAB_TOKEN"},
		},
	}
	t.Setenv("LAB_TOKEN", "env-token")
	res, err := f.Resolve("lab", "", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Token != "env-token" || res.ServerName != "relay.example" {
		t.Fatalf("resolved = %+v", res)
	}
	if !filepath.IsAbs(res.CAFile) || strings.Contains(res.CAFile, "~") {
		t.Fatalf("ca path not expanded: %q", res.CAFile)
	}
	// Explicit flags win over the profile.
	res, err = f.Resolve("lab", "flag-token", "tls://other:7443", "/etc/ca.pem", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Token != "flag-token" || res.URL != "tls://other:7443" || res.CAFile != "/etc/ca.pem" || !res.Insecure {
		t.Fatalf("overrides not applied: %+v", res)
	}
}

func TestResolveTokenFile(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenPath, []byte("  file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := File{
		Relays: map[string]Relay{"lab": {URL: "tls://relay:7443"}},
		Connections: map[string]Connection{
			"lab": {Relay: "lab", TokenFile: tokenPath},
		},
	}
	res, err := f.Resolve("lab", "", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Token != "file-token" {
		t.Fatalf("token = %q", res.Token)
	}
}

func TestResolveUnknown(t *testing.T) {
	f := File{Relays: map[string]Relay{}, Connections: map[string]Connection{}}
	if _, err := f.Resolve("missing", "", "", "", "", false); err == nil {
		t.Fatal("want unknown connection error")
	}
	f.Default = "missing"
	if _, err := f.Resolve("", "", "", "", "", false); err == nil {
		t.Fatal("want unknown default error")
	}
}

func TestInviteRoundTrip(t *testing.T) {
	inv := Invite{
		Version:  1,
		Name:     "lab-pc",
		Relay:    "tls://relay.example:7443",
		CAPEM:    "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n",
		Token:    "secret",
		Platform: "lab-pc",
	}
	encoded, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encoded, InvitePrefix) {
		t.Fatalf("encoded = %q", encoded)
	}
	got, err := DecodeInvite(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if got != inv {
		t.Fatalf("decoded = %+v", got)
	}
	if _, err := DecodeInvite("ttypal://pair/not-base64!"); err == nil {
		t.Fatal("want encoding error")
	}
	if _, err := DecodeInvite(`{"v":1,"name":"x","relay":"tcp://relay:1","token":"t"}`); err == nil {
		t.Fatal("want tls-only error")
	}
	if _, err := DecodeInvite(`{"v":1,"name":"x","relay":"tls://relay:1","token":"t","platform":"bad/name"}`); err == nil {
		t.Fatal("want invalid platform error")
	}
}

func TestUpsertDefaults(t *testing.T) {
	f := File{}
	f.Upsert("lab", Relay{URL: "tls://relay:7443"}, Connection{Relay: "lab", Token: "t"})
	if f.Default != "lab" || f.Relays["lab"].URL != "tls://relay:7443" || f.Connections["lab"].Token != "t" {
		t.Fatalf("upsert = %+v", f)
	}
}

func TestImportInvite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.toml")
	inv := Invite{
		Version:  1,
		Name:     "tester",
		Relay:    "tls://relay.example:7443",
		CAPEM:    "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		Token:    "secret",
		Platform: "huang-laptop",
	}
	raw, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	profile, caFile, err := Import(path, raw, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if profile != "tester" || caFile == "" {
		t.Fatalf("profile=%q ca=%q", profile, caFile)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Names(); len(got) != 1 || got[0] != "tester" {
		t.Fatalf("names = %v", got)
	}
	if doc.Connections["tester"].Token != "secret" || doc.Relays["tester"].CAFile != caFile {
		t.Fatalf("doc = %+v", doc)
	}
	if got := doc.Connections["tester"].Platform; got != "huang-laptop" {
		t.Fatalf("profile platform = %q, want huang-laptop", got)
	}
	resolved, err := doc.Resolve("tester", "", "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Platform != "huang-laptop" {
		t.Fatalf("resolved platform = %q", resolved.Platform)
	}
	if _, _, err := Import(path, raw, "", false); err == nil {
		t.Fatal("duplicate import without overwrite must fail")
	}
	if _, _, err := Import(path, raw, "tester2", true); err != nil {
		t.Fatal(err)
	}
	doc, _ = Load(path)
	if names := doc.Names(); len(names) != 2 || names[0] != "tester" || names[1] != "tester2" {
		t.Fatalf("names after override = %v", names)
	}
}
