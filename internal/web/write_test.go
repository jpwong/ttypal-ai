package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func startWriteServer(t *testing.T, src *fakeSource) *Server {
	t.Helper()
	srv := New(src, Options{
		Session: "board",
		Baud:    115200,
		Token:   "secret-token",
		Write:   true,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// nextText returns the next JSON text frame, skipping binary data.
func nextText(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	for {
		kind, buf, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if kind != websocket.TextMessage {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(buf, &m); err != nil {
			t.Fatalf("text frame %q: %v", buf, err)
		}
		return m
	}
}

// waitLease reads until the connection reports the wanted lease. Older lease
// messages can still be queued; the browser applies them in order and settles
// on the last one, so the test does the same.
func waitLease(t *testing.T, c *websocket.Conn, want string) {
	t.Helper()
	for {
		m := nextText(t, c)
		if m["type"] != "lease" {
			continue
		}
		if holder, _ := m["holder"].(string); holder == want {
			return
		}
	}
}

func waitWritten(t *testing.T, dev *fakeDevice, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(string(dev.Written()), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("device never received %q (got %q)", want, dev.Written())
}

func TestReadOnlyRejectsInput(t *testing.T) {
	src := newSource(64)
	srv := startServer(t, src) // Write: false

	c := mustDial(t, srv, "?from_seq=0")
	h := readHello(t, c)
	if !h.ReadOnly || h.Write {
		t.Fatalf("hello = %+v, want read-only and no lease", h)
	}

	if err := c.WriteMessage(websocket.BinaryMessage, []byte("echo HACK\r")); err != nil {
		t.Fatal(err)
	}

	sawError := false
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		kind, buf, err := c.ReadMessage()
		if err != nil {
			break
		}
		if kind == websocket.TextMessage && strings.Contains(string(buf), "read_only") {
			sawError = true
		}
	}
	if !sawError {
		t.Fatal("read-only gateway did not report an error before closing")
	}
	if got := src.dev.Written(); len(got) != 0 {
		t.Fatalf("read-only gateway wrote to the device: %q", got)
	}
}

func TestWriteModeTypesToDevice(t *testing.T) {
	src := newSource(64)
	srv := startWriteServer(t, src)

	c := mustDial(t, srv, "?from_seq=0")
	h := readHello(t, c)
	if h.ReadOnly || !h.Write {
		t.Fatalf("hello = %+v, want writable with the lease", h)
	}

	if err := c.WriteMessage(websocket.BinaryMessage, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	waitWritten(t, src.dev, "ls\r")
}

func TestLeaseIsExclusive(t *testing.T) {
	src := newSource(64)
	srv := startWriteServer(t, src)

	a := mustDial(t, srv, "?from_seq=0")
	ha := readHello(t, a)
	if !ha.Write {
		t.Fatal("first connection should hold the lease")
	}

	b := mustDial(t, srv, "?from_seq=0")
	hb := readHello(t, b)
	if hb.Write {
		t.Fatal("second connection must wait for the lease")
	}
	waitLease(t, a, "you")
	waitLease(t, b, "other")

	// The waiter's keystrokes are dropped.
	if err := b.WriteMessage(websocket.BinaryMessage, []byte("ignored")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := string(src.dev.Written()); got != "" {
		t.Fatalf("waiter typed through the lease: %q", got)
	}

	// Takeover moves the lease.
	if err := b.WriteMessage(websocket.TextMessage, []byte(`{"type":"takeover"}`)); err != nil {
		t.Fatal(err)
	}
	waitLease(t, a, "other")
	waitLease(t, b, "you")

	if err := b.WriteMessage(websocket.BinaryMessage, []byte("whoami\r")); err != nil {
		t.Fatal(err)
	}
	waitWritten(t, src.dev, "whoami\r")

	// The demoted connection can no longer type.
	if err := a.WriteMessage(websocket.BinaryMessage, []byte("id\r")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(string(src.dev.Written()), "id\r") {
		t.Fatalf("demoted connection still types: %q", src.dev.Written())
	}
}

func TestLeaseHandsOverOnDisconnect(t *testing.T) {
	src := newSource(64)
	srv := startWriteServer(t, src)

	a := mustDial(t, srv, "?from_seq=0")
	if !readHello(t, a).Write {
		t.Fatal("first connection should hold the lease")
	}
	b := mustDial(t, srv, "?from_seq=0")
	if readHello(t, b).Write {
		t.Fatal("second connection must wait")
	}

	_ = a.Close()

	// The waiter is granted the lease without a click, so a page reload does
	// not leave the new tab read-only.
	deadline := time.Now().Add(3 * time.Second)
	_ = deadline
	waitLease(t, b, "you")
	if err := b.WriteMessage(websocket.BinaryMessage, []byte("echo ok\r")); err != nil {
		t.Fatal(err)
	}
	waitWritten(t, src.dev, "echo ok\r")
}

func TestTakeoverIgnoredWhenReadOnly(t *testing.T) {
	src := newSource(64)
	srv := startServer(t, src) // Write: false

	c := mustDial(t, srv, "?from_seq=0")
	h := readHello(t, c)
	if h.Write {
		t.Fatal("read-only gateway must not grant a lease")
	}
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"takeover"}`)); err != nil {
		t.Fatal(err)
	}
	// Ask for status: the lease must still be absent.
	m := nextText(t, c)
	for m["type"] != "state" {
		m = nextText(t, c)
	}
	if m["write"] != false {
		t.Fatalf("read-only gateway granted the lease: %v", m["write"])
	}
}
