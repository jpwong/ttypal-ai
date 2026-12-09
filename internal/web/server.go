// Package web serves a read-only browser console for one running session.
//
// The gateway is embedded in the process that owns the serial port, so it reads
// RX bytes straight from the session hub (SubscribeFrom) instead of following
// the console log or re-parsing the control API. Every binary WebSocket frame
// carries the absolute RX sequence number, which lets a browser resume exactly
// where it stopped after a reload or a dropped connection and makes lost bytes
// visible without a second gap protocol.
//
// Typing is opt-in (Options.Write). When it is off the handler refuses keyboard
// frames instead of dropping them, so a stale page cannot believe it typed into
// the device. When it is on, one connection at a time holds the keyboard lease;
// the others are told to wait or to take over.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/session"
)

const (
	// maxPayload bounds one binary frame. The history replay can be several
	// megabytes, so it is split instead of written as a single frame.
	maxPayload = 32 << 10
	// statusInterval is how often the browser receives live counters.
	statusInterval = 2 * time.Second
	writeTimeout   = 10 * time.Second
	pingInterval   = 30 * time.Second
	readTimeout    = 90 * time.Second
	// DefaultAddr is used when --web is given without an address.
	DefaultAddr = "127.0.0.1:7681"
)

//go:embed assets
var assetsFS embed.FS

// Source is the slice of a running session the gateway needs. The local client
// backend satisfies it; a future aggregator can satisfy it for remote sessions.
type Source interface {
	// Write sends keyboard bytes to the device. It is only called when the
	// gateway was started with Write and the connection holds the write lease.
	Write([]byte) error
	Stats() ringbuf.Stats
	PortName() string
	LogPath() string
	ShareMode() string
	BridgeStatus() api.BridgeStatus
	SubscribeFrom(uint64) *session.Subscriber
	Unsubscribe(*session.Subscriber)
}

// Options configures the gateway.
type Options struct {
	// Session is the display name of the session.
	Session string
	// Baud is shown in the browser; zero hides it (remote attachments).
	Baud int
	// Token is the shared secret. Empty generates a random one.
	Token string
	// Write enables keyboard input. Off by default: the console is often a root
	// shell, so typing has to be asked for explicitly.
	Write bool
	// Logger receives startup and connection diagnostics.
	Logger *slog.Logger
}

// Server is one HTTP listener serving the browser console.
type Server struct {
	src    Source
	opts   Options
	logger *slog.Logger
	token  string

	ln       net.Listener
	http     *http.Server
	addr     string
	url      string
	cookie   string
	allowed  map[string]bool
	wildcard bool

	upgrader websocket.Upgrader
	files    http.Handler

	// Write lease: at most one browser connection may type at a time, so two
	// tabs cannot interleave half-commands on the same shell.
	wmu     sync.Mutex
	conns   map[*wsConn]struct{}
	holder  *wsConn
	waiting []*wsConn

	done     chan struct{}
	doneOnce sync.Once
}

// wsConn is one browser socket from the lease's point of view.
type wsConn struct {
	// out carries control messages to the connection's own write goroutine.
	out chan any
	// lastLease is the value already sent, so a broadcast only reports changes.
	lastLease string
}

// New builds a gateway. Call Start to bind it.
func New(src Source, opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Token == "" {
		opts.Token = newToken()
	}
	return &Server{
		src:    src,
		opts:   opts,
		logger: opts.Logger,
		token:  opts.Token,
		conns:  make(map[*wsConn]struct{}),
		done:   make(chan struct{}),
	}
}

// URL returns the gateway root.
func (s *Server) URL() string { return s.url }

// URLWithToken returns the root with the token, ready to paste into a browser.
func (s *Server) URLWithToken() string { return s.url + "?token=" + url.QueryEscape(s.token) }

// Token returns the shared secret.
func (s *Server) Token() string { return s.token }

// Addr returns the bound address, e.g. 127.0.0.1:51234.
func (s *Server) Addr() string { return s.addr }

