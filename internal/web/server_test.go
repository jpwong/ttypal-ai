package web

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
)

type fakeDevice struct {
	mu      sync.Mutex
	written []byte
	updates chan struct{}
}

func (d *fakeDevice) Write(p []byte) error {
	d.mu.Lock()
	d.written = append(d.written, p...)
	d.mu.Unlock()
	return nil
}

func (d *fakeDevice) Written() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.written...)
}
func (d *fakeDevice) PortName() string         { return "ttyUSB0" }
func (d *fakeDevice) Updates() <-chan struct{} { return d.updates }

// fakeSource is the slice of clientBackend the gateway consumes.
type fakeSource struct {
	*session.Session
	ring  *ringbuf.Ring
	dev   *fakeDevice
	share string
}

func (f *fakeSource) PortName() string               { return f.dev.PortName() }
func (f *fakeSource) LogPath() string                { return "" }
func (f *fakeSource) ShareMode() string              { return f.share }
func (f *fakeSource) BridgeStatus() api.BridgeStatus { return api.BridgeStatus{} }

func newSource(size int) *fakeSource {
	ring := ringbuf.New(size, "boot")
	dev := &fakeDevice{updates: make(chan struct{}, 1)}
	sess := session.New(ring, dev, session.Options{Buffer: 8})
	return &fakeSource{Session: sess, ring: ring, dev: dev, share: "rw"}
}

func (f *fakeSource) feed(t *testing.T, s string) {
	t.Helper()
	f.ring.Write([]byte(s))
	f.Session.Flush()
}

