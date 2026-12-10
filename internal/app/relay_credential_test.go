package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRelayCredentialAddListRevoke(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials.d")
	var out, errOut bytes.Buffer

	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice",
		"--consume", "lab-pc/sv*", "--no-reload",
	}, &out, &errOut); code != 0 {
		t.Fatalf("add exit = %d, stderr=%s", code, errOut.String())
	}
	token := strings.TrimSpace(out.String())
	if !strings.HasPrefix(token, "ttypal_") {
		t.Fatalf("token = %q, want ttypal_ prefix", token)
	}
	path := filepath.Join(dir, "alice.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[credentials.alice]") || !strings.Contains(string(data), "lab-pc") {
		t.Fatalf("credential file = %s", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
		}
	}

	out.Reset()
	errOut.Reset()
	if code := RunRelayCredential([]string{"list", "--dir", dir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, errOut.String())
	}
	var listed struct {
		Credentials []struct {
			Name    string `json:"name"`
			Consume []struct {
				Platform  string   `json:"platform"`
				Endpoints []string `json:"endpoints"`
				Mode      string   `json:"mode"`
			} `json:"consume"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v (%s)", err, out.String())
	}
	if len(listed.Credentials) != 1 || listed.Credentials[0].Name != "alice" {
		t.Fatalf("listed = %+v", listed)
	}
	if got := listed.Credentials[0].Consume; len(got) != 1 || got[0].Platform != "lab-pc" || got[0].Mode != "ro" {
		t.Fatalf("consume = %+v", got)
	}

	out.Reset()
	errOut.Reset()
	if code := RunRelayCredential([]string{
		"revoke", "--dir", dir, "--name", "alice", "--no-reload",
	}, &out, &errOut); code != 0 {
		t.Fatalf("revoke exit = %d, stderr=%s", code, errOut.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("credential file still exists: %v", err)
	}

	out.Reset()
	errOut.Reset()
	if code := RunRelayCredential([]string{"list", "--dir", dir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("empty list exit = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"credentials": []`) {
		t.Fatalf("empty list = %s", out.String())
	}
}

