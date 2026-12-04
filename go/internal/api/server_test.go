package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/go/internal/session"
)

type echoDevice struct {
	mu   sync.Mutex
	buf  []byte
	ring *ringbuf.Ring
	sess *session.Session
}

func (d *echoDevice) Write(p []byte) error {
	d.mu.Lock()
	d.buf = append(d.buf, p...)
	d.mu.Unlock()
	d.ring.Write(p)
	d.ring.Write([]byte("# "))
	d.sess.Flush()
	return nil
}

func (d *echoDevice) PortName() string         { return "COM5" }
func (d *echoDevice) Updates() <-chan struct{} { return nil }
func (d *echoDevice) Written() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.buf...)
}

type testBackend struct {
	sess       *session.Session
	dev        *echoDevice
	logPath    string
	mu         sync.Mutex
	bridge     bool
	configured bool
	share      string
}

func (b *testBackend) Write(p []byte) error { return b.sess.Write(p) }
func (b *testBackend) Stats() ringbuf.Stats { return b.sess.Stats() }
func (b *testBackend) PortName() string     { return b.dev.PortName() }
func (b *testBackend) LogPath() string      { return b.logPath }
func (b *testBackend) SubscribeFrom(seq uint64) *session.Subscriber {
	return b.sess.SubscribeFrom(seq)
}
func (b *testBackend) Unsubscribe(sub *session.Subscriber) { b.sess.Unsubscribe(sub) }
func (b *testBackend) BridgeStatus() BridgeStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return BridgeStatus{Enabled: b.bridge, State: map[bool]string{true: "running", false: "off"}[b.bridge]}
}
func (b *testBackend) SetBridge(on bool) error {
	b.mu.Lock()
	b.bridge = on
	b.mu.Unlock()
	return nil
}
func (b *testBackend) ConfigureBridge(relay, device, token, ca string, insecure bool) error {
	b.mu.Lock()
	b.configured = true
	b.mu.Unlock()
	return nil
}

func (b *testBackend) ShareMode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.share
}
func (b *testBackend) SetShareMode(mode string) error {
	b.mu.Lock()
	b.share = mode
	b.mu.Unlock()
	return nil
}

func startAPI(t *testing.T) (*Server, *testBackend, string) {
	t.Helper()
	ring := ringbuf.New(1024, "boot")
	dev := &echoDevice{ring: ring}
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	dev.sess = sess

	backend := &testBackend{sess: sess, dev: dev, logPath: "/tmp/test.log", share: "rw"}
	name := "ttypal-test-" + t.Name()
	srv := New(backend, name, "test", "COM5", 1500000, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, backend, srv.SocketPath()
}

func dialTest(t *testing.T, endpoint string) net.Conn {
	t.Helper()
	if strings.HasPrefix(endpoint, "tcp://") {
		c, err := net.Dial("tcp", strings.TrimPrefix(endpoint, "tcp://"))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c, err := net.Dial("unix", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func call(t *testing.T, socket string, req map[string]any) map[string]any {
	t.Helper()
	c := dialTest(t, socket)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewEncoder(c).Encode(req); err != nil {
		t.Fatal(err)
	}
	var resp map[string]any
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestSendAndStatus(t *testing.T) {
	srv, backend, socket := startAPI(t)

	resp := call(t, socket, map[string]any{"cmd": "send", "data": "uname -a"})
	if resp["status"] != "ok" {
		t.Fatalf("send = %v", resp)
	}
	if got := string(backend.dev.Written()); got != "uname -a\r\n" {
		t.Fatalf("written = %q", got)
	}

	resp = call(t, socket, map[string]any{"cmd": "status"})
	if resp["status"] != "ok" {
		t.Fatalf("status = %v", resp)
	}
	data := resp["data"].(map[string]any)
	if data["session"] != srv.name || data["port"] != "COM5" || data["share"] != "rw" {
		t.Fatalf("status data = %v", data)
	}
	if _, err := os.Stat(SessionPath(srv.name)); err != nil {
		t.Fatalf("session file missing: %v", err)
	}
}

func TestSendWait(t *testing.T) {
	_, backend, socket := startAPI(t)

	resp := call(t, socket, map[string]any{
		"cmd":     "send_wait",
		"data":    "echo hi",
		"prompt":  "# ",
		"timeout": 2,
	})
	if resp["status"] != "ok" {
		t.Fatalf("send_wait = %v", resp)
	}
	out, _ := resp["output"].(string)
	if out == "" || !strings.Contains(out, "echo hi") {
		t.Fatalf("output = %q", out)
	}
	if got := string(backend.dev.Written()); got == "" {
		t.Fatal("command was not written")
	}
}

func TestBridgeAndShareControls(t *testing.T) {
	_, _, socket := startAPI(t)

	resp := call(t, socket, map[string]any{"cmd": "bridge", "action": "on", "relay": "tls://x:1", "device_id": "d", "token": "t"})
	if resp["status"] != "ok" {
		t.Fatalf("bridge on = %v", resp)
	}
	br := resp["bridge"].(map[string]any)
	if br["enabled"] != true || br["state"] != "running" {
		t.Fatalf("bridge = %v", br)
	}

	resp = call(t, socket, map[string]any{"cmd": "share", "mode": "ro"})
	if resp["status"] != "ok" || resp["share"] != "ro" {
		t.Fatalf("share = %v", resp)
	}

	resp = call(t, socket, map[string]any{"cmd": "bridge", "action": "off"})
	br = resp["bridge"].(map[string]any)
	if br["enabled"] != false || br["state"] != "off" {
		t.Fatalf("bridge off = %v", br)
	}
}

func TestLogAndUnknown(t *testing.T) {
	_, _, socket := startAPI(t)

	resp := call(t, socket, map[string]any{"cmd": "log"})
	if resp["status"] != "ok" || resp["path"] != "/tmp/test.log" {
		t.Fatalf("log = %v", resp)
	}

	resp = call(t, socket, map[string]any{"cmd": "nope"})
	if resp["status"] != "error" || resp["code"] != "unknown_command" {
		t.Fatalf("unknown = %v", resp)
	}
}

func TestBadJSON(t *testing.T) {
	_, _, socket := startAPI(t)
	c := dialTest(t, socket)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("not json\n")); err != nil {
		t.Fatal(err)
	}
	var resp map[string]any
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != "bad_request" {
		t.Fatalf("resp = %v", resp)
	}
}