// Start binds addr and serves until Close is called.
//
// A host-less address ("7681", ":7681") is downgraded to loopback on purpose:
// the serial console is usually a root shell, so listening on every interface
// has to be asked for explicitly.
func (s *Server) Start(addr string) error {
	addr, err := NormalizeAddr(addr)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", addr, err)
	}

	s.addr = ln.Addr().String()
	host, port, err := net.SplitHostPort(s.addr)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("web: listen address %q: %w", s.addr, err)
	}
	s.cookie = "ttypal_web_" + port
	displayHost := host
	switch host {
	case "", "0.0.0.0", "::":
		displayHost = "127.0.0.1"
		s.wildcard = true
	}
	s.url = "http://" + net.JoinHostPort(displayHost, port) + "/"
	s.allowed = allowedHosts(host, port)
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: maxPayload,
		CheckOrigin:     s.checkOrigin,
	}

	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("web: embedded assets: %w", err)
	}
	s.files = http.FileServer(http.FS(sub))

	s.http = &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// One page plus a handful of assets: a larger header budget is only a
		// way to spend memory on the loopback interface.
		MaxHeaderBytes: 16 << 10,
	}
	go func() {
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Warn("web gateway stopped", "err", err)
		}
	}()

	if s.wildcard {
		s.logger.Warn("web gateway listens on every interface; the token is the only protection",
			"addr", s.addr)
	}
	s.logger.Info("web console ready", "url", s.URLWithToken(), "read_only", !s.opts.Write)
	if s.opts.Write {
		s.logger.Warn("web console is writable; the token grants typing access to the device")
	}
	return nil
}

// Close stops the listener and disconnects browsers.
//
// Shutdown releases the listener and lets an in-flight request finish;
// hijacked WebSocket connections are not tracked by Shutdown, so the final
// Close is what ends them.
func (s *Server) Close() error {
	s.doneOnce.Do(func() { close(s.done) })
	if s.http == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = s.http.Shutdown(ctx)
	return s.http.Close()
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	// The API and the socket accept the token in place; the page redirects so
	// the secret leaves the address bar.
	mux.HandleFunc("/ws", s.auth(s.handleWS, false))
	mux.HandleFunc("/api/status", s.auth(s.handleStatus, false))
	mux.HandleFunc("/", s.auth(s.handleRoot, true))
	return s.guard(mux)
}

// guard rejects requests whose Host is not this listener and adds the response
// headers a console page should always have.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
		if !s.hostAllowed(r.Host) {
			http.Error(w, "unexpected Host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hostAllowed(hostport string) bool {
	if s.wildcard {
		return true
	}
	return s.allowed[strings.ToLower(hostport)]
}

// checkOrigin implements the gorilla origin policy: a browser page may only
// open the socket when it was served by this gateway. A missing Origin is a
// non-browser client (tests, scripts) and is left to the token.
func (s *Server) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return s.hostAllowed(u.Host)
}

