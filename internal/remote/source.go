// Package remote implements a relay client as a session source, so a remote
// endpoint can be viewed and controlled exactly like a local serial port.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"sync"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
)

// ErrOffline is returned by Write when the relay connection is down.
var ErrOffline = errors.New("remote: offline")

// ErrReadOnly is returned by Write when the attachment may not write: either
// the attach mode is ro, or the relay revoked the write lease.
var ErrReadOnly = errors.New("remote: read-only")

// FatalError means the relay rejected the client and retrying cannot help.
type FatalError struct {
	Code    string
	Message string
}

func (e *FatalError) Error() string { return e.Code + ": " + e.Message }

// Config describes one remote endpoint attachment.
type Config struct {
	PlatformID string
	EndpointID string
	Token      string
	Mode       string
	LastN      uint64
	Client     string

	Heartbeat        time.Duration
	HeartbeatTimeout time.Duration
	MinBackoff       time.Duration
	MaxBackoff       time.Duration
	HandshakeTimeout time.Duration
}

// DefaultConfig matches the bridge defaults.
func DefaultConfig() Config {
	return Config{
		Mode:             "rw",
		Heartbeat:        5 * time.Second,
		HeartbeatTimeout: 15 * time.Second,
		MinBackoff:       500 * time.Millisecond,
		MaxBackoff:       10 * time.Second,
		HandshakeTimeout: 10 * time.Second,
	}
}

// Source is a session.Device backed by a relay attachment.
type Source struct {
	cfg  Config
	dial link.Dialer
	ring *ringbuf.Ring
	log  *slog.Logger

	mu       sync.Mutex
	writer   *frameWriter
	lastSeq  uint64
	lastBoot string
	serialOK bool
	writable bool

	// gapSeen suppresses the client's own gap marker for the DATA frame that
	// follows a GAP frame, so one loss is reported once. It is only touched by
	// the session goroutine.
	gapSeen bool

	updates chan struct{}
}

// New builds a remote source.
func New(cfg Config, dial link.Dialer, ring *ringbuf.Ring, logger *slog.Logger) *Source {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.Mode == "" {
		cfg.Mode = "rw"
	}
	d := DefaultConfig()
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = d.Heartbeat
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = d.HeartbeatTimeout
	}
	if cfg.MinBackoff <= 0 {
		cfg.MinBackoff = d.MinBackoff
	}
	if cfg.MaxBackoff < cfg.MinBackoff {
		cfg.MaxBackoff = d.MaxBackoff
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = d.HandshakeTimeout
	}
	return &Source{
		cfg:      cfg,
		dial:     dial,
		ring:     ring,
		log:      logger,
		writable: cfg.Mode == "rw",
		updates:  make(chan struct{}, 1),
	}
}

func (s *Source) PortName() string {
	return "remote:" + s.cfg.PlatformID + "/" + s.cfg.EndpointID
}

func (s *Source) Updates() <-chan struct{} { return s.updates }

func (s *Source) notify() {
	select {
	case s.updates <- struct{}{}:
	default:
	}
}

// Write sends TX bytes; TX is never queued across reconnects. A read-only
// attachment (mode ro, or a revoked write lease) fails fast instead of writing
// into a black hole.
func (s *Source) Write(p []byte) error {
	s.mu.Lock()
	w, writable := s.writer, s.writable
	s.mu.Unlock()
	if w == nil {
		return ErrOffline
	}
	if !writable {
		return ErrReadOnly
	}
	return w.send(protocol.Frame{Type: protocol.Tx, Payload: append([]byte(nil), p...)})
}

// Run reconnects until ctx is cancelled or a fatal attach error occurs.
func (s *Source) Run(ctx context.Context) error {
	backoff := s.cfg.MinBackoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conn, err := s.dial(ctx)
		if err != nil {
			s.log.Warn("relay dial failed", "err", err, "retry_in", backoff)
			if !sleep(ctx, jitter(backoff)) {
				return ctx.Err()
			}
			backoff = nextBackoff(backoff, s.cfg.MaxBackoff)
			continue
		}
		backoff = s.cfg.MinBackoff
		err = s.session(ctx, conn)
		_ = conn.Close()
		s.setWriter(nil)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var fatal *FatalError
		if errors.As(err, &fatal) {
			return err
		}
		s.log.Warn("remote session ended", "err", err, "retry_in", backoff)
		// Make the outage visible in the log/console instead of leaving a stale view.
		s.writeMarker("\r\n[ttypal] remote disconnected; reconnecting\r\n")
		if !sleep(ctx, jitter(backoff)) {
			return ctx.Err()
		}
		backoff = nextBackoff(backoff, s.cfg.MaxBackoff)
	}
}

