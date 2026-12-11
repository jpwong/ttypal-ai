package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// pipeDialer hands one end of net.Pipe to the client and runs serve on the
// other end, one goroutine per connection.
type pipeDialer struct {
	mu    sync.Mutex
	calls int
	serve func(conn net.Conn, n int)
}

func (d *pipeDialer) Dial(context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	d.mu.Lock()
	d.calls++
	n := d.calls
	d.mu.Unlock()
	go func() {
		defer server.Close()
		d.serve(server, n)
	}()
	return client, nil
}

func (d *pipeDialer) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

type testHandler struct {
	acks chan struct{}
	tx   chan []byte
}

func newTestHandler() *testHandler {
	return &testHandler{acks: make(chan struct{}, 8), tx: make(chan []byte, 8)}
}

func (h *testHandler) Hello() (any, error) {
	return map[string]any{
		"protocol":    protocol.Version,
		"platform_id": "tester-01",
		"endpoint_id": "sv15",
		"token":       "test-token",
	}, nil
}

func (h *testHandler) Heartbeat() (any, error) {
	return map[string]any{"rx_seq": 0}, nil
}

func (h *testHandler) OnHelloAck(protocol.Frame, Sender) error {
	select {
	case h.acks <- struct{}{}:
	default:
	}
	return nil
}

func (h *testHandler) OnFrame(f protocol.Frame, _ Sender) error {
	if f.Type == protocol.Tx {
		h.tx <- append([]byte(nil), f.Payload...)
	}
	return nil
}

func (h *testHandler) OnDisconnect(error) {}

func testConfig() Config {
	return Config{
		HandshakeTimeout:  time.Second,
		HeartbeatInterval: 20 * time.Millisecond,
		HeartbeatTimeout:  300 * time.Millisecond,
		MinBackoff:        time.Millisecond,
		MaxBackoff:        5 * time.Millisecond,
	}
}

func waitAck(t *testing.T, h *testHandler) {
	t.Helper()
	select {
	case <-h.acks:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HELLO_ACK")
	}
}

// handshake reads HELLO and replies HELLO_ACK.
func handshake(conn net.Conn) bool {
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	f, err := protocol.ReadFrame(conn)
	if err != nil || f.Type != protocol.Hello {
		return false
	}
	ack, err := protocol.NewJSONFrame(protocol.HelloAck, map[string]any{"protocol": protocol.Version})
	if err != nil {
		return false
	}
	if err := protocol.WriteFrame(conn, ack); err != nil {
		return false
	}
	_ = conn.SetDeadline(time.Time{})
	return true
}

func echoHeartbeats(conn net.Conn) {
	for {
		f, err := protocol.ReadFrame(conn)
		if err != nil {
			return
		}
		if f.Type != protocol.Heartbeat {
			continue
		}
		ack, err := protocol.NewJSONFrame(protocol.HeartbeatAck, json.RawMessage(f.Payload))
		if err != nil {
			return
		}
		if err := protocol.WriteFrame(conn, ack); err != nil {
			return
		}
	}
}

func TestHandshakeAndFrameDispatch(t *testing.T) {
	d := &pipeDialer{}
	d.serve = func(conn net.Conn, _ int) {
		if !handshake(conn) {
			return
		}
		tx := protocol.Frame{Type: protocol.Tx, Payload: []byte("ls\r")}
		if err := protocol.WriteFrame(conn, tx); err != nil {
			return
		}
		echoHeartbeats(conn)
	}

	h := newTestHandler()
	c := NewClient(d.Dial, testConfig(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, h) }()

	waitAck(t, h)
	select {
	case got := <-h.tx:
		if string(got) != "ls\r" {
			t.Fatalf("TX payload = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for TX frame")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}
}

func TestReconnectsAfterDisconnect(t *testing.T) {
	var handshakes atomic.Int32
	d := &pipeDialer{}
	d.serve = func(conn net.Conn, n int) {
		if !handshake(conn) {
			return
		}
		handshakes.Add(1)
		if n == 1 {
			time.Sleep(20 * time.Millisecond)
			return // drop the first session
		}
		echoHeartbeats(conn)
	}

	h := newTestHandler()
	c := NewClient(d.Dial, testConfig(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, h) }()

	waitAck(t, h)
	waitAck(t, h)
	cancel()
	<-done

	if got := handshakes.Load(); got < 2 {
		t.Fatalf("handshakes = %d, want >= 2", got)
	}
	if d.Calls() < 2 {
		t.Fatalf("dial calls = %d, want >= 2", d.Calls())
	}
}

func TestAuthErrorIsFatal(t *testing.T) {
	d := &pipeDialer{}
	d.serve = func(conn net.Conn, _ int) {
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := protocol.ReadFrame(conn); err != nil {
			return
		}
		f, _ := protocol.NewJSONFrame(protocol.HelloErr, map[string]string{
			"code": "auth", "message": "bad token",
		})
		_ = protocol.WriteFrame(conn, f)
		time.Sleep(20 * time.Millisecond)
	}

	c := NewClient(d.Dial, testConfig(), nil)
	err := c.Run(context.Background(), newTestHandler())
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("Run returned %v, want ErrAuth", err)
	}
	if got := d.Calls(); got != 1 {
		t.Fatalf("dial calls = %d, want 1 (auth must not retry)", got)
	}
}

