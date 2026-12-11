// Package link implements the bridge side of the relay connection: TLS dial,
// HELLO/HELLO_ACK handshake, heartbeats, frame dispatch and reconnect with
// exponential backoff (docs/remote-serial-design.md sections 6.4 and 8.4).
//
// The connection is injected as a Dialer so the state machine can be tested
// with net.Pipe instead of a real relay.
package link

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// Fatal handshake errors: retrying cannot fix them.
var (
	ErrAuth          = errors.New("link: authentication failed")
	ErrVersion       = errors.New("link: protocol version mismatch")
	ErrDuplicate     = errors.New("link: duplicate endpoint")
	ErrNotAllowed    = errors.New("link: credential not allowed")
	ErrBadEndpoint   = errors.New("link: invalid endpoint")
	ErrHeartbeatFail = errors.New("link: heartbeat timeout")
)

// Dialer opens one relay connection.
type Dialer func(ctx context.Context) (net.Conn, error)

// Sender serializes frame writes back to the relay.
type Sender interface {
	Send(protocol.Frame) error
}

// Handler supplies handshake data and consumes post-handshake frames.
type Handler interface {
	// Hello returns the HELLO payload (platform, endpoint, token, serial, buffer...).
	Hello() (any, error)
	// Heartbeat returns the periodic HEARTBEAT payload (rx_seq, buffer...).
	Heartbeat() (any, error)
	// OnHelloAck runs once after the relay accepts the bridge.
	OnHelloAck(ack protocol.Frame, send Sender) error
	// OnFrame receives frames other than HELLO/HEARTBEAT.
	OnFrame(f protocol.Frame, send Sender) error
	// OnDisconnect runs when the session ends, before any reconnect.
	OnDisconnect(err error)
}

// Config controls session timing and reconnect backoff.
type Config struct {
	HandshakeTimeout  time.Duration
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	MinBackoff        time.Duration
	MaxBackoff        time.Duration
}

// DefaultConfig matches the design: 5 s heartbeat, 15 s timeout, 0.5-30 s
// reconnect backoff.
func DefaultConfig() Config {
	return Config{
		HandshakeTimeout:  10 * time.Second,
		HeartbeatInterval: 5 * time.Second,
		HeartbeatTimeout:  15 * time.Second,
		MinBackoff:        500 * time.Millisecond,
		MaxBackoff:        30 * time.Second,
	}
}

// writeTimeout bounds a single frame write so a black-holed relay cannot pin
// the sender.
const writeTimeout = 10 * time.Second

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = d.HandshakeTimeout
	}
	if c.HeartbeatInterval <= 0 {
		c.HeartbeatInterval = d.HeartbeatInterval
	}
	if c.HeartbeatTimeout <= 0 {
		c.HeartbeatTimeout = d.HeartbeatTimeout
	}
	if c.MinBackoff <= 0 {
		c.MinBackoff = d.MinBackoff
	}
	if c.MaxBackoff < c.MinBackoff {
		c.MaxBackoff = c.MinBackoff
	}
	return c
}

// Client owns the reconnect loop.
type Client struct {
	dial Dialer
	cfg  Config
	log  *slog.Logger
}

// NewClient builds a client. dial must be non-nil; logger may be nil.
func NewClient(dial Dialer, cfg Config, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{dial: dial, cfg: cfg.withDefaults(), log: logger}
}

// Run reconnects until ctx is cancelled or the relay rejects the bridge with a
// fatal handshake error.
func (c *Client) Run(ctx context.Context, h Handler) error {
	backoff := c.cfg.MinBackoff
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		conn, err := c.dial(ctx)
		if err != nil {
			c.log.Warn("relay dial failed", "err", err, "retry_in", backoff)
			if !sleep(ctx, jitter(backoff)) {
				return ctx.Err()
			}
			backoff = nextBackoff(backoff, c.cfg.MaxBackoff)
			continue
		}

		backoff = c.cfg.MinBackoff
		err = c.session(ctx, conn, h)
		_ = conn.Close()
		h.OnDisconnect(err)

		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrAuth) || errors.Is(err, ErrVersion) || errors.Is(err, ErrDuplicate) ||
			errors.Is(err, ErrNotAllowed) || errors.Is(err, ErrBadEndpoint) {
			c.log.Error("relay rejected bridge", "err", err)
			return err
		}
		c.log.Warn("relay session ended", "err", err, "retry_in", backoff)
		if !sleep(ctx, jitter(backoff)) {
			return ctx.Err()
		}
		backoff = nextBackoff(backoff, c.cfg.MaxBackoff)
	}
}

func (c *Client) session(ctx context.Context, conn net.Conn, h Handler) error {
	w := &writer{conn: conn}

	_ = conn.SetDeadline(time.Now().Add(c.cfg.HandshakeTimeout))
	hello, err := h.Hello()
	if err != nil {
		return err
	}
	helloFrame, err := protocol.NewJSONFrame(protocol.Hello, hello)
	if err != nil {
		return err
	}
	if err := w.Send(helloFrame); err != nil {
		return err
	}

	for {
		f, err := protocol.ReadFrame(conn)
		if err != nil {
			return err
		}
		switch f.Type {
		case protocol.HelloAck:
			_ = conn.SetDeadline(time.Time{})
			if err := h.OnHelloAck(f, w); err != nil {
				return err
			}
			return c.runSession(ctx, conn, w, h)
		case protocol.HelloErr, protocol.Error:
			return classify(f)
		default:
			return fmt.Errorf("link: unexpected handshake frame %s", f.Type)
		}
	}
}

