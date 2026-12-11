package remote

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
)

func TestSourceAttachDataAndTX(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	dial := func(context.Context) (net.Conn, error) { return clientConn, nil }
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	ring := ringbuf.New(1024, "boot")
	src := New(Config{
		PlatformID: "tester-01",
		EndpointID: "sv15",
		Token:      "token",
		Mode:       "rw",
		LastN:      100,
		Client:     "test",
	}, dial, ring, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- src.Run(ctx) }()

	txCh := make(chan struct{}, 1)
	go func() {
		_ = serverConn.SetDeadline(time.Now().Add(3 * time.Second))
		f, err := protocol.ReadFrame(serverConn)
		if err != nil {
			t.Logf("server read: %v", err)
			return
		}
		var req map[string]any
		_ = f.DecodeJSON(&req)
		if f.Type != protocol.Attach {
			t.Errorf("first frame = %s", f.Type)
			return
		}
		if req["last_n"].(float64) != 100 {
			t.Errorf("last_n = %v", req["last_n"])
		}
		ack, _ := protocol.NewJSONFrame(protocol.AttachAck, map[string]any{"boot_id": "boot-1"})
		if err := protocol.WriteFrame(serverConn, ack); err != nil {
			t.Logf("server ack write: %v", err)
			return
		}
		data := protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("hello"))}
		if err := protocol.WriteFrame(serverConn, data); err != nil {
			t.Logf("server data write: %v", err)
			return
		}
		for {
			f, err := protocol.ReadFrame(serverConn)
			if err != nil {
				return
			}
			if f.Type == protocol.Tx {
				txCh <- struct{}{}
			}
		}
	}()

	waitFor(t, func() bool { return ring.Stats().NextSeq == 5 })
	if ring.Stats().NextSeq != 5 {
		select {
		case err := <-errCh:
			t.Logf("source err: %v", err)
		default:
			t.Logf("ring stats: %+v", ring.Stats())
		}
	}
	got, err := ring.Snapshot(0, 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ring = %q, %v", got, err)
	}

	if err := src.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-txCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for TX")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition not met")
}

// newPipeSource wires a Source to a fake relay driven by handle.
func newPipeSource(t *testing.T, cfg Config, handle func(conn net.Conn)) (*Source, *ringbuf.Ring, chan net.Conn) {
	t.Helper()
	serverConns := make(chan net.Conn, 4)
	dial := func(context.Context) (net.Conn, error) {
		c, s := net.Pipe()
		serverConns <- s
		return c, nil
	}
	ring := ringbuf.New(4096, "local")
	src := New(cfg, dial, ring, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return src, ring, serverConns
}

func serveAttach(t *testing.T, conn net.Conn, bootID string) map[string]any {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	f, err := protocol.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read attach: %v", err)
	}
	if f.Type != protocol.Attach {
		t.Fatalf("first frame = %s, want ATTACH", f.Type)
	}
	var req map[string]any
	if err := f.DecodeJSON(&req); err != nil {
		t.Fatal(err)
	}
	ack, _ := protocol.NewJSONFrame(protocol.AttachAck, map[string]any{
		"boot_id": bootID, "serial_ok": true,
	})
	if err := protocol.WriteFrame(conn, ack); err != nil {
		t.Fatalf("write ack: %v", err)
	}
	return req
}

