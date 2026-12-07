package relay

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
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

func TestReadOnlyClientCannotWrite(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")

	client, ack := attachClient(t, addr, "tester-01/sv15", "bob-token", "ro")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s payload=%s", ack.Type, ack.Payload)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendFrame(t, client, protocol.Frame{Type: protocol.Tx, Payload: []byte("reboot\r")})
	f := recvType(t, client, protocol.Error)
	var e struct {
		Code string `json:"code"`
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "read_only" {
		t.Fatalf("code = %q, want read_only", e.Code)
	}
	// The bridge must never see the TX.
	_ = bridge.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if f, err := protocol.ReadFrame(bridge); err == nil {
		t.Fatalf("bridge received %s for a read-only client", f.Type)
	}
}

func TestUnknownDeviceIsNotFound(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	connectBridge(t, addr, "tester-01/sv15", "dev-token")

	_, resp := attachClient(t, addr, "tester-01/typo", "alice-token", "rw")
	if resp.Type != protocol.AttachErr {
		t.Fatalf("attach = %s, want ATTACH_ERR", resp.Type)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = resp.DecodeJSON(&e)
	if e.Code != "not_found" {
		t.Fatalf("code = %q, want not_found", e.Code)
	}
}

func TestDeviceClientAllowlist(t *testing.T) {
	toks := Tokens{
		Devices: map[string]DeviceACL{
			"lab/1": {Token: "dev-token", Clients: []string{"alice"}},
		},
		Clients: map[string]ClientACL{
			"alice": {Token: "alice-token", Devices: []string{"*/*"}, Mode: "rw"},
			"bob":   {Token: "bob-token", Devices: []string{"*/*"}, Mode: "rw"},
		},
	}
	addr := startServer(t, testConfig(), toks)
	connectBridge(t, addr, "lab/1", "dev-token")

	_, denied := attachClient(t, addr, "lab/1", "bob-token", "rw")
	if denied.Type != protocol.AttachErr {
		t.Fatalf("bob attach = %s, want ATTACH_ERR", denied.Type)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = denied.DecodeJSON(&e)
	if e.Code != "auth" {
		t.Fatalf("bob code = %q, want auth", e.Code)
	}

	_, ok := attachClient(t, addr, "lab/1", "alice-token", "rw")
	if ok.Type != protocol.AttachAck {
		t.Fatalf("alice attach = %s payload=%s", ok.Type, ok.Payload)
	}
}

func TestMissingACLModeIsReadOnly(t *testing.T) {
	toks := Tokens{
		Devices: map[string]DeviceACL{"lab/1": {Token: "dev-token"}},
		Clients: map[string]ClientACL{
			"carol": {Token: "carol-token", Devices: []string{"lab/*"}},
		},
	}
	addr := startServer(t, testConfig(), toks)
	connectBridge(t, addr, "lab/1", "dev-token")

	_, denied := attachClient(t, addr, "lab/1", "carol-token", "rw")
	if denied.Type != protocol.AttachErr {
		t.Fatalf("attach = %s, want ATTACH_ERR", denied.Type)
	}
	var e struct {
		Code string `json:"code"`
	}
	_ = denied.DecodeJSON(&e)
	if e.Code != "read_only" {
		t.Fatalf("code = %q, want read_only", e.Code)
	}
	if _, ack := attachClient(t, addr, "lab/1", "carol-token", "ro"); ack.Type != protocol.AttachAck {
		t.Fatalf("ro attach = %s payload=%s", ack.Type, ack.Payload)
	}
}

func TestBridgeErrorForwardedToClient(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")
	client, ack := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendJSONTo(t, bridge, protocol.Error, map[string]any{"code": "read_only", "message": "local share is read-only"})
	f := recvType(t, client, protocol.Error)
	var e struct {
		Code string `json:"code"`
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "read_only" {
		t.Fatalf("code = %q, want read_only", e.Code)
	}
}

func TestMalformedHeartbeatKeepsDeviceState(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")
	sendFrame(t, bridge, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("hello"))})
	sendFrame(t, bridge, protocol.Frame{Type: protocol.Heartbeat, Payload: []byte("not json")})
	recvType(t, bridge, protocol.HeartbeatAck)

	c := dial(t, addr)
	sendJSONTo(t, c, protocol.ListReq, map[string]any{"protocol": protocol.Version, "token": "alice-token"})
	f := recvType(t, c, protocol.ListResp)
	var resp struct {
		Devices []struct {
			NewestSeq uint64 `json:"newest_seq"`
			SerialOK  bool   `json:"serial_ok"`
		} `json:"devices"`
	}
	if err := f.DecodeJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Devices) != 1 {
		t.Fatalf("devices = %+v", resp.Devices)
	}
	if resp.Devices[0].NewestSeq != 5 || !resp.Devices[0].SerialOK {
		t.Fatalf("malformed heartbeat corrupted state: %+v", resp.Devices[0])
	}
}

func TestStreamStopPrecedesNextStreamStart(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01/sv15", "dev-token")

	c1, ack := attachClient(t, addr, "tester-01/sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendJSONTo(t, c1, protocol.Detach, map[string]any{"reason": "test"})

	var c2 net.Conn
	for i := 0; i < 500; i++ {
		c, resp := attachClient(t, addr, "tester-01/sv15", "bob-token", "ro")
		if resp.Type == protocol.AttachAck {
			c2 = c
			break
		}
		if resp.Type != protocol.AttachErr {
			t.Fatalf("unexpected attach response %s", resp.Type)
		}
		_ = c.Close()
		time.Sleep(time.Millisecond)
	}
	if c2 == nil {
		t.Fatal("second client never attached")
	}

	got := []protocol.Type{recv(t, bridge).Type, recv(t, bridge).Type, recv(t, bridge).Type}
	want := []protocol.Type{protocol.StreamStop, protocol.ReplayReq, protocol.StreamStart}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("bridge frame order = %v, want %v", got, want)
		}
	}
}

