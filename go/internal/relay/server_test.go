package relay

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/protocol"
)

func testTokens() Tokens {
	return Tokens{
		Devices: map[string]DeviceACL{
			"tester-01/sv15": {Token: "dev-token"},
		},
		Clients: map[string]ClientACL{
			"alice": {Token: "alice-token", Devices: []string{"tester-01/*"}, Mode: "rw"},
			"bob":   {Token: "bob-token", Devices: []string{"tester-01/*"}, Mode: "ro"},
		},
	}
}

func testConfig() Config {
	cfg := Default()
	cfg.Limits.HeartbeatTimeoutS = 10
	cfg.Limits.LeaseTTLS = 10
	return cfg
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func startServer(t *testing.T, cfg Config, tokens Tokens) string {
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
	return ln.Addr().String()
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func sendJSONTo(t *testing.T, c net.Conn, typ protocol.Type, v any) {
	t.Helper()
	f, err := protocol.NewJSONFrame(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := protocol.WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
}

func sendFrame(t *testing.T, c net.Conn, f protocol.Frame) {
	t.Helper()
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := protocol.WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
}

func recv(t *testing.T, c net.Conn) protocol.Frame {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	f, err := protocol.ReadFrame(c)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return f
}

func recvType(t *testing.T, c net.Conn, want protocol.Type) protocol.Frame {
	t.Helper()
	f := recv(t, c)
	if f.Type != want {
		t.Fatalf("frame type = %s, want %s", f.Type, want)
	}
	return f
}

func connectBridge(t *testing.T, addr, deviceID, token string) net.Conn {
	t.Helper()
	c := dial(t, addr)
	sendJSONTo(t, c, protocol.Hello, map[string]any{
		"protocol":       protocol.Version,
		"role":           "bridge",
		"device_id":      deviceID,
		"token":          token,
		"boot_id":        "boot-1",
		"bridge_version": "test",
		"serial":         map[string]any{"port": "COM5", "baud": 1500000, "ok": true},
		"buffer":         map[string]any{"history_bytes": 1 << 20, "oldest_seq": 0, "newest_seq": 0},
	})
	recvType(t, c, protocol.HelloAck)
	return c
}

func attachClient(t *testing.T, addr, deviceID, token, mode string) (net.Conn, protocol.Frame) {
	t.Helper()
	c := dial(t, addr)
	sendJSONTo(t, c, protocol.Attach, map[string]any{
		"protocol":  protocol.Version,
		"role":      "client",
		"device_id": deviceID,
		"token":     token,
		"mode":      mode,
		"from_seq":  0,
		"client":    "test",
	})
	return c, recv(t, c)
}

func TestEndToEndForwarding(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")

	client, ack := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach response = %s payload=%s", ack.Type, ack.Payload)
	}
	if v := recvType(t, bridge, protocol.ReplayReq); v.Type != protocol.ReplayReq {
		t.Fatal("missing replay request")
	}
	recvType(t, bridge, protocol.StreamStart)

	// bridge -> relay -> client
	bridgeData := protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("hello"))}
	sendFrame(t, bridge, bridgeData)
	f := recvType(t, client, protocol.Data)
	seq, data, err := protocol.ParseDataPayload(f.Payload)
	if err != nil || seq != 0 || string(data) != "hello" {
		t.Fatalf("client data seq=%d %q err=%v", seq, data, err)
	}

	// client -> relay -> bridge
	sendFrame(t, client, protocol.Frame{Type: protocol.Tx, Payload: []byte("ls\r")})
	f = recvType(t, bridge, protocol.Tx)
	if string(f.Payload) != "ls\r" {
		t.Fatalf("bridge TX = %q", f.Payload)
	}

	// TX_ACK and STATUS are forwarded to the client.
	sendJSONTo(t, bridge, protocol.TxAck, map[string]any{"bytes": 3})
	recvType(t, client, protocol.TxAck)
	sendJSONTo(t, bridge, protocol.Status, map[string]any{"serial_ok": false, "port": "COM5"})
	recvType(t, client, protocol.Status)

	// DETACH stops the stream on the bridge.
	sendJSONTo(t, client, protocol.Detach, map[string]any{"reason": "test"})
	recvType(t, bridge, protocol.StreamStop)
}