func startServer(t *testing.T, src *fakeSource) *Server {
	t.Helper()
	srv := New(src, Options{
		Session: "board",
		Baud:    115200,
		Token:   "secret-token",
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// testClient never follows redirects: the cookie flow has to be asserted on
// the response that sets it.
var testClient = &http.Client{
	Timeout: 5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func get(t *testing.T, srv *Server, path string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL()+strings.TrimPrefix(path, "/"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func dial(t *testing.T, srv *Server, query string, hdr map[string]string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	d := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	u := "ws://" + srv.Addr() + "/ws" + query
	return d.Dial(u, h)
}

func mustDial(t *testing.T, srv *Server, query string) *websocket.Conn {
	t.Helper()
	c, _, err := dial(t, srv, query+"&token=secret-token", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	return c
}

func readHello(t *testing.T, c *websocket.Conn) helloMsg {
	t.Helper()
	var h helloMsg
	if err := c.ReadJSON(&h); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if h.Type != "hello" {
		t.Fatalf("first message = %q, want hello", h.Type)
	}
	return h
}

// readData reads one binary frame and splits the sequence header.
func readData(t *testing.T, c *websocket.Conn) (uint64, []byte) {
	t.Helper()
	kind, buf, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read data: %v", err)
	}
	if kind != websocket.BinaryMessage {
		t.Fatalf("message kind = %d, want binary", kind)
	}
	if len(buf) < 8 {
		t.Fatalf("frame of %d bytes is shorter than the sequence header", len(buf))
	}
	return binary.BigEndian.Uint64(buf[:8]), buf[8:]
}

func TestNormalizeAddr(t *testing.T) {
	cases := map[string]string{
		"":             DefaultAddr,
		"on":           DefaultAddr,
		"0":            "127.0.0.1:0",
		"7681":         "127.0.0.1:7681",
		":7681":        "127.0.0.1:7681",
		"127.0.0.1:0":  "127.0.0.1:0",
		"0.0.0.0:7681": "0.0.0.0:7681",
		"[::1]:7681":   "[::1]:7681",
	}
	for in, want := range cases {
		got, err := NormalizeAddr(in)
		if err != nil {
			t.Fatalf("NormalizeAddr(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeAddr(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := NormalizeAddr("nonsense"); err == nil {
		t.Fatal("NormalizeAddr(nonsense) should fail")
	}
}

func TestStatusRequiresToken(t *testing.T) {
	src := newSource(64)
	srv := startServer(t, src)

	resp := get(t, srv, "/api/status", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", resp.StatusCode)
	}

	resp = get(t, srv, "/api/status?token=wrong", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with wrong token = %d, want 401", resp.StatusCode)
	}

	resp = get(t, srv, "/api/status?token=secret-token", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status with token = %d, want 200", resp.StatusCode)
	}
	var got status
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Session != "board" || got.Port != "ttyUSB0" || got.Baud != 115200 {
		t.Fatalf("status = %+v", got)
	}
	if got.Share != "rw" {
		t.Fatalf("share = %q", got.Share)
	}
	if !got.ReadOnly {
		t.Fatal("read-only gateway reports read_only=false")
	}
}

func TestPageSetsCookieAndDropsToken(t *testing.T) {
	srv := startServer(t, newSource(64))

	resp := get(t, srv, "/?token=secret-token", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("page with token = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("redirect = %q, want /", loc)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == srv.gate.cookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no session cookie set")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v, want HttpOnly and SameSite=Strict", cookie)
	}

	// The cookie alone is enough for the page and its assets.
	resp = get(t, srv, "/", map[string]string{"Cookie": cookie.Name + "=" + cookie.Value})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("page with cookie = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "xterm.js") {
		t.Fatal("page does not load the vendored terminal")
	}
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("missing CSP header")
	}

	resp = get(t, srv, "/app.js", map[string]string{"Cookie": cookie.Name + "=" + cookie.Value})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js with cookie = %d, want 200", resp.StatusCode)
	}
}

// An iframe embedded by another site (the desktop shell's console tab) does
// not receive the SameSite=Strict cookie. The page must keep the token on its
// URL and use it for assets and the WebSocket instead of redirecting to the
// token form.
func TestPageInCrossSiteIframeKeepsToken(t *testing.T) {
	srv := startServer(t, newSource(64))

	resp := get(t, srv, "/?token=secret-token", map[string]string{
		"Sec-Fetch-Dest": "iframe",
		"Sec-Fetch-Site": "cross-site",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("iframe page = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{
		`src="/vendor/xterm.js?token=secret-token"`,
		`src="/vendor/addon-fit.js?token=secret-token"`,
		`href="/vendor/xterm.css?token=secret-token"`,
		`src="/app.js?token=secret-token"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("page does not carry the token in %s:\n%s", want, body)
		}
	}

	// No cookie, only the tokenised URL.
	resp = get(t, srv, "/app.js?token=secret-token", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js with token = %d, want 200", resp.StatusCode)
	}
	appJS, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(appJS), "/ws?from_seq=") || !strings.Contains(string(appJS), "urlToken") {
		t.Fatal("app.js does not authenticate the WebSocket with the URL token")
	}
}

func TestForeignHostRejected(t *testing.T) {
	srv := startServer(t, newSource(64))
	resp := get(t, srv, "/api/status?token=secret-token", map[string]string{"Host": "evil.example:80"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Host = %d, want 403", resp.StatusCode)
	}
}

func TestForeignOriginRejected(t *testing.T) {
	srv := startServer(t, newSource(64))
	_, resp, err := dial(t, srv, "?token=secret-token", map[string]string{"Origin": "http://evil.example"})
	if err == nil {
		t.Fatal("upgrade with a foreign Origin should fail")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("origin rejection status = %v, want 403", resp)
	}
}

func TestWebSocketWithoutToken(t *testing.T) {
	srv := startServer(t, newSource(64))
	_, resp, err := dial(t, srv, "", nil)
	if err == nil {
		t.Fatal("upgrade without a token should fail")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no-token status = %v, want 401", resp)
	}
}

func TestReplayThenLive(t *testing.T) {
	src := newSource(64)
	src.feed(t, "hello")
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=0")
	h := readHello(t, c)
	if h.FromSeq != 0 || h.Newest != 5 || h.Oldest != 0 {
		t.Fatalf("hello = %+v", h)
	}
	if !h.ReadOnly {
		t.Fatal("M1 gateway must announce read_only")
	}

	seq, data := readData(t, c)
	if seq != 0 || string(data) != "hello" {
		t.Fatalf("replay frame = seq %d %q", seq, data)
	}

	src.feed(t, "world")
	seq, data = readData(t, c)
	if seq != 5 || string(data) != "world" {
		t.Fatalf("live frame = seq %d %q", seq, data)
	}
}

func TestResumeFromSeq(t *testing.T) {
	src := newSource(64)
	src.feed(t, "hello")
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=3")
	readHello(t, c)
	seq, data := readData(t, c)
	if seq != 3 || string(data) != "lo" {
		t.Fatalf("resume frame = seq %d %q, want 3 \"lo\"", seq, data)
	}
}

func TestReplayIsChunked(t *testing.T) {
	const size = 100 << 10
	src := newSource(200 << 10)
	src.feed(t, strings.Repeat("x", size))
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=0")
	readHello(t, c)

	var got int
	var seq uint64
	for got < size {
		s, data := readData(t, c)
		if s != seq {
			t.Fatalf("frame seq = %d, want %d", s, seq)
		}
		if len(data) > maxPayload {
			t.Fatalf("frame payload = %d, larger than %d", len(data), maxPayload)
		}
		seq += uint64(len(data))
		got += len(data)
	}
	if got != size {
		t.Fatalf("replayed %d bytes, want %d", got, size)
	}
}

func TestGapIsVisibleInSeq(t *testing.T) {
	src := newSource(16)
	src.feed(t, strings.Repeat("a", 64))
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=0")
	h := readHello(t, c)
	if h.Oldest != 48 {
		t.Fatalf("hello oldest = %d, want 48", h.Oldest)
	}
	seq, data := readData(t, c)
	if seq != 48 {
		t.Fatalf("first frame seq = %d, want 48: the browser needs the exact gap", seq)
	}
	if string(data) != strings.Repeat("a", 16) {
		t.Fatalf("first frame = %q", data)
	}
}

func TestBadFromSeq(t *testing.T) {
	srv := startServer(t, newSource(64))
	_, resp, err := dial(t, srv, "?from_seq=abc&token=secret-token", nil)
	if err == nil {
		t.Fatal("bad from_seq should fail")
	}
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad from_seq status = %v, want 400", resp)
	}
}

func TestSessionEndSendsEnd(t *testing.T) {
	src := newSource(64)
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=0")
	readHello(t, c)

	src.Session.Close()

	// The end message is text; binary frames may still be queued ahead of it.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		kind, buf, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read after close: %v", err)
		}
		if kind == websocket.TextMessage && strings.Contains(string(buf), `"end"`) {
			return
		}
	}
	t.Fatal("no end message after the session closed")
}

func TestStateMessagesCarryCounters(t *testing.T) {
	src := newSource(64)
	src.feed(t, "abc")
	srv := startServer(t, src)

	c := mustDial(t, srv, "?from_seq=3")
	readHello(t, c)

	_ = c.SetReadDeadline(time.Now().Add(statusInterval + 3*time.Second))
	for {
		kind, buf, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read state: %v", err)
		}
		if kind != websocket.TextMessage {
			continue
		}
		var msg stateMsg
		if err := json.Unmarshal(buf, &msg); err != nil || msg.Type != "state" {
			continue
		}
		if msg.RxSeq != 3 {
			t.Fatalf("rx_seq = %d, want 3", msg.RxSeq)
		}
		if msg.Port != "ttyUSB0" {
			t.Fatalf("port = %q", msg.Port)
		}
		return
	}
}

func TestReadOnlyGatewayHasNoWriteRoute(t *testing.T) {
	srv := startServer(t, newSource(64))
	req, err := http.NewRequest(http.MethodPost, srv.URL()+"api/send?token=secret-token",
		strings.NewReader(`{"data":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /api/send = %d, want 405 or 404", resp.StatusCode)
	}
}

func TestURLWithTokenEscapesSecret(t *testing.T) {
	srv := New(newSource(64), Options{Token: "a b&c"})
	srv.url = "http://127.0.0.1:1/"
	u, err := url.Parse(srv.URLWithToken())
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("token") != "a b&c" {
		t.Fatalf("token round-trip = %q", u.Query().Get("token"))
	}
}