func TestMaxConnections(t *testing.T) {
	cfg := testConfig()
	cfg.Limits.MaxConnections = 1
	addr := startServer(t, cfg, testTokens())

	first := dial(t, addr)
	// Give the accept loop a moment to register the first connection.
	deadline := time.Now().Add(2 * time.Second)
	for {
		second := dial(t, addr)
		_ = second.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		f, err := protocol.ReadFrame(second)
		_ = second.Close()
		if err == nil {
			if f.Type != protocol.Error {
				t.Fatalf("second connection got %s, want ERROR", f.Type)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second connection was not rejected")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The first connection is still usable.
	sendJSONTo(t, first, protocol.ListReq, map[string]any{"protocol": protocol.Version, "token": "alice-token"})
	recvType(t, first, protocol.ListResp)
}

func TestClientPeerKeepsControlFramesAndByteBudget(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()

	cc := newClientPeer(nil, local, &writer{c: local}, "alice", "tester-01/sv15", "rw", 8<<10)
	for i := 0; i < 200; i++ {
		cc.enqueue(protocol.Frame{
			Type:    protocol.Data,
			Payload: protocol.DataPayload(uint64(i*4096), make([]byte, 4096)),
		})
	}
	cc.enqueue(protocol.Frame{Type: protocol.Status, Payload: []byte(`{"serial_ok":false}`)})
	cc.sendError("read_only", "client is read-only")

	if len(cc.ctrl) != 2 {
		t.Fatalf("control frames queued = %d, want 2 (control frames must never be dropped)", len(cc.ctrl))
	}
	cc.dataMu.Lock()
	queued := cc.dataBytes
	cc.dataMu.Unlock()
	if queued > 8<<10 {
		t.Fatalf("data queue holds %d bytes, budget is 8192", queued)
	}
	if cc.dropped.Load() == 0 {
		t.Fatal("expected DATA frames to be dropped")
	}
	gap := cc.takeGap()
	if gap.lost == 0 || gap.newest <= gap.oldest {
		t.Fatalf("gap accounting = %+v", gap)
	}
}

func TestLoadTokensRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	dup := write("dup.toml", `
[devices."a/1"]
token = "same"
[clients.one]
token = "same"
devices = ["a/*"]
mode = "rw"
`)
	if _, err := LoadTokens(dup); err == nil || !strings.Contains(err.Error(), "unique") {
		t.Fatalf("duplicate token err = %v", err)
	}

	placeholder := write("placeholder.toml", `
[devices."a/1"]
token = "REPLACE_DEVICE_TOKEN"
[clients.one]
token = "t"
devices = ["a/*"]
mode = "rw"
`)
	if _, err := LoadTokens(placeholder); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("placeholder err = %v", err)
	}

	badPattern := write("pattern.toml", `
[devices."a/1"]
token = "d"
[clients.one]
token = "t"
devices = ["a/["]
mode = "rw"
`)
	if _, err := LoadTokens(badPattern); err == nil || !strings.Contains(err.Error(), "invalid device pattern") {
		t.Fatalf("bad pattern err = %v", err)
	}

	good := write("good.toml", `
[devices."a/1"]
token = "d"
clients = ["one"]
[clients.one]
token = "t"
devices = ["a/*"]
mode = "rw"
[clients.two]
token = "t2"
devices = ["a/*"]
`)
	toks, err := LoadTokens(good)
	if err != nil {
		t.Fatalf("good file: %v", err)
	}
	if !toks.Devices["a/1"].AllowsClient("one") || toks.Devices["a/1"].AllowsClient("two") {
		t.Fatal("device client allowlist not applied")
	}
	if _, _, ok := toks.ClientAuth("t2"); !ok {
		t.Fatal("client auth failed")
	}
	two := toks.Clients["two"]
	if two.EffectiveMode() != "ro" || two.AllowsMode("rw") {
		t.Fatal("client without mode must be read-only")
	}
}

func TestRelayAddrUsesJoinHostPort(t *testing.T) {
	cfg := Default()
	cfg.Listen.Host = "::1"
	cfg.Listen.Port = 7443
	if got := cfg.Addr(); got != "[::1]:7443" {
		t.Fatalf("Addr() = %q, want [::1]:7443", got)
	}
	if _, err := ParseAddr("127.0.0.1"); err == nil {
		t.Fatal("ParseAddr should reject a missing port")
	}
	if got, err := ParseAddr("[::1]:7443"); err != nil || got != "[::1]:7443" {
		t.Fatalf("ParseAddr = %q, %v", got, err)
	}
}

func TestMultipleDevicesAreIsolated(t *testing.T) {
	toks := Tokens{
		Devices: map[string]DeviceACL{
			"lab/one": {Token: "dev-1"},
			"lab/two": {Token: "dev-2"},
		},
		Clients: map[string]ClientACL{
			"alice": {Token: "alice-token", Devices: []string{"lab/*"}, Mode: "rw"},
			"bob":   {Token: "bob-token", Devices: []string{"lab/*"}, Mode: "ro"},
		},
	}
	addr := startServer(t, testConfig(), toks)

	// Two bridges, two devices, one relay.
	b1 := connectBridge(t, addr, "lab/one", "dev-1")
	b2 := connectBridge(t, addr, "lab/two", "dev-2")

	c1, ack1 := attachClient(t, addr, "lab/one", "alice-token", "rw")
	if ack1.Type != protocol.AttachAck {
		t.Fatalf("attach lab/one = %s payload=%s", ack1.Type, ack1.Payload)
	}
	// Attaching to one device must not consume the other device's slot.
	c2, ack2 := attachClient(t, addr, "lab/two", "bob-token", "ro")
	if ack2.Type != protocol.AttachAck {
		t.Fatalf("attach lab/two = %s payload=%s", ack2.Type, ack2.Payload)
	}
	recvType(t, b1, protocol.ReplayReq)
	recvType(t, b1, protocol.StreamStart)
	recvType(t, b2, protocol.ReplayReq)
	recvType(t, b2, protocol.StreamStart)

	// Each device still allows only one client.
	if _, busy1 := attachClient(t, addr, "lab/one", "bob-token", "ro"); busy1.Type != protocol.AttachErr {
		t.Fatalf("second client on lab/one = %s, want ATTACH_ERR", busy1.Type)
	}
	if _, busy2 := attachClient(t, addr, "lab/two", "alice-token", "rw"); busy2.Type != protocol.AttachErr {
		t.Fatalf("second client on lab/two = %s, want ATTACH_ERR", busy2.Type)
	}

	// DATA stays on its own device.
	sendFrame(t, b1, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("one"))})
	f := recvType(t, c1, protocol.Data)
	if _, data, _ := protocol.ParseDataPayload(f.Payload); string(data) != "one" {
		t.Fatalf("client one got %q", data)
	}
	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if f, err := protocol.ReadFrame(c2); err == nil {
		t.Fatalf("lab/one DATA leaked to lab/two client: %s", f.Type)
	}

	sendFrame(t, b2, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("two"))})
	f = recvType(t, c2, protocol.Data)
	if _, data, _ := protocol.ParseDataPayload(f.Payload); string(data) != "two" {
		t.Fatalf("client two got %q", data)
	}

	// Losing one bridge only affects its own device.
	_ = b1.Close()
	f = recvType(t, c1, protocol.Error)
	var e struct {
		Code string `json:"code"`
	}
	_ = f.DecodeJSON(&e)
	if e.Code != "offline" {
		t.Fatalf("client one error = %q, want offline", e.Code)
	}
	sendFrame(t, b2, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(3, []byte("ok"))})
	f = recvType(t, c2, protocol.Data)
	if _, data, _ := protocol.ParseDataPayload(f.Payload); string(data) != "ok" {
		t.Fatalf("lab/two stopped working after lab/one disconnected: %q", data)
	}
}
