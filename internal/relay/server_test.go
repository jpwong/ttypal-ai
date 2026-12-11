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

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

func testTokens() Tokens {
	return Tokens{
		Credentials: map[string]Credential{
			"lab-pc": {
				Token: "dev-token",
				Publish: []Scope{
					{Platform: "tester-01", Endpoints: []string{"*"}},
				},
				Consume: []Scope{
					{Platform: "tester-01", Endpoints: []string{"*"}, Mode: "rw"},
				},
			},
			"alice": {
				Token: "alice-token",
				Consume: []Scope{
					{Platform: "tester-01", Endpoints: []string{"*"}, Mode: "rw"},
				},
			},
			"bob": {
				Token: "bob-token",
				Consume: []Scope{
					{Platform: "tester-01", Endpoints: []string{"*"}, Mode: "ro"},
				},
			},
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

func decodeCode(t *testing.T, f protocol.Frame) string {
	t.Helper()
	var e struct {
		Code string `json:"code"`
	}
	if err := f.DecodeJSON(&e); err != nil {
		t.Fatalf("decode error payload: %v", err)
	}
	return e.Code
}

func connectBridge(t *testing.T, addr, platform, endpoint, token string) net.Conn {
	t.Helper()
	c := dial(t, addr)
	sendJSONTo(t, c, protocol.Hello, map[string]any{
		"protocol":       protocol.Version,
		"platform_id":    platform,
		"endpoint_id":    endpoint,
		"token":          token,
		"boot_id":        "boot-1",
		"bridge_version": "test",
		"serial":         map[string]any{"port": "COM5", "baud": 1500000, "ok": true},
		"buffer":         map[string]any{"history_bytes": 1 << 20, "oldest_seq": 0, "newest_seq": 0},
	})
	recvType(t, c, protocol.HelloAck)
	return c
}

func attachClient(t *testing.T, addr, platform, endpoint, token, mode string) (net.Conn, protocol.Frame) {
	t.Helper()
	c := dial(t, addr)
	sendJSONTo(t, c, protocol.Attach, map[string]any{
		"protocol":    protocol.Version,
		"platform_id": platform,
		"endpoint_id": endpoint,
		"token":       token,
		"mode":        mode,
		"from_seq":    0,
		"client":      "test",
	})
	return c, recv(t, c)
}

func TestEndToEndForwarding(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	client, ack := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach response = %s payload=%s", ack.Type, ack.Payload)
	}
	recvType(t, bridge, protocol.ReplayReq)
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
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	_, ack := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("first attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	_, second := attachClient(t, addr, "tester-01", "sv15", "bob-token", "ro")
	if second.Type != protocol.AttachErr {
		t.Fatalf("second attach = %s, want ATTACH_ERR", second.Type)
	}
	if code := decodeCode(t, second); code != "busy" {
		t.Fatalf("code = %q, want busy", code)
	}
}

func TestAuthAndOfflineErrors(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())

	// Bad bridge token.
	bad := dial(t, addr)
	sendJSONTo(t, bad, protocol.Hello, map[string]any{
		"protocol": protocol.Version, "platform_id": "tester-01", "endpoint_id": "sv15", "token": "wrong",
	})
	if code := decodeCode(t, recvType(t, bad, protocol.HelloErr)); code != "auth" {
		t.Fatalf("hello error code = %q", code)
	}

	// Offline endpoint (free endpoint naming: a valid name that no bridge owns).
	_, offline := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
	if offline.Type != protocol.AttachErr {
		t.Fatalf("offline attach = %s", offline.Type)
	}
	if code := decodeCode(t, offline); code != "offline" {
		t.Fatalf("offline code = %q", code)
	}

	// Read-only credential asking for rw.
	connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	_, ro := attachClient(t, addr, "tester-01", "sv15", "bob-token", "rw")
	if ro.Type != protocol.AttachErr {
		t.Fatalf("ro attach = %s", ro.Type)
	}
	if code := decodeCode(t, ro); code != "read_only" {
		t.Fatalf("ro code = %q", code)
	}

	// Bad client token.
	_, badClient := attachClient(t, addr, "tester-01", "sv15", "nope", "rw")
	if badClient.Type != protocol.AttachErr {
		t.Fatalf("bad client attach = %s", badClient.Type)
	}
}

func TestPublishScopeDenied(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	c := dial(t, addr)
	// alice may consume but not publish.
	sendJSONTo(t, c, protocol.Hello, map[string]any{
		"protocol": protocol.Version, "platform_id": "tester-01", "endpoint_id": "sv15", "token": "alice-token",
	})
	f := recvType(t, c, protocol.HelloErr)
	if code := decodeCode(t, f); code != "not_allowed" {
		t.Fatalf("code = %q, want not_allowed", code)
	}
}

func TestConsumeScopeDenied(t *testing.T) {
	toks := testTokens()
	toks.Credentials["carol"] = Credential{
		Token: "carol-token",
		Consume: []Scope{
			{Platform: "other", Endpoints: []string{"*"}, Mode: "rw"},
		},
	}
	addr := startServer(t, testConfig(), toks)
	connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	_, resp := attachClient(t, addr, "tester-01", "sv15", "carol-token", "rw")
	if resp.Type != protocol.AttachErr {
		t.Fatalf("attach = %s, want ATTACH_ERR", resp.Type)
	}
	if code := decodeCode(t, resp); code != "not_allowed" {
		t.Fatalf("code = %q, want not_allowed", code)
	}
}

func TestListEndpoints(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	connectBridge(t, addr, "tester-01", "sv16", "dev-token")

	c := dial(t, addr)
	sendJSONTo(t, c, protocol.ListReq, map[string]any{
		"protocol": protocol.Version, "token": "alice-token",
	})
	f := recvType(t, c, protocol.ListResp)
	var resp protocol.ListResponse
	if err := f.DecodeJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.Credential != "alice" {
		t.Fatalf("credential = %q", resp.Credential)
	}
	if len(resp.Platforms) != 1 || resp.Platforms[0].PlatformID != "tester-01" {
		t.Fatalf("platforms = %+v", resp.Platforms)
	}
	eps := resp.Platforms[0].Endpoints
	if len(eps) != 2 || eps[0].EndpointID != "sv15" || eps[1].EndpointID != "sv16" {
		t.Fatalf("endpoints = %+v", eps)
	}
	if !eps[0].Online || eps[0].Busy || !eps[1].Online || eps[1].Busy {
		t.Fatalf("endpoint state = %+v", eps)
	}
}

func TestListFiltersByScope(t *testing.T) {
	toks := testTokens()
	toks.Credentials["eve"] = Credential{
		Token: "eve-token",
		Consume: []Scope{
			{Platform: "other", Endpoints: []string{"*"}, Mode: "ro"},
		},
	}
	addr := startServer(t, testConfig(), toks)
	connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	c := dial(t, addr)
	sendJSONTo(t, c, protocol.ListReq, map[string]any{"protocol": protocol.Version, "token": "eve-token"})
	f := recvType(t, c, protocol.ListResp)
	var resp protocol.ListResponse
	if err := f.DecodeJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Platforms) != 0 {
		t.Fatalf("platforms = %+v, want none", resp.Platforms)
	}
}

func TestLeaseExpires(t *testing.T) {
	cfg := testConfig()
	cfg.Limits.LeaseTTLS = 1
	addr := startServer(t, cfg, testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	client, ack := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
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
	if code := decodeCode(t, f); code != "lease_expired" {
		t.Fatalf("code = %q", code)
	}

	// Further TX is rejected.
	sendFrame(t, client, protocol.Frame{Type: protocol.Tx, Payload: []byte("x")})
	f = recv(t, client)
	if f.Type != protocol.Error {
		t.Fatalf("expected read_only error, got %s", f.Type)
	}
	if code := decodeCode(t, f); code != "read_only" {
		t.Fatalf("code = %q", code)
	}
}

func TestCredentialScopes(t *testing.T) {
	toks := testTokens()
	_, bridge, ok := toks.Auth("dev-token")
	if !ok || !bridge.CanPublish("tester-01", "sv15") || !bridge.CanPublish("tester-01", "anything") {
		t.Fatalf("bridge scopes wrong: %+v", bridge)
	}
	if !bridge.CanConsume("tester-01", "sv15", "rw") || !bridge.CanConsume("tester-01", "sv15", "ro") {
		t.Fatal("bridge should allow rw and ro consume")
	}
	_, alice, ok := toks.Auth("alice-token")
	if !ok || alice.CanPublish("tester-01", "sv15") {
		t.Fatalf("alice must not publish: %+v", alice)
	}
	if !alice.CanConsume("tester-01", "sv15", "rw") {
		t.Fatal("alice should allow rw consume")
	}
	_, bob, ok := toks.Auth("bob-token")
	if !ok || bob.CanConsume("tester-01", "sv15", "rw") || !bob.CanConsume("tester-01", "sv15", "ro") {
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
	raw, _ := json.Marshal(protocol.ListResponse{Platforms: []protocol.PlatformInfo{}})
	if string(raw) != `{"platforms":[]}` {
		t.Fatalf("json = %s", raw)
	}
}

func TestReadOnlyClientCannotWrite(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	client, ack := attachClient(t, addr, "tester-01", "sv15", "bob-token", "ro")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s payload=%s", ack.Type, ack.Payload)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendFrame(t, client, protocol.Frame{Type: protocol.Tx, Payload: []byte("reboot\r")})
	f := recvType(t, client, protocol.Error)
	if code := decodeCode(t, f); code != "read_only" {
		t.Fatalf("code = %q, want read_only", code)
	}
	// The bridge must never see the TX.
	_ = bridge.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if f, err := protocol.ReadFrame(bridge); err == nil {
		t.Fatalf("bridge received %s for a read-only client", f.Type)
	}
}

func TestUnknownEndpointIsOffline(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	_, resp := attachClient(t, addr, "tester-01", "typo", "alice-token", "rw")
	if resp.Type != protocol.AttachErr {
		t.Fatalf("attach = %s, want ATTACH_ERR", resp.Type)
	}
	if code := decodeCode(t, resp); code != "offline" {
		t.Fatalf("code = %q, want offline", code)
	}
}

func TestMissingConsumeModeIsReadOnly(t *testing.T) {
	toks := Tokens{
		Credentials: map[string]Credential{
			"lab-pc": {Token: "dev-token", Publish: []Scope{{Platform: "lab", Endpoints: []string{"*"}}}},
			"carol":  {Token: "carol-token", Consume: []Scope{{Platform: "lab", Endpoints: []string{"*"}}}},
		},
	}
	addr := startServer(t, testConfig(), toks)
	connectBridge(t, addr, "lab", "one", "dev-token")

	_, denied := attachClient(t, addr, "lab", "one", "carol-token", "rw")
	if denied.Type != protocol.AttachErr {
		t.Fatalf("attach = %s, want ATTACH_ERR", denied.Type)
	}
	if code := decodeCode(t, denied); code != "read_only" {
		t.Fatalf("code = %q, want read_only", code)
	}
	if _, ack := attachClient(t, addr, "lab", "one", "carol-token", "ro"); ack.Type != protocol.AttachAck {
		t.Fatalf("ro attach = %s payload=%s", ack.Type, ack.Payload)
	}
}

func TestBridgeErrorForwardedToClient(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	client, ack := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendJSONTo(t, bridge, protocol.Error, map[string]any{"code": "read_only", "message": "local share is read-only"})
	f := recvType(t, client, protocol.Error)
	if code := decodeCode(t, f); code != "read_only" {
		t.Fatalf("code = %q, want read_only", code)
	}
}

func TestMalformedHeartbeatKeepsDeviceState(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")
	sendFrame(t, bridge, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("hello"))})
	sendFrame(t, bridge, protocol.Frame{Type: protocol.Heartbeat, Payload: []byte("not json")})
	recvType(t, bridge, protocol.HeartbeatAck)

	c := dial(t, addr)
	sendJSONTo(t, c, protocol.ListReq, map[string]any{"protocol": protocol.Version, "token": "alice-token"})
	f := recvType(t, c, protocol.ListResp)
	var resp protocol.ListResponse
	if err := f.DecodeJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Platforms) != 1 || len(resp.Platforms[0].Endpoints) != 1 {
		t.Fatalf("platforms = %+v", resp.Platforms)
	}
	if resp.Platforms[0].Endpoints[0].NewestSeq != 5 || !resp.Platforms[0].Endpoints[0].SerialOK {
		t.Fatalf("malformed heartbeat corrupted state: %+v", resp.Platforms[0].Endpoints[0])
	}
}