func (s *Source) session(ctx context.Context, conn net.Conn) error {
	w := &frameWriter{conn: conn}

	s.mu.Lock()
	fromSeq, boot := s.lastSeq, s.lastBoot
	s.mu.Unlock()
	lastN := uint64(0)
	if boot == "" {
		lastN = s.cfg.LastN
	}

	_ = conn.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	req := map[string]any{
		"protocol":    protocol.Version,
		"platform_id": s.cfg.PlatformID,
		"endpoint_id": s.cfg.EndpointID,
		"token":       s.cfg.Token,
		"mode":        s.cfg.Mode,
		"from_seq":    fromSeq,
		"boot_id":     boot,
		"last_n":      lastN,
		"client":      s.cfg.Client,
	}
	f, err := protocol.NewJSONFrame(protocol.Attach, req)
	if err != nil {
		return err
	}
	if err := w.send(f); err != nil {
		return err
	}

	resp, err := protocol.ReadFrame(conn)
	if err != nil {
		return err
	}
	var ack struct {
		BootID string `json:"boot_id"`
		Reset  bool   `json:"reset"`
		// Pointer so an absent field is not mistaken for "serial is broken".
		SerialOK *bool `json:"serial_ok"`
	}
	switch resp.Type {
	case protocol.AttachAck:
		_ = resp.DecodeJSON(&ack)
		_ = conn.SetDeadline(time.Time{})
	case protocol.AttachErr, protocol.Error:
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = resp.DecodeJSON(&e)
		if e.Message == "" {
			e.Message = "attach rejected"
		}
		switch e.Code {
		case "auth", "version", "read_only", "not_allowed", "bad_endpoint", "bad_mode":
			return &FatalError{Code: e.Code, Message: e.Message}
		default:
			return fmt.Errorf("attach: %s: %s", e.Code, e.Message)
		}
	default:
		return fmt.Errorf("unexpected handshake frame %s", resp.Type)
	}

	s.setWriter(w)
	s.log.Info("remote attached", "platform", s.cfg.PlatformID, "endpoint", s.cfg.EndpointID, "mode", s.cfg.Mode)
	if ack.Reset {
		s.writeMarker("\r\n[ttypal] remote stream reset (boot changed)\r\n")
	}
	if ack.SerialOK != nil && !*ack.SerialOK {
		s.writeMarker("\r\n[ttypal] remote serial error\r\n")
	}
	s.mu.Lock()
	if ack.SerialOK != nil {
		s.serialOK = *ack.SerialOK
	}
	s.writable = s.cfg.Mode == "rw"
	s.mu.Unlock()

	frames := make(chan protocol.Frame, 64)
	readErr := make(chan error, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			f, err := protocol.ReadFrame(conn)
			if err != nil {
				select {
				case readErr <- err:
				default:
				}
				return
			}
			select {
			case frames <- f:
			case <-done:
				return
			}
		}
	}()

	lastRecv := time.Now()
	ticker := time.NewTicker(s.cfg.Heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = w.sendJSON(protocol.Detach, map[string]any{"reason": "client exit"})
			return ctx.Err()
		case err := <-readErr:
			return err
		case f := <-frames:
			lastRecv = time.Now()
			switch f.Type {
			case protocol.Data:
				seq, data, err := protocol.ParseDataPayload(f.Payload)
				if err != nil {
					continue
				}
				s.mu.Lock()
				last, lastBoot := s.lastSeq, s.lastBoot
				s.mu.Unlock()

				// De-duplicate and detect holes by sequence number (design
				// section 5.5). Detection only applies once we hold a position
				// in this boot: the first chunk of a session (or of a new boot)
				// is accepted as-is.
				if lastBoot == ack.BootID && last > 0 {
					if seq > last && !s.gapSeen {
						s.writeMarker(fmt.Sprintf("\r\n[ttypal] remote gap: lost %d bytes (seq %d-%d)\r\n",
							seq-last, last, seq))
					}
					if seq < last {
						skip := last - seq
						if skip >= uint64(len(data)) {
							s.gapSeen = false
							continue
						}
						data = data[skip:]
						seq = last
					}
				}
				s.gapSeen = false

				s.ring.Write(data)
				s.notify()
				s.mu.Lock()
				s.lastSeq = seq + uint64(len(data))
				s.lastBoot = ack.BootID
				s.mu.Unlock()
			case protocol.Gap:
				var gap struct {
					OldestSeq uint64 `json:"oldest_seq"`
					NewestSeq uint64 `json:"newest_seq"`
					LostBytes uint64 `json:"lost_bytes"`
				}
				_ = f.DecodeJSON(&gap)
				s.writeMarker(fmt.Sprintf("\r\n[ttypal] remote gap: lost %d bytes (seq %d-%d)\r\n",
					gap.LostBytes, gap.OldestSeq, gap.NewestSeq))
				// lastSeq is deliberately NOT advanced: a bridge GAP reports the
				// ring bounds, not the gap bounds, so jumping ahead would
				// silently skip replay data that is still on its way.
				s.gapSeen = true
			case protocol.Status:
				s.updateStatus(f.Payload)
			case protocol.Error:
				var e struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}
				_ = f.DecodeJSON(&e)
				s.log.Warn("relay error", "code", e.Code, "message", e.Message)
				// Errors must reach the user, not just the debug log.
				s.writeMarker(fmt.Sprintf("\r\n[ttypal] remote error: %s: %s\r\n", e.Code, e.Message))
				// Only a revoked lease downgrades the session for good: a
				// bridge-side read_only (local share) can be switched back.
				if e.Code == "lease_expired" {
					s.mu.Lock()
					s.writable = false
					s.mu.Unlock()
				}
			case protocol.Heartbeat:
				// Echo verbatim so a malformed payload cannot break the session.
				_ = w.send(protocol.Frame{Type: protocol.HeartbeatAck, Payload: f.Payload})
			case protocol.Bye:
				return fmt.Errorf("relay closed the session")
			}
		case <-ticker.C:
			if time.Since(lastRecv) > s.cfg.HeartbeatTimeout {
				return fmt.Errorf("heartbeat timeout")
			}
			s.mu.Lock()
			rxSeq := s.lastSeq
			s.mu.Unlock()
			if err := w.sendJSON(protocol.Heartbeat, map[string]any{"rx_seq": rxSeq}); err != nil {
				return err
			}
		}
	}
}