func TestRelayCredentialAddRefusesLegacyName(t *testing.T) {
	root := t.TempDir()
	credDir := filepath.Join(root, "credentials.d")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokens := filepath.Join(root, "tokens.toml")
	if err := os.WriteFile(tokens, []byte(`
[credentials.alice]
token = "legacy-token"
[[credentials.alice.consume]]
platform = "lab-pc"
endpoints = ["*"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "relay.toml")
	if err := os.WriteFile(cfg, []byte(`
[listen]
host = "127.0.0.1"
port = 7443
tls_cert = "/tmp/nonexistent.crt"
tls_key = "/tmp/nonexistent.key"

[auth]
tokens_file = "`+filepath.ToSlash(tokens)+`"
credentials_dir = "`+filepath.ToSlash(credDir)+`"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunRelayCredential([]string{
		"add", "--config", cfg, "--name", "alice", "--consume", "lab-pc/*", "--no-reload",
	}, &out, &errOut); code != 1 {
		t.Fatalf("add exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "already defined") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if _, err := os.Stat(filepath.Join(credDir, "alice.toml")); !os.IsNotExist(err) {
		t.Fatalf("credential file was written despite the conflict: %v", err)
	}
}

func TestRelayCredentialAddValidation(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer

	if code := RunRelayCredential([]string{"add", "--dir", dir, "--name", "alice"}, &out, &errOut); code != 2 {
		t.Fatalf("no scope exit = %d, want 2", code)
	}
	errOut.Reset()
	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice", "--publish", "lab-pc/sv*@rw",
	}, &out, &errOut); code != 2 {
		t.Fatalf("publish mode exit = %d, want 2", code)
	}
	errOut.Reset()
	if code := RunRelayCredential([]string{"add", "--dir", dir, "--name", "bad/name", "--consume", "lab-pc/*"}, &out, &errOut); code != 2 {
		t.Fatalf("bad name exit = %d, want 2", code)
	}
}

func TestRelayCredentialAddForceAndStdin(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer

	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice", "--consume", "lab-pc/*", "--no-reload",
	}, &out, &errOut); code != 0 {
		t.Fatalf("add exit = %d, stderr=%s", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice", "--consume", "lab-pc/*", "--no-reload",
	}, &out, &errOut); code != 1 {
		t.Fatalf("duplicate add exit = %d, want 1", code)
	}

	old := credentialStdin
	credentialStdin = strings.NewReader("custom-token\n")
	t.Cleanup(func() { credentialStdin = old })
	out.Reset()
	errOut.Reset()
	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice", "--consume", "lab-pc/*",
		"--token-stdin", "--force", "--no-reload",
	}, &out, &errOut); code != 0 {
		t.Fatalf("force add exit = %d, stderr=%s", code, errOut.String())
	}
	if strings.Contains(out.String(), "custom-token") {
		t.Fatalf("token from stdin echoed to stdout: %q", out.String())
	}
	data, err := os.ReadFile(filepath.Join(dir, "alice.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `token = "custom-token"`) {
		t.Fatalf("credential file = %s", data)
	}
}

func TestRelayCredentialReloadSignalsPID(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "relay.pid")
	if err := os.WriteFile(pidFile, []byte("4242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := reloadSignal
	var got int
	reloadSignal = func(pid int) error {
		got = pid
		return nil
	}
	t.Cleanup(func() { reloadSignal = old })

	var out, errOut bytes.Buffer
	if code := RunRelayCredential([]string{
		"add", "--dir", dir, "--name", "alice", "--consume", "lab-pc/*",
		"--pid-file", pidFile,
	}, &out, &errOut); code != 0 {
		t.Fatalf("add exit = %d, stderr=%s", code, errOut.String())
	}
	if got != 4242 {
		t.Fatalf("signalled pid = %d, want 4242", got)
	}
	if !strings.Contains(errOut.String(), "wrote") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestRelayCredentialRevokeRefusesSharedFile(t *testing.T) {
	dir := t.TempDir()
	content := `
[credentials.alice]
token = "alice-token"
[[credentials.alice.consume]]
platform = "lab-pc"
endpoints = ["*"]

[credentials.bob]
token = "bob-token"
[[credentials.bob.consume]]
platform = "lab-pc"
endpoints = ["*"]
`
	if err := os.WriteFile(filepath.Join(dir, "alice.toml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := RunRelayCredential([]string{
		"revoke", "--dir", dir, "--name", "alice", "--no-reload",
	}, &out, &errOut); code != 1 {
		t.Fatalf("revoke exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "refusing") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestRunRelayReload(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "relay.pid")
	if err := os.WriteFile(pidFile, []byte("777\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := reloadSignal
	var got int
	reloadSignal = func(pid int) error {
		got = pid
		return nil
	}
	t.Cleanup(func() { reloadSignal = old })

	var out, errOut bytes.Buffer
	if code := RunRelayReload([]string{"--pid-file", pidFile}, &out, &errOut); code != 0 {
		t.Fatalf("reload exit = %d, stderr=%s", code, errOut.String())
	}
	if got != 777 {
		t.Fatalf("pid = %d, want 777", got)
	}
	if !strings.Contains(out.String(), "777") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestParseScopes(t *testing.T) {
	pub, err := parsePublishScope("lab-pc/sv*,sv15")
	if err != nil {
		t.Fatal(err)
	}
	if pub.Platform != "lab-pc" || len(pub.Endpoints) != 2 || pub.Mode != "" {
		t.Fatalf("publish = %+v", pub)
	}
	ro, err := parseConsumeScope("lab-pc/*")
	if err != nil {
		t.Fatal(err)
	}
	if ro.Mode != "ro" {
		t.Fatalf("consume mode = %q, want ro", ro.Mode)
	}
	rw, err := parseConsumeScope("lab-pc/*@rw")
	if err != nil {
		t.Fatal(err)
	}
	if rw.Mode != "rw" {
		t.Fatalf("consume mode = %q, want rw", rw.Mode)
	}
	if _, err := parseConsumeScope("lab-pc/*@bogus"); err == nil {
		t.Fatal("bogus mode accepted")
	}
	if _, err := parseConsumeScope("no-slash"); err == nil {
		t.Fatal("missing slash accepted")
	}
}