func TestStreamStopPrecedesNextStreamStart(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "sv15", "dev-token")

	c1, ack := attachClient(t, addr, "tester-01", "sv15", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s", ack.Type)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)

	sendJSONTo(t, c1, protocol.Detach, map[string]any{"reason": "test"})

	var c2 net.Conn
	for i := 0; i < 500; i++ {
		c, resp := attachClient(t, addr, "tester-01", "sv15", "bob-token", "ro")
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

	sendJSONTo(t, first, protocol.ListReq, map[string]any{"protocol": protocol.Version, "token": "alice-token"})
	recvType(t, first, protocol.ListResp)
}

func TestClientPeerKeepsControlFramesAndByteBudget(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()

	cc := newClientPeer(nil, local, &writer{c: local}, "alice", endpointKey{Platform: "tester-01", Endpoint: "sv15"}, "rw", 8<<10)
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
[credentials.one]
token = "same"
[[credentials.one.publish]]
platform = "a"
endpoints = ["*"]
[credentials.two]
token = "same"
[[credentials.two.consume]]
platform = "a"
endpoints = ["*"]
`)
	if _, err := LoadTokens(dup); err == nil || !strings.Contains(err.Error(), "unique") {
		t.Fatalf("duplicate token err = %v", err)
	}

	placeholder := write("placeholder.toml", `
[credentials.one]
token = "REPLACE_ME"
[[credentials.one.publish]]
platform = "a"
endpoints = ["*"]
`)
	if _, err := LoadTokens(placeholder); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("placeholder err = %v", err)
	}

	badPattern := write("pattern.toml", `
[credentials.one]
token = "d"
[[credentials.one.publish]]
platform = "a"
endpoints = ["a/["]
`)
	if _, err := LoadTokens(badPattern); err == nil || !strings.Contains(err.Error(), "invalid publish endpoint pattern") {
		t.Fatalf("bad pattern err = %v", err)
	}

	badMode := write("mode.toml", `
[credentials.one]
token = "d"
[[credentials.one.consume]]
platform = "a"
endpoints = ["*"]
mode = "write"
`)
	if _, err := LoadTokens(badMode); err == nil || !strings.Contains(err.Error(), "mode must be rw or ro") {
		t.Fatalf("bad mode err = %v", err)
	}

	good := write("good.toml", `
[credentials.one]
token = "d"
[[credentials.one.publish]]
platform = "a"
endpoints = ["sv*"]
[[credentials.one.consume]]
platform = "a"
endpoints = ["*"]
mode = "rw"
[credentials.two]
token = "t2"
[[credentials.two.consume]]
platform = "a"
endpoints = ["*"]
`)
	toks, err := LoadTokens(good)
	if err != nil {
		t.Fatalf("good file: %v", err)
	}
	if _, _, ok := toks.Auth("t2"); !ok {
		t.Fatal("token auth failed")
	}
	one, _ := toks.CredentialFor("one")
	if !one.CanPublish("a", "sv15") || one.CanPublish("a", "uart0") {
		t.Fatalf("publish pattern not applied: %+v", one)
	}
	two, _ := toks.CredentialFor("two")
	if two.CanConsume("a", "sv15", "rw") || !two.CanConsume("a", "sv15", "ro") {
		t.Fatal("consume without mode must be read-only")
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

func TestMultipleEndpointsAreIsolated(t *testing.T) {
	toks := Tokens{
		Credentials: map[string]Credential{
			"lab-pc": {Token: "dev-token", Publish: []Scope{{Platform: "lab", Endpoints: []string{"*"}}}},
			"alice":  {Token: "alice-token", Consume: []Scope{{Platform: "lab", Endpoints: []string{"*"}, Mode: "rw"}}},
			"bob":    {Token: "bob-token", Consume: []Scope{{Platform: "lab", Endpoints: []string{"*"}, Mode: "ro"}}},
		},
	}
	addr := startServer(t, testConfig(), toks)

	// Two endpoints on the same platform, two bridges, one relay.
	b1 := connectBridge(t, addr, "lab", "one", "dev-token")
	b2 := connectBridge(t, addr, "lab", "two", "dev-token")

	c1, ack1 := attachClient(t, addr, "lab", "one", "alice-token", "rw")
	if ack1.Type != protocol.AttachAck {
		t.Fatalf("attach lab/one = %s payload=%s", ack1.Type, ack1.Payload)
	}
	// Attaching to one endpoint must not consume the other endpoint's slot.
	c2, ack2 := attachClient(t, addr, "lab", "two", "bob-token", "ro")
	if ack2.Type != protocol.AttachAck {
		t.Fatalf("attach lab/two = %s payload=%s", ack2.Type, ack2.Payload)
	}
	recvType(t, b1, protocol.ReplayReq)
	recvType(t, b1, protocol.StreamStart)
	recvType(t, b2, protocol.ReplayReq)
	recvType(t, b2, protocol.StreamStart)

	// Each endpoint still allows only one client.
	if _, busy1 := attachClient(t, addr, "lab", "one", "bob-token", "ro"); busy1.Type != protocol.AttachErr {
		t.Fatalf("second client on lab/one = %s, want ATTACH_ERR", busy1.Type)
	}
	if _, busy2 := attachClient(t, addr, "lab", "two", "alice-token", "rw"); busy2.Type != protocol.AttachErr {
		t.Fatalf("second client on lab/two = %s, want ATTACH_ERR", busy2.Type)
	}

	// DATA stays on its own endpoint.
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

	// Losing one bridge only affects its own endpoint.
	_ = b1.Close()
	f = recvType(t, c1, protocol.Error)
	if code := decodeCode(t, f); code != "offline" {
		t.Fatalf("client one error = %q, want offline", code)
	}
	sendFrame(t, b2, protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(3, []byte("ok"))})
	f = recvType(t, c2, protocol.Data)
	if _, data, _ := protocol.ParseDataPayload(f.Payload); string(data) != "ok" {
		t.Fatalf("lab/two stopped working after lab/one disconnected: %q", data)
	}
}

func TestFreeEndpointName(t *testing.T) {
	addr := startServer(t, testConfig(), testTokens())
	bridge := connectBridge(t, addr, "tester-01", "my-board", "dev-token")
	_, ack := attachClient(t, addr, "tester-01", "my-board", "alice-token", "rw")
	if ack.Type != protocol.AttachAck {
		t.Fatalf("attach = %s payload=%s", ack.Type, ack.Payload)
	}
	recvType(t, bridge, protocol.ReplayReq)
	recvType(t, bridge, protocol.StreamStart)
}
