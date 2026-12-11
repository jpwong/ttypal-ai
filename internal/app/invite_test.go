package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
)

func TestRunRelayInvite(t *testing.T) {
	dir := t.TempDir()
	cert := filepath.Join(dir, "relay.crt")
	if err := os.WriteFile(cert, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokens := filepath.Join(dir, "tokens.toml")
	if err := os.WriteFile(tokens, []byte(`
[credentials.lab-pc]
token = "secret"
[[credentials.lab-pc.publish]]
platform = "lab-pc"
endpoints = ["*"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "relay.toml")
	if err := os.WriteFile(cfg, []byte(`
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "`+filepath.ToSlash(cert)+`"
tls_key = "`+filepath.ToSlash(filepath.Join(dir, "relay.key"))+`"

[server]
public_url = "tls://relay.example:7443"

[auth]
tokens_file = "`+filepath.ToSlash(tokens)+`"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunRelayInvite([]string{"--config", cfg, "--credential", "lab-pc"}, &out, &errOut); code != 0 {
		t.Fatalf("invite exit = %d, stderr=%s", code, errOut.String())
	}
	inv, err := connections.DecodeInvite(out.String())
	if err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if inv.Name != "lab-pc" || inv.Relay != "tls://relay.example:7443" || inv.Token != "secret" || inv.CAPEM == "" {
		t.Fatalf("invite = %+v", inv)
	}
	if inv.Platform != "lab-pc" {
		t.Fatalf("invite platform = %q, want lab-pc", inv.Platform)
	}
}

func TestRunRelayInviteFromCredentialsDir(t *testing.T) {
	dir := t.TempDir()
	cert := filepath.Join(dir, "relay.crt")
	if err := os.WriteFile(cert, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	credDir := filepath.Join(dir, "credentials.d")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "alice.toml"), []byte(`
[credentials.alice]
token = "alice-secret"
[[credentials.alice.consume]]
platform = "lab-pc"
endpoints = ["*"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "relay.toml")
	if err := os.WriteFile(cfg, []byte(`
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "`+filepath.ToSlash(cert)+`"
tls_key = "`+filepath.ToSlash(filepath.Join(dir, "relay.key"))+`"

[server]
public_url = "tls://relay.example:7443"

[auth]
credentials_dir = "`+filepath.ToSlash(credDir)+`"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunRelayInvite([]string{"--config", cfg, "--credential", "alice"}, &out, &errOut); code != 0 {
		t.Fatalf("invite exit = %d, stderr=%s", code, errOut.String())
	}
	inv, err := connections.DecodeInvite(out.String())
	if err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if inv.Name != "alice" || inv.Token != "alice-secret" {
		t.Fatalf("invite = %+v", inv)
	}
	if inv.Platform != "" {
		t.Fatalf("consume-only invite should carry no platform, got %q", inv.Platform)
	}
}

func TestRunRelayInvitePlatform(t *testing.T) {
	dir := t.TempDir()
	cert := filepath.Join(dir, "relay.crt")
	if err := os.WriteFile(cert, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokens := filepath.Join(dir, "tokens.toml")
	if err := os.WriteFile(tokens, []byte(`
[credentials.multi]
token = "multi-secret"
[[credentials.multi.publish]]
platform = "lab-a"
endpoints = ["*"]
[[credentials.multi.publish]]
platform = "lab-b"
endpoints = ["*"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "relay.toml")
	if err := os.WriteFile(cfg, []byte(`
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "`+filepath.ToSlash(cert)+`"
tls_key = "`+filepath.ToSlash(filepath.Join(dir, "relay.key"))+`"

[server]
public_url = "tls://relay.example:7443"

[auth]
tokens_file = "`+filepath.ToSlash(tokens)+`"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunRelayInvite([]string{"--config", cfg, "--credential", "multi"}, &out, &errOut); code != 0 {
		t.Fatalf("invite exit = %d, stderr=%s", code, errOut.String())
	}
	inv, err := connections.DecodeInvite(out.String())
	if err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if inv.Platform != "" {
		t.Fatalf("ambiguous publish platforms should embed none, got %q", inv.Platform)
	}

	out.Reset()
	errOut.Reset()
	if code := RunRelayInvite([]string{"--config", cfg, "--credential", "multi", "--platform", "bench-01"}, &out, &errOut); code != 0 {
		t.Fatalf("invite exit = %d, stderr=%s", code, errOut.String())
	}
	inv, err = connections.DecodeInvite(out.String())
	if err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if inv.Platform != "bench-01" {
		t.Fatalf("explicit platform = %q, want bench-01", inv.Platform)
	}
}