// auth accepts the token from the query string (first visit, links) or from the
// cookie it sets, and answers with a small form when neither matches.
func (s *Server) auth(next http.HandlerFunc, redirect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok := r.URL.Query().Get("token"); tok != "" && s.validToken(tok) {
			http.SetCookie(w, &http.Cookie{
				Name:     s.cookie,
				Value:    s.token,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
			// Only a page load is worth redirecting; a POST keeps its method
			// so a rejected write still reads as a rejected write.
			if redirect && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				// Drop the secret from the address bar and from history.
				http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
				return
			}
			next(w, r)
			return
		}
		if c, err := r.Cookie(s.cookie); err == nil && s.validToken(c.Value) {
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(tokenPage)
	}
}

func (s *Server) validToken(got string) bool {
	if got == "" || len(got) != len(s.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "read-only gateway", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" {
		s.files.ServeHTTP(w, r)
		return
	}
	page, err := assetsFS.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(page)
}

// status is the JSON payload of /api/status and the WS "state" message.
type status struct {
	Session   string           `json:"session"`
	Port      string           `json:"port"`
	Baud      int              `json:"baud,omitempty"`
	RxSeq     uint64           `json:"rx_seq"`
	OldestSeq uint64           `json:"oldest_seq"`
	Buffered  int              `json:"buffered"`
	LostBytes uint64           `json:"lost_bytes"`
	Share     string           `json:"share"`
	Bridge    api.BridgeStatus `json:"bridge"`
	Log       string           `json:"log,omitempty"`
}

func (s *Server) status() status {
	st := s.src.Stats()
	return status{
		Session:   s.opts.Session,
		Port:      s.src.PortName(),
		Baud:      s.opts.Baud,
		RxSeq:     st.NextSeq,
		OldestSeq: st.OldestSeq,
		Buffered:  st.Buffered,
		LostBytes: st.LostBytes,
		Share:     s.src.ShareMode(),
		Bridge:    s.src.BridgeStatus(),
		Log:       s.src.LogPath(),
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.status())
}

// helloMsg is the first message of every WebSocket connection.
type helloMsg struct {
	Type     string `json:"type"`
	Session  string `json:"session"`
	Port     string `json:"port"`
	Baud     int    `json:"baud,omitempty"`
	ReadOnly bool   `json:"read_only"`
	// Write reports whether this connection holds the keyboard lease.
	Write    bool   `json:"write"`
	FromSeq  uint64 `json:"from_seq"`
	Oldest   uint64 `json:"oldest_seq"`
	Newest   uint64 `json:"newest_seq"`
	RxSeq    uint64 `json:"rx_seq"`
	Buffered int    `json:"buffered"`
	Share    string `json:"share"`
}

type stateMsg struct {
	Type string `json:"type"`
	status
	// Write repeats the lease so a dropped lease message heals itself.
	Write bool `json:"write"`
}

type endMsg struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

// leaseMsg tells a browser whether it may type. Holder is relative to the
// receiving connection: "you", "other" or "none".
type leaseMsg struct {
	Type   string `json:"type"`
	Holder string `json:"holder"`
}

type errorMsg struct {
	Type string `json:"type"`
	Code string `json:"code"`
}

// clientMsg is the JSON control frame a browser may send.
type clientMsg struct {
	Type string `json:"type"`
}

// closeMsg asks the connection's write goroutine to report an error and close.
type closeMsg struct {
	code    int
	reason  string
	payload any
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	var from uint64
	if v := r.URL.Query().Get("from_seq"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			http.Error(w, "from_seq must be an unsigned integer", http.StatusBadRequest)
			return
		}
		from = n
	}

	c, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade already wrote the HTTP error.
		return
	}
	defer c.Close()
	c.SetReadLimit(1 << 16)

	cc := &wsConn{out: make(chan any, 8)}
	held := s.register(cc)
	defer s.unregister(cc)

	// The reader answers pings, notices a vanished browser and carries keyboard
	// input. Device writes happen here; socket writes stay in the loop below.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_ = c.SetReadDeadline(time.Now().Add(readTimeout))
		c.SetPongHandler(func(string) error {
			return c.SetReadDeadline(time.Now().Add(readTimeout))
		})
		refused := false
		for {
			typ, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			if typ == websocket.BinaryMessage {
				if !s.opts.Write {
					// Refuse instead of dropping, so a stale UI cannot believe it
					// typed into a read-only console.
					if !refused {
						refused = true
						select {
						case cc.out <- closeMsg{
							code:    websocket.ClosePolicyViolation,
							reason:  "read-only",
							payload: errorMsg{Type: "error", Code: "read_only"},
						}:
						default:
						}
					}
					continue
				}
				if !s.isHolder(cc) {
					// Another tab holds the lease; drop the keystrokes.
					continue
				}
				if err := s.src.Write(data); err != nil {
					s.logger.Warn("web input write failed", "err", err)
				}
				continue
			}
			var msg clientMsg
			if json.Unmarshal(data, &msg) == nil && msg.Type == "takeover" {
				s.takeover(cc)
			}
		}
	}()

	sub := s.src.SubscribeFrom(from)
	defer s.src.Unsubscribe(sub)

	st := s.status()
	if !writeJSON(c, helloMsg{
		Type:     "hello",
		Session:  st.Session,
		Port:     st.Port,
		Baud:     st.Baud,
		ReadOnly: !s.opts.Write,
		Write:    held,
		FromSeq:  from,
		Oldest:   st.OldestSeq,
		Newest:   st.RxSeq,
		RxSeq:    st.RxSeq,
		Buffered: st.Buffered,
		Share:    st.Share,
	}) {
		return
	}

	statusTicker := time.NewTicker(statusInterval)
	defer statusTicker.Stop()
	pingTicker := time.NewTicker(pingInterval)
	defer pingTicker.Stop()

	for {
		select {
		case <-s.done:
			_ = c.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseGoingAway, "gateway stopping"),
				time.Now().Add(time.Second))
			return
		case <-readDone:
			return
		case <-sub.Done():
			// The session flushes before it closes, so deliver that tail instead
			// of dropping the last lines of a short-lived session.
			drainSub(c, sub)
			writeJSON(c, endMsg{Type: "end", Reason: "session closed"})
			_ = c.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "session closed"),
				time.Now().Add(time.Second))
			return
		case <-statusTicker.C:
			if !writeJSON(c, stateMsg{Type: "state", status: s.status(), Write: s.isHolder(cc)}) {
				return
			}
		case <-pingTicker.C:
			if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				return
			}
		case ev := <-sub.C:
			if !writeData(c, ev.Seq, ev.Data) {
				return
			}
		case v := <-cc.out:
			if cm, ok := v.(closeMsg); ok {
				if cm.payload != nil && !writeJSON(c, cm.payload) {
					return
				}
				_ = c.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(cm.code, cm.reason),
					time.Now().Add(time.Second))
				return
			}
			if !writeJSON(c, v) {
				return
			}
		}
	}
}