func TestHeartbeatTimeoutTriggersReconnect(t *testing.T) {
	d := &pipeDialer{}
	d.serve = func(conn net.Conn, _ int) {
		if !handshake(conn) {
			return
		}
		// Read heartbeats but never answer: liveness must expire.
		for {
			if _, err := protocol.ReadFrame(conn); err != nil {
				return
			}
		}
	}

	cfg := testConfig()
	cfg.HeartbeatInterval = 10 * time.Millisecond
	cfg.HeartbeatTimeout = 50 * time.Millisecond

	h := newTestHandler()
	c := NewClient(d.Dial, cfg, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, h) }()

	waitAck(t, h)
	waitAck(t, h)
	cancel()
	<-done

	// Dial is counted synchronously, so this proves the client reconnected
	// even if the server goroutine has not yet bumped its own counter.
	if got := d.Calls(); got < 2 {
		t.Fatalf("dial calls = %d, want >= 2 after heartbeat timeout", got)
	}
}

func TestDialFailureRetriesUntilContextDone(t *testing.T) {
	var calls atomic.Int32
	dial := func(context.Context) (net.Conn, error) {
		calls.Add(1)
		return nil, errors.New("connection refused")
	}
	cfg := testConfig()
	cfg.MinBackoff = time.Millisecond
	cfg.MaxBackoff = 2 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := NewClient(dial, cfg, nil).Run(ctx, newTestHandler())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run returned %v, want context.DeadlineExceeded", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("dial calls = %d, want >= 2", calls.Load())
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]error{
		"auth":      ErrAuth,
		"version":   ErrVersion,
		"duplicate": ErrDuplicate,
	}
	for code, want := range cases {
		f := protocol.Frame{
			Type:    protocol.HelloErr,
			Payload: []byte(fmt.Sprintf(`{"code":%q,"message":"x"}`, code)),
		}
		if !errors.Is(classify(f), want) {
			t.Fatalf("code %q did not map to %v", code, want)
		}
	}
	f := protocol.Frame{Type: protocol.Error, Payload: []byte(`{"code":"internal"}`)}
	if classify(f) == nil {
		t.Fatal("unknown code must return an error")
	}
}

func TestBackoffAndJitter(t *testing.T) {
	if got := nextBackoff(time.Second, 3*time.Second); got != 2*time.Second {
		t.Fatalf("nextBackoff = %v", got)
	}
	if got := nextBackoff(2*time.Second, 3*time.Second); got != 3*time.Second {
		t.Fatalf("nextBackoff cap = %v", got)
	}
	if got := jitter(0); got != 0 {
		t.Fatalf("jitter(0) = %v", got)
	}
	for i := 0; i < 100; i++ {
		d := jitter(time.Second)
		if d < 500*time.Millisecond || d > time.Second {
			t.Fatalf("jitter out of range: %v", d)
		}
	}
}

func TestTLSDialerValidation(t *testing.T) {
	if _, err := NewTLSDialer(TLSConfig{URL: "tcp://relay:7443"}); err == nil {
		t.Fatal("want error for non-tls scheme")
	}
	if _, err := NewTLSDialer(TLSConfig{URL: "tls://relay:7443", CAFile: "missing.pem"}); err == nil {
		t.Fatal("want error for missing CA file")
	}
	d, err := NewTLSDialer(TLSConfig{URL: "tls://relay.example:7443"})
	if err != nil || d == nil {
		t.Fatalf("valid TLS config: %v", err)
	}
}

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// expandPath expands the variable only and keeps the separator as written,
	// so "$HOME/ca.pem" keeps its forward slash on Windows.
	cases := map[string]string{
		"~":              home,
		"~/ca.pem":       filepath.Join(home, "ca.pem"),
		"~/.config/x":    filepath.Join(home, ".config", "x"),
		"/abs/ca.pem":    "/abs/ca.pem",
		"$HOME/ca.pem":   home + "/ca.pem",
		"~someone/other": "~someone/other",
	}
	for in, want := range cases {
		if got := expandPath(in); got != want {
			t.Errorf("expandPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTLSDialerExpandsHomeInCAFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	_, err := NewTLSDialer(TLSConfig{URL: "tls://relay.example:7443", CAFile: "~/missing-ca.pem"})
	if err == nil {
		t.Fatal("want error for missing CA file")
	}
	if want := filepath.Join(home, "missing-ca.pem"); !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not mention expanded path %q", err, want)
	}
}
