package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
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
func (b *testBackend) ConfigureBridge(relay, platform, endpoint, token, ca string, insecure bool) error {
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
	srv := New(backend, name, "COM5", 1500000, slog.New(slog.NewTextHandler(io.Discard, nil)))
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

// tokenFor returns the token a client needs for endpoint. UNIX sockets do not
// use one; the loopback TCP endpoint on Windows does, and the token is read
// from the discovery file exactly like a real client does.
func tokenFor(t *testing.T, endpoint string) string {
	t.Helper()
	if !strings.HasPrefix(endpoint, "tcp://") {
		return ""
	}
	entries, err := os.ReadDir(Dir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "ttypal-") || !strings.HasSuffix(e.Name(), ".session") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(e.Name(), "ttypal-"), ".session")
		if info, ok := LoadSession(name); ok && info.Socket == endpoint {
			return info.Token
		}
	}
	t.Fatalf("no discovery file carries the token for %s", endpoint)
	return ""
}

func call(t *testing.T, socket string, req map[string]any) map[string]any {
	t.Helper()
	resp, err := NewClientWithToken(socket, tokenFor(t, socket), 3*time.Second).Request(req)
	if err != nil {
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

	resp := call(t, socket, map[string]any{"cmd": "bridge", "action": "on", "relay": "tls://x:1", "platform_id": "lab-pc", "endpoint_id": "sv15", "token": "t"})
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

func TestLongSendWaitStillGetsAResponse(t *testing.T) {
	_, _, socket := startAPI(t)

	// The request must survive longer than the 10 s read deadline: the response
	// write gets its own deadline.
	req := map[string]any{"cmd": "send_wait", "data": "sleep", "prompt": "never-matches", "timeout": 12}
	resp, err := NewClientWithToken(socket, tokenFor(t, socket), 30*time.Second).Request(req)
	if err != nil {
		t.Fatalf("no response after a 12 s wait: %v", err)
	}
	if resp["code"] != "wait_timeout" {
		t.Fatalf("resp = %v, want wait_timeout", resp)
	}
}

func TestOversizedRequestIsRejected(t *testing.T) {
	_, _, socket := startAPI(t)

	c := dialTest(t, socket)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	// Send exactly maxRequestLine+1 bytes: one byte over the limit. Sending more
	// would leave unread data in the socket, and closing it would reset the
	// connection on Windows before the error response could be read.
	const prefix = `{"cmd":"send","data":"`
	blob := strings.Repeat("a", maxRequestLine+1-len(prefix))
	if _, err := c.Write([]byte(prefix + blob)); err != nil {
		t.Fatal(err)
	}
	var resp map[string]any
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		t.Fatalf("no response: %v", err)
	}
	if resp["code"] != "bad_request" {
		t.Fatalf("resp = %v, want bad_request", resp)
	}
}

func TestTCPAuthentication(t *testing.T) {
	ring := ringbuf.New(1024, "boot")
	dev := &echoDevice{ring: ring}
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	dev.sess = sess
	backend := &testBackend{sess: sess, dev: dev, logPath: "/tmp/test.log", share: "rw"}

	srv := New(backend, "ttypal-test-tcp-"+t.Name(), "COM5", 1500000,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.network, srv.address = "tcp", "127.0.0.1:0"
	srv.requireToken = true
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	info, ok := LoadSession(srv.name)
	if !ok {
		t.Fatal("session file not readable")
	}
	if info.Token == "" {
		t.Fatal("TCP session file must carry a token")
	}

	// Without the token the request is refused.
	anon := NewClient(srv.SocketPath(), 3*time.Second)
	if resp, err := anon.Request(map[string]any{"cmd": "status"}); err != nil {
		t.Fatal(err)
	} else if resp["code"] != "unauthorized" {
		t.Fatalf("anonymous resp = %v, want unauthorized", resp)
	}

	// With the token it works.
	authed := NewClientWithToken(srv.SocketPath(), info.Token, 3*time.Second)
	if resp, err := authed.Request(map[string]any{"cmd": "status"}); err != nil {
		t.Fatal(err)
	} else if resp["status"] != "ok" {
		t.Fatalf("authed resp = %v", resp)
	}
}

func TestSocketAndSessionFilePermissions(t *testing.T) {
	srv, _, socket := startAPI(t)

	if runtime.GOOS == "windows" {
		// There is no socket file: the endpoint is loopback TCP, so the token in
		// the session file is what protects it.
		if !strings.HasPrefix(socket, "tcp://127.0.0.1:") {
			t.Fatalf("endpoint = %q, want loopback TCP", socket)
		}
		info, ok := LoadSession(srv.name)
		if !ok {
			t.Fatal("session file not readable")
		}
		if info.Token == "" {
			t.Fatal("loopback TCP session file must carry a token")
		}
		return
	}

	fi, err := os.Stat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, want 0600", fi.Mode().Perm())
	}

	sfi, err := os.Stat(SessionPath("ttypal-test-" + t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	if sfi.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode = %v, want 0600", sfi.Mode().Perm())
	}
}

func TestSessionFileSymlinkIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	name := "ttypal-test-symlink"
	path := SessionPath(name)
	_ = os.Remove(path)
	if err := os.Symlink(victim, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })

	if err := WriteSession(name, SessionInfo{Socket: SocketPath(name), PID: 1}); err != nil {
		t.Fatalf("WriteSession: %v", err)
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "keep me" {
		t.Fatalf("symlink was followed: victim = %q", data)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() {
		t.Fatalf("session path is not a regular file: %v", fi.Mode())
	}
}

func TestLoadSessionRejectsForeignEndpoints(t *testing.T) {
	name := "ttypal-test-foreign"
	path := SessionPath(name)
	t.Cleanup(func() { _ = os.Remove(path) })

	for _, socket := range []string{
		"/tmp/evil.sock",
		"tcp://10.0.0.5:1234",
		"relative.sock",
		"",
	} {
		// %q quotes the path so Windows backslashes stay valid JSON.
		if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"socket":%q,"pid":1}`, socket)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := LoadSession(name); ok {
			t.Fatalf("LoadSession accepted endpoint %q", socket)
		}
	}

	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"socket":%q,"pid":1}`, SocketPath(name))), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadSession(name); !ok {
		t.Fatal("LoadSession rejected a legitimate endpoint")
	}
}