// register adds a connection and grants the write lease when it is free.
// It reports whether the connection may type.
func (s *Server) register(cc *wsConn) bool {
	s.wmu.Lock()
	s.conns[cc] = struct{}{}
	if s.opts.Write {
		if s.holder == nil {
			s.holder = cc
		} else {
			s.waiting = append(s.waiting, cc)
		}
	}
	held := s.holder == cc
	s.wmu.Unlock()
	s.broadcastLease()
	return held
}

// unregister releases the connection and hands the lease to the oldest waiter,
// so a page reload does not leave the new tab read-only until it is clicked.
func (s *Server) unregister(cc *wsConn) {
	s.wmu.Lock()
	delete(s.conns, cc)
	if s.holder == cc {
		s.holder = nil
		for len(s.waiting) > 0 {
			next := s.waiting[0]
			s.waiting = s.waiting[1:]
			if _, ok := s.conns[next]; ok {
				s.holder = next
				break
			}
		}
	} else {
		s.dropWaiter(cc)
	}
	s.wmu.Unlock()
	s.broadcastLease()
}

func (s *Server) dropWaiter(cc *wsConn) {
	for i, w := range s.waiting {
		if w == cc {
			s.waiting = append(s.waiting[:i], s.waiting[i+1:]...)
			return
		}
	}
}

func (s *Server) isHolder(cc *wsConn) bool {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.holder == cc
}

// takeover moves the lease to cc; the previous holder becomes a waiter.
func (s *Server) takeover(cc *wsConn) {
	if !s.opts.Write {
		return
	}
	s.wmu.Lock()
	if s.holder == cc {
		s.wmu.Unlock()
		return
	}
	old := s.holder
	s.dropWaiter(cc)
	s.holder = cc
	if old != nil {
		if _, ok := s.conns[old]; ok {
			s.waiting = append(s.waiting, old)
		}
	}
	s.wmu.Unlock()
	s.broadcastLease()
}

// broadcastLease tells every connection its current lease. Sends are
// non-blocking: the periodic state message repeats the lease anyway.
func (s *Server) broadcastLease() {
	if !s.opts.Write {
		return
	}
	type update struct {
		cc   *wsConn
		name string
	}
	s.wmu.Lock()
	updates := make([]update, 0, len(s.conns))
	for cc := range s.conns {
		name := "none"
		switch {
		case s.holder == nil:
		case s.holder == cc:
			name = "you"
		default:
			name = "other"
		}
		if cc.lastLease == name {
			continue
		}
		cc.lastLease = name
		updates = append(updates, update{cc: cc, name: name})
	}
	s.wmu.Unlock()
	for _, u := range updates {
		select {
		case u.cc.out <- leaseMsg{Type: "lease", Holder: u.name}:
		default:
		}
	}
}