func TestBusySecondClient(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")
	_, ack := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("first attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	_, second := attachClient(t, addr, "tester-01/sv15", "bob-token", "ro")
	if second.Type != protocol.AttachErr {
		t.Fatalf("second attach = %s, want ATTACH_ERR", second.Type)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = second.DecodeJSON(&e)
	if e.Code != "busy" {
		t.Fatalf("code = %q, want busy", e.Code)
	}
}

func TestAuthAndOfflineErrors(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())

	// Bad device token.
	bad := dial(t, addr)
	sendJSONTo(t, bad, protocol.Hello, map[string]any{
		"protocol": protocol.Version, "role": "bridge",
		"device_id": "tester-01/sv15", "token": "wrong",
	})
	f := recvType(t, bad, protocol.HelloErr)
	var e struct {
		Code string `json:"code"`
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "auth" {
		t.Fatalf("hello error code = %q", e.Code)
	}

	// Offline device.
	_, offline := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if offline.Type != protocol.AttachErr {
		t.Fatalf("offline attach = %s", offline.Type)
	}

	// Read-only token asking for rw.
	connectBridge(t, addr, "tester-01/sv15", "dev-token")
	_, ro := attachClient(t, addr, "tester-01/sv15", "bob-token", "rw")
	if ro.Type != protocol.AttachErr {
		t.Fatalf("ro attach = %s", ro.Type)
	}
	_ = ro.DecodeJSON(&e)
	if e.Code != "read_only" {
		t.Fatalf("ro code = %q", e.Code)
	}

	// Bad client token.
	_, badClient := attachClient(t, addr, "tester-01/sv15", "nope", "rw")
	if badClient.Type != protocol.AttachErr {
		t.Fatalf("bad client attach = %s", badClient.Type)
	}
}

func TestListDevices(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	connectBridge(t, addr, "tester-01/sv15", "dev-token")

	c := dial(t, addr)
	sendJSONTo(t, c, protocol.ListReq, map[string]any{
		"protocol": protocol.Version, "token": "alice-token",
	})
	f := recvType(t, c, protocol.ListResp)
	var resp struct {
		Devices []struct {
			DeviceID string `json:"device_id"`
			Online   bool   `json:"online"`
			Busy     bool   `json:"busy"`
		} `json:"devices"`
	}
	if err := f.DecodeJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Devices) != 1 || resp.Devices[0].DeviceID != "tester-01/sv15" || !resp.Devices[0].Online || resp.Devices[0].Busy {
		t.Fatalf("list response = %+v", resp)
	}
}

func TestLeaseExpires(t *testing.T) {
	cfg := testConfig()
	cfg.Limits.LeaseTTLS = 1
	addr := startServer(t, cfg, testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")
	client, ack := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	// No heartbeats: the lease expires and the relay tells the client.
	f := recv(t, client)
	if f.Type != protocol.Error {
		t.Fatalf("expected lease error, got %s", f.Type)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "lease_expired" {
		t.Fatalf("code = %q", e.Code)
	}

	// Further TX is rejected.
	sendFrame(t, client, protocol.Frame{Type: protocol.Tx, Payload: []byte("x")})
	f = recv(t, client)
	if f.Type != protocol.Error {
		t.Fatalf("expected read_only error, got %s", f.Type)
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "read_only" {
		t.Fatalf("code = %q", e.Code)
	}
}

func TestTokenACL(t *testing.T) {
	toks := testTokens()
	_, alice, ok := toks.ClientAuth("alice-token")
	if !ok || !alice.Allows("tester-01/sv15") || alice.Allows("tester-02/sv15") {
		t.Fatalf("alice ACL wrong: %+v", alice)
	}
	if !alice.AllowsMode("rw") || !alice.AllowsMode("ro") {
		t.Fatal("alice should allow rw and ro")
	}
	_, bob, ok := toks.ClientAuth("bob-token")
	if !ok || bob.AllowsMode("rw") || !bob.AllowsMode("ro") {
		t.Fatal("bob should be ro only")
	}
}

func TestRelayConfigValidation(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Fatal("want error without TLS/tokens")
	}
	cfg.Listen.TLSCert = "cert.pem"
	cfg.Listen.TLSKey = "key.pem"
	cfg.Auth.TokensFile = "tokens.toml"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.HeartbeatS != 5 || cfg.Limits.MaxReplayBytes != 4<<20 {
		t.Fatalf("defaults = %+v", cfg.Limits)
	}
}

func TestListResponseJSON(t *testing.T) {
	// Guards against accidentally encoding zero values differently.
	raw, _ := json.Marshal(map[string]any{"devices": []any{}})
	if string(raw) != `{"devices":[]}` {
		t.Fatalf("json = %s", raw)
	}
}