func (c *Client) runSession(ctx context.Context, conn net.Conn, w *writer, h Handler) error {
	// Liveness is measured on the monotonic clock: a wall-clock step on the
	// tester PC must not look like a heartbeat timeout (design section 12).
	base := time.Now()
	var lastRecv atomic.Int64 // nanoseconds since base

	readErr := make(chan error, 1)
	go func() { readErr <- c.readLoop(conn, w, h, base, &lastRecv) }()

	ticker := time.NewTicker(c.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Best-effort BYE so the relay can release the device immediately.
			_ = w.Send(protocol.Frame{Type: protocol.Bye, Payload: []byte(`{"reason":"shutdown"}`)})
			_ = conn.Close()
			return ctx.Err()
		case err := <-readErr:
			return err
		case <-ticker.C:
			if time.Since(base)-time.Duration(lastRecv.Load()) > c.cfg.HeartbeatTimeout {
				return ErrHeartbeatFail
			}
			hb, err := h.Heartbeat()
			if err != nil {
				return err
			}
			f, err := protocol.NewJSONFrame(protocol.Heartbeat, hb)
			if err != nil {
				return err
			}
			if err := w.Send(f); err != nil {
				return err
			}
		}
	}
}

func (c *Client) readLoop(conn net.Conn, w *writer, h Handler, base time.Time, lastRecv *atomic.Int64) error {
	for {
		f, err := protocol.ReadFrame(conn)
		if err != nil {
			return err
		}
		lastRecv.Store(int64(time.Since(base)))

		switch f.Type {
		case protocol.Heartbeat:
			// Echo verbatim: re-encoding would fail on a malformed payload and
			// must never tear the session down.
			if err := w.Send(protocol.Frame{Type: protocol.HeartbeatAck, Payload: f.Payload}); err != nil {
				return err
			}
		case protocol.HeartbeatAck:
			// Liveness already recorded above.
		default:
			if err := h.OnFrame(f, w); err != nil {
				return err
			}
		}
	}
}

type writer struct {
	mu   sync.Mutex
	conn net.Conn
}

// Send writes one frame with a bounded deadline: a relay that stops reading
// must not pin the bridge (or defeat Ctrl-C and the heartbeat watchdog).
func (w *writer) Send(f protocol.Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := protocol.WriteFrame(w.conn, f)
	_ = w.conn.SetWriteDeadline(time.Time{})
	return err
}

// classify maps HELLO_ERR/ERROR codes to sentinel errors.
func classify(f protocol.Frame) error {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = f.DecodeJSON(&e)
	switch e.Code {
	case "auth":
		return fmt.Errorf("%w: %s", ErrAuth, e.Message)
	case "version":
		return fmt.Errorf("%w: %s", ErrVersion, e.Message)
	case "duplicate":
		return fmt.Errorf("%w: %s", ErrDuplicate, e.Message)
	case "not_allowed":
		return fmt.Errorf("%w: %s", ErrNotAllowed, e.Message)
	case "bad_endpoint":
		return fmt.Errorf("%w: %s", ErrBadEndpoint, e.Message)
	default:
		return fmt.Errorf("link: relay error %q: %s", e.Code, e.Message)
	}
}

func nextBackoff(cur, max time.Duration) time.Duration {
	next := cur * 2
	if next > max {
		return max
	}
	return next
}

// jitter returns a value in [d/2, d], so many bridges do not reconnect in sync.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + time.Duration(rand.Int63n(int64(half)+1))
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// TLSConfig describes the relay endpoint and trust material.
type TLSConfig struct {
	URL        string        // tls://host:port
	CAFile     string        // optional PEM bundle; system roots when empty
	CAPEM      string        // inline PEM bundle, used when CAFile is empty
	ServerName string        // optional override; defaults to URL host
	Insecure   bool          // tests only
	Timeout    time.Duration // dial timeout
}

// expandPath expands a leading "~" and $VAR references in a user-supplied path.
// A shell expands these before exec, but the launcher and config files pass the
// string through verbatim.
func expandPath(p string) string {
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

// NewTLSDialer builds a Dialer that verifies the relay certificate.
func NewTLSDialer(cfg TLSConfig) (Dialer, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("link: parse relay url: %w", err)
	}
	if u.Scheme != "tls" && u.Scheme != "tls+tcp" {
		return nil, fmt.Errorf("link: relay url must use tls://, got %q", u.Scheme)
	}
	if u.Hostname() == "" || u.Port() == "" {
		return nil, fmt.Errorf("link: relay url must be tls://host:port, got %q", cfg.URL)
	}
	host := u.Host
	serverName := cfg.ServerName
	if serverName == "" {
		serverName = u.Hostname()
	}
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         serverName,
		InsecureSkipVerify: cfg.Insecure,
	}
	if cfg.CAFile != "" || cfg.CAPEM != "" {
		pemBytes := []byte(cfg.CAPEM)
		source := "inline CA"
		if cfg.CAFile != "" {
			caFile := expandPath(cfg.CAFile)
			data, err := os.ReadFile(caFile)
			if err != nil {
				return nil, fmt.Errorf("link: read CA file: %w", err)
			}
			pemBytes = data
			source = caFile
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("link: no certificates in %s", source)
		}
		tlsCfg.RootCAs = pool
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	nd := &net.Dialer{Timeout: timeout}
	return func(ctx context.Context) (net.Conn, error) {
		d := &tls.Dialer{NetDialer: nd, Config: tlsCfg}
		return d.DialContext(ctx, "tcp", host)
	}, nil
}