// drainSub delivers everything already queued for this subscriber.
func drainSub(c *websocket.Conn, sub *session.Subscriber) {
	for {
		select {
		case ev := <-sub.C:
			if !writeData(c, ev.Seq, ev.Data) {
				return
			}
		default:
			return
		}
	}
}

// writeJSON sends one control frame. It is only called from the connection's
// write goroutine, so data and control frames never interleave.
func writeJSON(c *websocket.Conn, v any) bool {
	_ = c.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.WriteJSON(v) == nil
}

// writeData sends RX bytes in bounded frames. Each frame starts with the
// 8-byte big-endian sequence number of its first payload byte, so the browser
// can detect gaps and ask to resume from an exact offset.
func writeData(c *websocket.Conn, seq uint64, data []byte) bool {
	for len(data) > 0 {
		n := len(data)
		if n > maxPayload {
			n = maxPayload
		}
		frame := make([]byte, 8+n)
		binary.BigEndian.PutUint64(frame, seq)
		copy(frame[8:], data[:n])
		_ = c.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := c.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			return false
		}
		seq += uint64(n)
		data = data[n:]
	}
	return true
}

// NormalizeAddr turns the friendly --web values into a listen address.
//
//	"" or "on"      -> 127.0.0.1:7681
//	"0"             -> 127.0.0.1:0     (any free port)
//	"7681"          -> 127.0.0.1:7681
//	":7681"         -> 127.0.0.1:7681  (never all interfaces by accident)
//	"0.0.0.0:7681"  -> unchanged, the explicit choice
func NormalizeAddr(v string) (string, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "", "on":
		return DefaultAddr, nil
	case "0":
		return "127.0.0.1:0", nil
	}
	if !strings.Contains(v, ":") {
		if _, err := strconv.Atoi(v); err != nil {
			return "", fmt.Errorf("web: address %q needs a port, e.g. 127.0.0.1:%s", v, v)
		}
		return "127.0.0.1:" + v, nil
	}
	if strings.HasPrefix(v, ":") {
		return "127.0.0.1" + v, nil
	}
	return v, nil
}

// tokenPage is served when the request carries no valid token. It asks for the
// secret the gateway printed at startup instead of explaining the CLI.
var tokenPage = []byte(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ttypal</title>
<style>
  color-scheme: dark;
  body { background:#0b0f14; color:#c8d2dc; font:14px/1.5 ui-monospace,Menlo,Consolas,monospace;
         display:flex; min-height:100vh; margin:0; align-items:center; justify-content:center; }
  main { width:min(44rem,90vw); }
  h1 { font-size:1rem; letter-spacing:.08em; text-transform:uppercase; color:#8b98a5; }
  pre { background:#0e141b; border:1px solid #1d2733; padding:10px 12px; overflow-x:auto; color:#3fb950; }
  form { display:flex; gap:8px; margin-top:16px; }
  input { flex:1; padding:8px 10px; background:#0e141b; color:#e6edf3; border:1px solid #2a3644; border-radius:4px; }
  button { padding:8px 16px; background:#1f6feb; color:#fff; border:0; border-radius:4px; cursor:pointer; }
</style></head>
<body><main>
<h1>ttypal console</h1>
<p>This gateway requires the session token. It is printed once when the session starts:</p>
<pre>web console ready url=http://127.0.0.1:7681/?token=...</pre>
<form method="get"><input name="token" autofocus autocomplete="off" spellcheck="false" placeholder="token"><button>Open</button></form>
</main></body></html>`)

func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing means the process cannot keep a secret; the
		// caller gets an unpredictable-but-weak token rather than none.
		return fmt.Sprintf("t%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func allowedHosts(host, port string) map[string]bool {
	out := map[string]bool{}
	add := func(h string) { out[strings.ToLower(net.JoinHostPort(h, port))] = true }
	switch host {
	case "", "0.0.0.0", "::":
		return out // wildcard: hostAllowed accepts everything
	}
	add(host)
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		add("localhost")
		add("127.0.0.1")
		add("::1")
	}
	if host == "localhost" {
		add("127.0.0.1")
		add("::1")
	}
	return out
}
