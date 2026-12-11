package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/bridge"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// webTestDevice is a byte source the gateway can subscribe to without a real
// port: opening a PTY is not possible here because go.bug.st/serial needs a
// device that answers the modem-bit ioctl.
type webTestDevice struct {
	mu      sync.Mutex
	written []byte
	updates chan struct{}
}

func (d *webTestDevice) Write(p []byte) error {
	d.mu.Lock()
	d.written = append(d.written, p...)
	d.mu.Unlock()
	return nil
}

func (d *webTestDevice) Written() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.written...)
}

func (d *webTestDevice) PortName() string         { return "/dev/ttyUSB9" }
func (d *webTestDevice) Updates() <-chan struct{} { return d.updates }

// TestWebGatewayServesLiveSession exercises the real wiring: clientBackend as
// the web.Source, startWebGateway for the listener, and a WebSocket client.
func TestWebGatewayServesLiveSession(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ring := ringbuf.New(64<<10, bridge.NewBootID())
	dev := &webTestDevice{updates: make(chan struct{}, 1)}
	sess := session.New(ring, dev, session.Options{Logger: logger})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sess.Run(ctx)
	defer sess.Close()

	pub := newPublisher(ctx, nil, serial.DefaultConfig(), ring, sess, nil,
		ring.BootID(), version.Version, logger, true)
	defer pub.Close()

	backend := &clientBackend{sess: sess, logPath: "test.log", pub: pub}
	srv, err := startWebGateway(backend, "127.0.0.1:0", "", "board", 115200, -1, false, logger)
	if err != nil {
		t.Fatalf("startWebGateway: %v", err)
	}
	defer srv.Close()

	ring.Write([]byte("boot\r\n"))
	sess.Flush()

	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	c, _, err := d.Dial("ws://"+srv.Addr()+"/ws?from_seq=0&token="+srv.Token(), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))

	var hello struct {
		Type     string `json:"type"`
		Session  string `json:"session"`
		Port     string `json:"port"`
		Baud     int    `json:"baud"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := c.ReadJSON(&hello); err != nil {
		t.Fatalf("hello: %v", err)
	}
	if hello.Type != "hello" || hello.Session != "board" || hello.Port != "/dev/ttyUSB9" || hello.Baud != 115200 {
		t.Fatalf("hello = %+v", hello)
	}
	if !hello.ReadOnly {
		t.Fatal("gateway must be read-only")
	}

	kind, buf, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if kind != websocket.BinaryMessage || len(buf) < 8 {
		t.Fatalf("replay frame kind=%d len=%d", kind, len(buf))
	}
	if seq := binary.BigEndian.Uint64(buf[:8]); seq != 0 {
		t.Fatalf("replay seq = %d, want 0", seq)
	}
	if got := string(buf[8:]); got != "boot\r\n" {
		t.Fatalf("replay payload = %q", got)
	}

	ring.Write([]byte("live\r\n"))
	sess.Flush()
	_, buf, err = c.ReadMessage()
	if err != nil {
		t.Fatalf("live: %v", err)
	}
	if got := string(buf[8:]); got != "live\r\n" {
		t.Fatalf("live payload = %q", got)
	}

	// The status endpoint and the socket must agree on the session identity.
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"api/status?token="+srv.Token(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	defer resp.Body.Close()
	var st struct {
		Session string `json:"session"`
		Port    string `json:"port"`
		Share   string `json:"share"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Session != "board" || st.Port != "/dev/ttyUSB9" || st.Share != "ro" {
		t.Fatalf("status = %+v", st)
	}
}

// TestWebGatewayWriteWiring checks that the --web-write flag reaches the
// gateway and that keystrokes land on the device through the real backend.
func TestWebGatewayWriteWiring(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ring := ringbuf.New(64<<10, bridge.NewBootID())
	dev := &webTestDevice{updates: make(chan struct{}, 1)}
	sess := session.New(ring, dev, session.Options{Logger: logger})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sess.Run(ctx)
	defer sess.Close()

	pub := newPublisher(ctx, nil, serial.DefaultConfig(), ring, sess, nil,
		ring.BootID(), version.Version, logger, true)
	defer pub.Close()

	srv, err := startWebGateway(&clientBackend{sess: sess, logPath: "t.log", pub: pub},
		"127.0.0.1:0", "", "board", 115200, -1, true, logger)
	if err != nil {
		t.Fatalf("startWebGateway: %v", err)
	}
	defer srv.Close()

	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	c, _, err := d.Dial("ws://"+srv.Addr()+"/ws?from_seq=0&token="+srv.Token(), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))

	var hello struct {
		ReadOnly bool `json:"read_only"`
		Write    bool `json:"write"`
	}
	if err := c.ReadJSON(&hello); err != nil {
		t.Fatalf("hello: %v", err)
	}
	if hello.ReadOnly || !hello.Write {
		t.Fatalf("hello = %+v, want writable with lease", hello)
	}

	if err := c.WriteMessage(websocket.BinaryMessage, []byte("uname -a\r")); err != nil {
		t.Fatalf("send: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if string(dev.Written()) == "uname -a\r" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("device received %q, want %q", dev.Written(), "uname -a\r")
}
