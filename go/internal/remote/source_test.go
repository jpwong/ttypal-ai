package remote

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/protocol"
	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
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
		DeviceID: "tester-01/sv15",
		Token:    "token",
		Mode:     "rw",
		LastN:    100,
		Client:   "test",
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