// delayedMarkerDevice echoes the command immediately and prints the real marker
// a moment later, like a board that echoes input and then runs it.
type delayedMarkerDevice struct {
	mu      sync.Mutex
	buf     []byte
	ring    *ringbuf.Ring
	sess    *session.Session
	marker  string
	delay   time.Duration
	flushed chan struct{}
}

func (d *delayedMarkerDevice) Write(p []byte) error {
	d.mu.Lock()
	d.buf = append(d.buf, p...)
	d.mu.Unlock()
	d.ring.Write(p) // device echo
	d.sess.Flush()
	go func() {
		time.Sleep(d.delay)
		d.ring.Write([]byte("real " + d.marker + "\r\n# "))
		d.sess.Flush()
		close(d.flushed)
	}()
	return nil
}

func (d *delayedMarkerDevice) PortName() string         { return "COM5" }
func (d *delayedMarkerDevice) Updates() <-chan struct{} { return nil }

func startAPIWith(t *testing.T, dev session.Device, ring *ringbuf.Ring) (*Server, string) {
	t.Helper()
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if d, ok := dev.(*delayedMarkerDevice); ok {
		d.sess = sess
	}
	backend := &testBackend{sess: sess, logPath: "/tmp/test.log", share: "rw"}
	name := "ttypal-test-" + t.Name()
	srv := New(backend, name, "COM5", 1500000, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, srv.SocketPath()
}

func TestSendWaitIgnoresPromptInsideCommandEcho(t *testing.T) {
	ring := ringbuf.New(4096, "boot")
	dev := &delayedMarkerDevice{ring: ring, marker: "__DONE__", delay: 50 * time.Millisecond, flushed: make(chan struct{})}
	_, socket := startAPIWith(t, dev, ring)

	// The command echo contains the prompt; the wait must not complete on it.
	resp := call(t, socket, map[string]any{
		"cmd":     "send_wait",
		"data":    "echo __DONE__",
		"prompt":  "__DONE__",
		"timeout": 2,
	})
	<-dev.flushed
	if resp["status"] != "ok" {
		t.Fatalf("resp = %v, want ok", resp)
	}
	out, _ := resp["output"].(string)
	if !strings.Contains(out, "real __DONE__") {
		t.Fatalf("completed on the command echo: output = %q", out)
	}
}

func TestSendWaitTimesOutWhenOnlyTheEchoContainsThePrompt(t *testing.T) {
	ring := ringbuf.New(4096, "boot")
	dev := &echoDevice{ring: ring}
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	dev.sess = sess
	backend := &testBackend{sess: sess, logPath: "/tmp/test.log", share: "rw"}
	name := "ttypal-test-" + t.Name()
	srv := New(backend, name, "COM5", 1500000, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	// echoDevice echoes the command and prints "# " only: the prompt never
	// appears outside the echo, so this must time out.
	resp := call(t, srv.SocketPath(), map[string]any{
		"cmd":     "send_wait",
		"data":    "echo __DONE__",
		"prompt":  "__DONE__",
		"timeout": 0.3,
	})
	if resp["code"] != "wait_timeout" {
		t.Fatalf("resp = %v, want wait_timeout (prompt matched inside the echo)", resp)
	}
}

func TestClosingAnOlderSessionKeepsTheNewerSocket(t *testing.T) {
	ring := ringbuf.New(1024, "boot")
	dev := &echoDevice{ring: ring}
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	dev.sess = sess
	backend := &testBackend{sess: sess, logPath: "/tmp/test.log", share: "rw"}

	name := "ttypal-test-" + t.Name()
	newServer := func() *Server {
		return New(backend, name, "COM5", 1500000, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}

	old := newServer()
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	young := newServer()
	if err := young.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(young.Close)

	// The older session must not delete the socket the newer one owns.
	old.Close()
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(young.SocketPath()); err != nil {
			t.Fatalf("newer session lost its socket: %v", err)
		}
	}
	if info, ok := LoadSession(young.name); !ok || info.Socket != young.SocketPath() {
		t.Fatalf("newer session lost its discovery file: %+v", info)
	}
	if resp, err := NewClientWithToken(young.SocketPath(), tokenFor(t, young.SocketPath()), 3*time.Second).
		Request(map[string]any{"cmd": "status"}); err != nil {
		t.Fatalf("newer session unusable: %v", err)
	} else if resp["status"] != "ok" {
		t.Fatalf("resp = %v", resp)
	}
}

// roundTrip is call without t.Fatal, so it can be used from a goroutine.
func roundTrip(socket, token string, req map[string]any, timeout time.Duration) (map[string]any, error) {
	c, err := dialEndpoint(socket, timeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if token != "" {
		req = cloneWithToken(req, token)
	}
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return nil, err
	}
	var resp map[string]any
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func TestSendDataLimit(t *testing.T) {
	_, backend, socket := startAPI(t)

	atLimit := strings.Repeat("a", MaxSendBytes)
	resp := call(t, socket, map[string]any{"cmd": "send", "data": atLimit})
	if resp["status"] != "ok" {
		t.Fatalf("send at limit = %v", resp)
	}
	if got := len(backend.dev.Written()); got != MaxSendBytes+2 {
		t.Fatalf("written %d bytes, want %d (data + CRLF)", got, MaxSendBytes+2)
	}

	over := strings.Repeat("b", MaxSendBytes+1)
	before := len(backend.dev.Written())
	resp = call(t, socket, map[string]any{"cmd": "send", "data": over})
	if resp["code"] != "too_large" {
		t.Fatalf("resp = %v, want too_large", resp)
	}
	msg, _ := resp["message"].(string)
	if !strings.Contains(msg, "4097") || !strings.Contains(msg, "4096") {
		t.Fatalf("message = %q, want the actual size and the limit", msg)
	}
	if got := len(backend.dev.Written()); got != before {
		t.Fatalf("rejected send wrote %d bytes, want 0", got-before)
	}
}

func TestSendDataLimitRejectsBeforeWaiting(t *testing.T) {
	_, backend, socket := startAPI(t)

	over := strings.Repeat("a", MaxSendBytes+1)
	requests := []map[string]any{
		{"cmd": "send", "data": over},
		{"cmd": "send_wait", "data": over, "prompt": "never", "timeout": 1},
		{"cmd": "expect_send", "expect": "never", "data": over, "timeout": 1},
		{"cmd": "expect_send_wait", "expect": "never", "data": over, "prompt": "never", "timeout": 1},
	}
	for _, req := range requests {
		start := time.Now()
		resp := call(t, socket, req)
		if resp["code"] != "too_large" {
			t.Fatalf("%v = %v, want too_large", req["cmd"], resp["code"])
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("%v took %v, want an immediate rejection", req["cmd"], elapsed)
		}
	}
	if got := len(backend.dev.Written()); got != 0 {
		t.Fatalf("rejected requests wrote %d bytes", got)
	}

	// The empty-data error is unchanged by the shared validation.
	resp := call(t, socket, map[string]any{"cmd": "send"})
	if resp["code"] != "bad_request" {
		t.Fatalf("empty send = %v, want bad_request", resp)
	}
}

func TestExpectSendAndExpectSendWait(t *testing.T) {
	_, backend, socket := startAPI(t)
	token := tokenFor(t, socket)
	ring := backend.sess.Ring()

	// expect_send: the expected text only appears after the request starts.
	done := make(chan struct{})
	var resp map[string]any
	var reqErr error
	go func() {
		defer close(done)
		resp, reqErr = roundTrip(socket, token, map[string]any{
			"cmd": "expect_send", "expect": "login: ", "data": "root", "timeout": 2,
		}, 5*time.Second)
	}()
	time.Sleep(50 * time.Millisecond)
	ring.Write([]byte("board login: "))
	backend.sess.Flush()
	<-done
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	if resp["status"] != "ok" {
		t.Fatalf("expect_send = %v", resp)
	}
	if got := string(backend.dev.Written()); got != "root\r\n" {
		t.Fatalf("written = %q, want root\\r\\n after the expect text", got)
	}

	// expect_send_wait: wait, send, then wait for the prompt after the echo.
	done = make(chan struct{})
	go func() {
		defer close(done)
		resp, reqErr = roundTrip(socket, token, map[string]any{
			"cmd": "expect_send_wait", "expect": "Password: ", "data": "secret",
			"prompt": "# ", "timeout": 2,
		}, 5*time.Second)
	}()
	time.Sleep(50 * time.Millisecond)
	ring.Write([]byte("Password: "))
	backend.sess.Flush()
	<-done
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	if resp["status"] != "ok" {
		t.Fatalf("expect_send_wait = %v", resp)
	}
	if got := string(backend.dev.Written()); !strings.HasSuffix(got, "secret\r\n") {
		t.Fatalf("written = %q, want a trailing secret\\r\\n", got)
	}
}

func TestLiveSession(t *testing.T) {
	srv, _, _ := startAPI(t)
	name := srv.name

	info, live := LiveSession(name)
	if !live {
		t.Fatalf("session %q should be live", name)
	}
	if info.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", info.PID, os.Getpid())
	}

	srv.Close()
	if _, live := LiveSession(name); live {
		t.Fatal("closed session must not be live")
	}
}

func TestSessionFileRecordsWebConsole(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	dev := &echoDevice{ring: ring}
	sess := session.New(ring, dev, session.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	dev.sess = sess
	backend := &testBackend{sess: sess, dev: dev, logPath: "test.log", share: "rw"}

	name := "ttypal-test-web"
	srv := New(backend, name, "COM5", 115200, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.SetWeb("http://127.0.0.1:7681/", "wtok"); err != nil {
		t.Fatalf("SetWeb: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(srv.Close)

	info, ok := LoadSession(name)
	if !ok {
		t.Fatal("session file is not loadable")
	}
	if info.Web != "http://127.0.0.1:7681/" || info.WebToken != "wtok" {
		t.Fatalf("web = %q token = %q", info.Web, info.WebToken)
	}
}

func TestSetWebAfterStartFails(t *testing.T) {
	srv, _, _ := startAPI(t)
	if err := srv.SetWeb("http://127.0.0.1:1/", "x"); err == nil {
		t.Fatal("SetWeb after Start must fail instead of silently doing nothing")
	}
}

func TestValidWebURL(t *testing.T) {
	good := []string{
		"http://127.0.0.1:7681/",
		"https://[::1]:9000/",
		"http://localhost:1/",
	}
	for _, raw := range good {
		if !ValidWebURL(raw) {
			t.Fatalf("ValidWebURL(%q) = false", raw)
		}
	}
	bad := []string{
		"",
		"http://evil.example/",
		"http://10.0.0.5:7681/",
		"ftp://127.0.0.1:7681/",
		"127.0.0.1:7681",
	}
	for _, raw := range bad {
		if ValidWebURL(raw) {
			t.Fatalf("ValidWebURL(%q) = true", raw)
		}
	}
}

func TestLoadSessionRejectsForeignWebURL(t *testing.T) {
	name := "ttypal-test-badweb"
	_ = WriteSession(name, SessionInfo{
		Socket: SocketPath(name),
		PID:    os.Getpid(),
		Web:    "http://evil.example/console",
	})
	t.Cleanup(func() { RemoveSession(name, os.Getpid()) })

	if _, ok := LoadSession(name); ok {
		t.Fatal("a session file that points the console at a remote page must be rejected")
	}
}
