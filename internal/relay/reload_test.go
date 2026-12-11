package relay

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

func startReloadServer(t *testing.T, cfg Config, tokens Tokens) (string, *Server) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := New(cfg, tokens, discardLogger())
	go func() { _ = srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
	})
	return ln.Addr().String(), srv
}

func TestServerReloadAddAndRevoke(t *testing.T) {
	dir := t.TempDir()
	writeTomlFile(t, filepath.Join(dir, "bob.toml"), bobCredential)

	cfg := testConfig()
	cfg.Auth = Auth{CredentialsDir: dir}
	tokens, _, err := LoadAuth(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	addr, srv := startReloadServer(t, cfg, tokens)
	bridge := connectBridge(t, addr, "lab-pc", "sv15", "bob-token")

	writeTomlFile(t, filepath.Join(dir, "carol.toml"), `
[credentials.carol]
token = "carol-token"
[[credentials.carol.consume]]
platform = "lab-pc"
endpoints = ["*"]
mode = "ro"
`)
	if err := srv.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := srv.Generation(); got != 1 {
		t.Fatalf("generation = %d, want 1", got)
	}
	if got := srv.CredentialCount(); got != 2 {
		t.Fatalf("credential count = %d, want 2", got)
	}

	client, ack := attachClient(t, addr, "lab-pc", "sv15", "carol-token", "ro")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach after add = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)
	_ = client.Close()

	// Revoke carol. New handshakes are rejected; the file is gone.
	if err := os.Remove(filepath.Join(dir, "carol.toml")); err != nil {
		t.Fatal(err)
	}
	if err := srv.Reload(); err != nil {
		t.Fatalf("Reload after revoke: %v", err)
	}
	if got := srv.Generation(); got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}
	_, denied := attachClient(t, addr, "lab-pc", "sv15", "carol-token", "ro")
	if denied.Type != protocol.AttachErr {
		t.Fatalf("attach after revoke = %s, want ATTACH_ERR", denied.Type)
	}
	if code := decodeCode(t, denied); code != "auth" {
		t.Fatalf("code = %q, want auth", code)
	}
}

func TestServerReloadKeepsPreviousOnError(t *testing.T) {
	dir := t.TempDir()
	writeTomlFile(t, filepath.Join(dir, "bob.toml"), bobCredential)

	cfg := testConfig()
	cfg.Auth = Auth{CredentialsDir: dir}
	tokens, _, err := LoadAuth(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	_, srv := startReloadServer(t, cfg, tokens)

	writeTomlFile(t, filepath.Join(dir, "broken.toml"), "[credentials.broken\n")
	if err := srv.Reload(); err == nil {
		t.Fatal("Reload succeeded on a malformed file")
	}
	if got := srv.Generation(); got != 0 {
		t.Fatalf("generation = %d, want 0", got)
	}
	if _, _, ok := srv.auth("bob-token"); !ok {
		t.Fatal("previous credential table was lost after a failed reload")
	}
}

func TestServerReloadConcurrentAuth(t *testing.T) {
	dir := t.TempDir()
	writeTomlFile(t, filepath.Join(dir, "bob.toml"), bobCredential)

	cfg := testConfig()
	cfg.Auth = Auth{CredentialsDir: dir}
	tokens, _, err := LoadAuth(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	_, srv := startReloadServer(t, cfg, tokens)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, _, ok := srv.auth("bob-token"); !ok {
				t.Error("bob token rejected during reload")
			}
		}()
		go func() {
			defer wg.Done()
			if err := srv.Reload(); err != nil {
				t.Errorf("Reload: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestServerReloadMultipleCredentialsInOneFile(t *testing.T) {
	dir := t.TempDir()
	writeTomlFile(t, filepath.Join(dir, "one.toml"), bobCredential+`
[credentials.carol]
token = "carol-token"
[[credentials.carol.consume]]
platform = "lab-pc"
endpoints = ["*"]
`)
	cfg := testConfig()
	cfg.Auth = Auth{CredentialsDir: dir}
	tokens, _, err := LoadAuth(cfg.Auth)
	if err != nil {
		t.Fatalf("LoadAuth: %v", err)
	}
	if len(tokens.Credentials) != 2 {
		t.Fatalf("credentials = %d, want 2", len(tokens.Credentials))
	}
	if !strings.Contains(strings.Join(sortedKeys(tokens.Credentials), ","), "bob,carol") {
		t.Fatalf("names = %v", sortedKeys(tokens.Credentials))
	}
}