func TestSourceDeduplicatesAndDetectsGaps(t *testing.T) {
	src, ring, serverConns := newPipeSource(t, Config{
		PlatformID: "lab", EndpointID: "d", Token: "t", Mode: "rw", Client: "test",
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = src.Run(ctx) }()

	conn := <-serverConns
	serveAttach(t, conn, "boot-1")

	send := func(seq uint64, payload string) {
		f := protocol.Frame{Type: protocol.Data, Payload: protocol.DataPayload(seq, []byte(payload))}
		if err := protocol.WriteFrame(conn, f); err != nil {
			t.Fatalf("write data: %v", err)
		}
	}
	send(0, "hello")  // first chunk: accepted as-is
	send(0, "hello")  // exact duplicate: dropped
	send(3, "lo")     // overlapping duplicate: trimmed to "lo" -> already have it
	send(5, "world")  // contiguous
	send(20, "after") // hole: 15 bytes lost

	waitFor(t, func() bool { return ring.Stats().NextSeq > 0 })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out := ringText(t, ring)
		if strings.Contains(out, "after") {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	out := ringText(t, ring)
	if n := strings.Count(out, "hello"); n != 1 {
		t.Fatalf("duplicate delivered %d times: %q", n, out)
	}
	if !strings.Contains(out, "world") {
		t.Fatalf("missing contiguous data: %q", out)
	}
	if !strings.Contains(out, "remote gap: lost 10 bytes (seq 10-20)") {
		t.Fatalf("missing gap marker: %q", out)
	}
}

func TestBridgeGapDoesNotSkipUndeliveredReplay(t *testing.T) {
	cfg := Config{
		PlatformID: "lab", EndpointID: "d", Token: "t", Mode: "rw", Client: "test",
		MinBackoff: 5 * time.Millisecond, MaxBackoff: 10 * time.Millisecond,
	}
	src, ring, serverConns := newPipeSource(t, cfg, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = src.Run(ctx) }()

	conn := <-serverConns
	serveAttach(t, conn, "boot-1")
	if err := protocol.WriteFrame(conn, protocol.Frame{
		Type: protocol.Data, Payload: protocol.DataPayload(0, []byte("abc")),
	}); err != nil {
		t.Fatal(err)
	}
	// A bridge GAP reports the ring bounds, not the gap bounds: newest_seq is
	// far ahead of what was actually delivered.
	gap, _ := protocol.NewJSONFrame(protocol.Gap, map[string]any{
		"boot_id": "boot-1", "oldest_seq": 0, "newest_seq": 500, "lost_bytes": 3,
	})
	if err := protocol.WriteFrame(conn, gap); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(ringText(t, ring), "remote gap") })
	_ = conn.Close()

	// The reconnect must resume from the last byte actually received (3), not
	// from the GAP's newest_seq (500), or bytes 3..500 would be lost silently.
	conn2 := <-serverConns
	req := serveAttach(t, conn2, "boot-1")
	if got := req["from_seq"].(float64); got != 3 {
		t.Fatalf("from_seq = %v, want 3 (the last delivered byte)", got)
	}
	if got := req["boot_id"]; got != "boot-1" {
		t.Fatalf("boot_id = %v, want boot-1", got)
	}
}

func TestReadOnlyModeRefusesWrites(t *testing.T) {
	src, _, serverConns := newPipeSource(t, Config{
		PlatformID: "lab", EndpointID: "d", Token: "t", Mode: "ro", Client: "test",
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = src.Run(ctx) }()

	conn := <-serverConns
	serveAttach(t, conn, "boot-1")
	waitFor(t, func() bool { return writerReady(src) })

	if err := src.Write([]byte("reboot\r")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("ro Write = %v, want ErrReadOnly", err)
	}
}

func TestRelayErrorsAreVisibleAndOnlyLeaseRevokesWrites(t *testing.T) {
	src, ring, serverConns := newPipeSource(t, Config{
		PlatformID: "lab", EndpointID: "d", Token: "t", Mode: "rw", Client: "test",
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = src.Run(ctx) }()

	conn := <-serverConns
	serveAttach(t, conn, "boot-1")
	waitFor(t, func() bool { return writerReady(src) })
	// Drain the pipe so TX writes do not block on an unread net.Pipe.
	go func() {
		for {
			if _, err := protocol.ReadFrame(conn); err != nil {
				return
			}
		}
	}()

	// A bridge-side read_only is transient (the operator can switch the local
	// share back): it must be reported but must not disable writes.
	errFrame, _ := protocol.NewJSONFrame(protocol.Error, map[string]any{
		"code": "read_only", "message": "local share is read-only",
	})
	if err := protocol.WriteFrame(conn, errFrame); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(ringText(t, ring), "read_only") })
	if err := src.Write([]byte("ls\r")); err != nil {
		t.Fatalf("bridge-side read_only must not disable writes: %v", err)
	}

	// A revoked lease does disable writes for the rest of the session.
	leaseFrame, _ := protocol.NewJSONFrame(protocol.Error, map[string]any{
		"code": "lease_expired", "message": "write lease expired",
	})
	if err := protocol.WriteFrame(conn, leaseFrame); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(ringText(t, ring), "lease_expired") })
	if err := src.Write([]byte("reboot\r")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Write after lease_expired = %v, want ErrReadOnly", err)
	}
}

func ringText(t *testing.T, ring *ringbuf.Ring) string {
	t.Helper()
	st := ring.Stats()
	data, err := ring.Snapshot(st.OldestSeq, st.NextSeq)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return string(data)
}

func writerReady(src *Source) bool {
	src.mu.Lock()
	defer src.mu.Unlock()
	return src.writer != nil
}