func (s *Source) setWriter(w *frameWriter) {
	s.mu.Lock()
	s.writer = w
	s.mu.Unlock()
}

func (s *Source) writeMarker(text string) {
	s.ring.Write([]byte(text))
	s.notify()
}

func (s *Source) updateStatus(payload []byte) {
	var st struct {
		SerialOK bool   `json:"serial_ok"`
		Port     string `json:"port"`
		Error    string `json:"error"`
	}
	if json.Unmarshal(payload, &st) != nil {
		return
	}
	s.mu.Lock()
	changed := s.serialOK != st.SerialOK
	s.serialOK = st.SerialOK
	s.mu.Unlock()
	if !changed {
		return
	}
	state := "ok"
	if !st.SerialOK {
		state = "error"
		if st.Error != "" {
			state += ": " + st.Error
		}
	}
	s.writeMarker(fmt.Sprintf("\r\n[ttypal] remote serial %s\r\n", state))
}

type frameWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *frameWriter) send(f protocol.Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return protocol.WriteFrame(w.conn, f)
}

func (w *frameWriter) sendJSON(t protocol.Type, v any) error {
	f, err := protocol.NewJSONFrame(t, v)
	if err != nil {
		return err
	}
	return w.send(f)
}

func nextBackoff(cur, max time.Duration) time.Duration {
	next := cur * 2
	if next > max {
		return max
	}
	return next
}

// jitter spreads reconnects so many clients do not stampede a restarted relay.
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
