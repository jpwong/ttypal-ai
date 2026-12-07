package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/protocol"
)

const (
	handshakeTimeout   = 10 * time.Second
	writeTimeout       = 10 * time.Second
	ctrlEnqueueTimeout = 5 * time.Second
	dataQueueFrames    = 128
)

// Server is the relay state machine.
type Server struct {
	cfg    Config
	tokens Tokens
	log    *slog.Logger

	mu      sync.Mutex
	devices map[string]*deviceState

	conns atomic.Int64
}

type deviceState struct {
	id            string
	bridge        *writer
	bootID        string
	oldestSeq     uint64
	newestSeq     uint64
	serialOK      bool
	status        json.RawMessage
	bridgeVersion string
	client        *clientPeer
	leaseUntil    time.Time
	lastSeen      time.Time

	// ctlMu serialises control frames to the bridge (REPLAY_REQ/STREAM_START/
	// STREAM_STOP) so a late STREAM_STOP can never overtake the next client's
	// STREAM_START.
	ctlMu sync.Mutex
}

// New builds a relay server.
func New(cfg Config, tokens Tokens, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		cfg:     cfg,
		tokens:  tokens,
		log:     logger,
		devices: make(map[string]*deviceState),
	}
}

// audit records a metadata-only audit event (design section 7.7). Serial
// payloads and tokens are never part of these records.
func (s *Server) audit(event string, args ...any) {
	if !s.cfg.Log.Audit {
		return
	}
	s.log.Info("audit", append([]any{"event", event}, args...)...)
}

// Serve accepts connections until ctx is cancelled or the listener fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	maxConns := int64(s.cfg.Limits.MaxConnections)
	for {
		nc, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if isTransientAcceptError(err) {
				// fd exhaustion / a transient kernel error must not kill the
				// relay; back off briefly and keep accepting.
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(100 * time.Millisecond):
				}
				continue
			}
			return err
		}
		if maxConns > 0 && s.conns.Add(1) > maxConns {
			s.conns.Add(-1)
			w := &writer{c: nc}
			_ = sendError(w, "limit", "too many connections")
			_ = nc.Close()
			s.audit("connection_rejected", "remote", nc.RemoteAddr().String(), "reason", "max_connections")
			continue
		}
		setNoDelay(nc)
		go func() {
			defer func() {
				s.conns.Add(-1)
				_ = nc.Close()
			}()
			s.handle(ctx, nc)
		}()
	}
}

func isTransientAcceptError(err error) bool {
	if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ECONNABORTED) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// setNoDelay disables Nagle on the underlying TCP connection. TLS connections
// are unwrapped first; small control frames must not wait for a full segment.
func setNoDelay(nc net.Conn) {
	type netConner interface{ NetConn() net.Conn }
	if t, ok := nc.(netConner); ok {
		nc = t.NetConn()
	}
	if tc, ok := nc.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
}

func (s *Server) handle(ctx context.Context, nc net.Conn) {
	remote := nc.RemoteAddr().String()
	_ = nc.SetReadDeadline(time.Now().Add(handshakeTimeout))
	f, err := protocol.ReadFrameLimit(nc, s.cfg.Limits.MaxFrame)
	if err != nil {
		w := &writer{c: nc}
		if errors.Is(err, protocol.ErrFrameTooLarge) {
			_ = sendError(w, "bad_frame", "frame too large")
		}
		s.audit("handshake_failed", "remote", remote, "err", err.Error())
		return
	}
	w := &writer{c: nc}
	switch f.Type {
	case protocol.Hello:
		s.handleBridge(ctx, nc, w, f)
	case protocol.Attach:
		s.handleClient(ctx, nc, w, f)
	case protocol.ListReq:
		s.handleList(w, f, remote)
	default:
		_ = sendError(w, "bad_frame", "expected HELLO, ATTACH or LIST_REQ")
		s.audit("handshake_failed", "remote", remote, "reason", "unexpected frame "+f.Type.String())
	}
}

// ---------------------------------------------------------------- bridge side

type helloMsg struct {
	Protocol      int             `json:"protocol"`
	Role          string          `json:"role"`
	DeviceID      string          `json:"device_id"`
	Token         string          `json:"token"`
	BootID        string          `json:"boot_id"`
	BridgeVersion string          `json:"bridge_version"`
	Serial        json.RawMessage `json:"serial"`
	Buffer        struct {
		HistoryBytes int    `json:"history_bytes"`
		OldestSeq    uint64 `json:"oldest_seq"`
		NewestSeq    uint64 `json:"newest_seq"`
	} `json:"buffer"`
}

func (s *Server) handleBridge(ctx context.Context, nc net.Conn, w *writer, f protocol.Frame) {
	remote := nc.RemoteAddr().String()
	var hello helloMsg
	if err := f.DecodeJSON(&hello); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		s.audit("hello_err", "remote", remote, "code", "bad_frame")
		return
	}
	if hello.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		s.audit("hello_err", "device_id", hello.DeviceID, "remote", remote, "code", "version")
		return
	}
	if _, ok := s.tokens.DeviceAuth(hello.DeviceID, hello.Token); !ok {
		s.log.Warn("bridge auth failed", "device_id", hello.DeviceID, "remote", remote)
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "auth", "message": "invalid device token"})
		s.audit("hello_err", "device_id", hello.DeviceID, "remote", remote, "code", "auth")
		return
	}

	now := time.Now()
	s.mu.Lock()
	ds := s.devices[hello.DeviceID]
	if ds == nil {
		ds = &deviceState{id: hello.DeviceID}
		s.devices[hello.DeviceID] = ds
	}
	if ds.bridge != nil {
		s.mu.Unlock()
		s.log.Warn("duplicate bridge", "device_id", hello.DeviceID)
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "duplicate", "message": "device already connected"})
		s.audit("hello_err", "device_id", hello.DeviceID, "remote", remote, "code", "duplicate")
		return
	}
	ds.bridge = w
	ds.bootID = hello.BootID
	ds.oldestSeq = hello.Buffer.OldestSeq
	ds.newestSeq = hello.Buffer.NewestSeq
	ds.bridgeVersion = hello.BridgeVersion
	ds.serialOK = serialOK(hello.Serial)
	ds.lastSeen = now
	s.mu.Unlock()

	_ = sendJSON(w, protocol.HelloAck, map[string]any{
		"protocol":            protocol.Version,
		"relay_version":       "0.1.0",
		"device_id":           hello.DeviceID,
		"heartbeat_s":         s.cfg.Limits.HeartbeatS,
		"heartbeat_timeout_s": s.cfg.Limits.HeartbeatTimeoutS,
		"lease_ttl_s":         s.cfg.Limits.LeaseTTLS,
		"max_frame":           s.cfg.Limits.MaxFrame,
		"max_replay_bytes":    s.cfg.Limits.MaxReplayBytes,
	})

	s.log.Info("bridge connected", "device_id", hello.DeviceID, "remote", remote)
	s.audit("bridge_connect", "device_id", hello.DeviceID, "remote", remote, "bridge_version", hello.BridgeVersion)
	defer s.bridgeGone(ds, w, nc)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrameLimit(nc, s.cfg.Limits.MaxFrame)
		if err != nil {
			s.audit("bridge_disconnect", "device_id", hello.DeviceID, "remote", remote, "err", err.Error())
			return
		}
		now = time.Now()

		switch f.Type {
		case protocol.Data:
			if seq, data, err := protocol.ParseDataPayload(f.Payload); err == nil {
				s.mu.Lock()
				if seq+uint64(len(data)) > ds.newestSeq {
					ds.newestSeq = seq + uint64(len(data))
				}
				if ds.oldestSeq > seq {
					ds.oldestSeq = seq
				}
				ds.lastSeen = now
				s.mu.Unlock()
			}
			s.forwardToClient(ds, f)

		case protocol.Gap:
			s.forwardToClient(ds, f)

		case protocol.Status:
			if ok, payload := decodeStatus(f.Payload); ok {
				s.mu.Lock()
				ds.status = payload
				ds.serialOK = statusSerialOK(payload)
				ds.lastSeen = now
				s.mu.Unlock()
			} else {
				s.log.Warn("ignoring malformed STATUS from bridge", "device_id", hello.DeviceID)
			}
			s.forwardToClient(ds, f)

		case protocol.TxAck, protocol.Error:
			// ERROR carries bridge-side rejections (for example a read-only
			// local share); the client must see them.
			s.forwardToClient(ds, f)

		case protocol.Heartbeat:
			var hb struct {
				RxSeq     uint64 `json:"rx_seq"`
				OldestSeq uint64 `json:"oldest_seq"`
				NewestSeq uint64 `json:"newest_seq"`
				SerialOK  bool   `json:"serial_ok"`
			}
			if err := f.DecodeJSON(&hb); err != nil {
				// Do not zero the cached stream state on a malformed payload.
				s.log.Warn("ignoring malformed HEARTBEAT from bridge", "device_id", hello.DeviceID, "err", err)
			} else {
				s.mu.Lock()
				ds.oldestSeq = hb.OldestSeq
				ds.newestSeq = hb.NewestSeq
				ds.serialOK = hb.SerialOK
				ds.lastSeen = now
				s.mu.Unlock()
			}
			// Echo the payload verbatim: it must not be re-encoded, or a
			// malformed heartbeat would go unacknowledged.
			_ = w.send(protocol.Frame{Type: protocol.HeartbeatAck, Payload: f.Payload})

		case protocol.Bye:
			s.log.Info("bridge said bye", "device_id", hello.DeviceID)
			return

		default:
			s.log.Debug("ignoring bridge frame", "device_id", hello.DeviceID, "type", f.Type)
		}
	}
}

func (s *Server) bridgeGone(ds *deviceState, w *writer, nc net.Conn) {
	s.mu.Lock()
	if ds.bridge == w {
		ds.bridge = nil
	}
	client := ds.client
	ds.client = nil
	ds.leaseUntil = time.Time{}
	s.mu.Unlock()

	s.log.Info("bridge disconnected", "device_id", ds.id, "remote", nc.RemoteAddr().String())
	s.audit("bridge_offline", "device_id", ds.id, "remote", nc.RemoteAddr().String())
	if client != nil {
		// Queue the error first, then close gracefully so the writer drains it.
		client.sendError("offline", "bridge disconnected")
		client.close()
	}
}

func (s *Server) forwardToClient(ds *deviceState, f protocol.Frame) {
	s.mu.Lock()
	c := ds.client
	s.mu.Unlock()
	if c != nil {
		c.enqueue(f)
	}
}

// ---------------------------------------------------------------- client side

type attachMsg struct {
	Protocol int    `json:"protocol"`
	Role     string `json:"role"`
	DeviceID string `json:"device_id"`
	Token    string `json:"token"`
	Mode     string `json:"mode"`
	FromSeq  uint64 `json:"from_seq"`
	BootID   string `json:"boot_id"`
	LastN    uint64 `json:"last_n"`
	Client   string `json:"client"`
}

func (s *Server) handleClient(ctx context.Context, nc net.Conn, w *writer, f protocol.Frame) {
	remote := nc.RemoteAddr().String()
	var msg attachMsg
	if err := f.DecodeJSON(&msg); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		s.audit("attach_err", "remote", remote, "code", "bad_frame")
		return
	}
	if msg.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		s.audit("attach_err", "device_id", msg.DeviceID, "remote", remote, "code", "version")
		return
	}
	name, acl, ok := s.tokens.ClientAuth(msg.Token)
	if !ok || !acl.Allows(msg.DeviceID) {
		s.log.Warn("client auth failed", "client", name, "device_id", msg.DeviceID, "remote", remote)
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "auth", "message": "invalid client token or device"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "auth")
		return
	}
	devACL, known := s.tokens.Devices[msg.DeviceID]
	if !known {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "not_found", "message": "unknown device"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "not_found")
		return
	}
	if !devACL.AllowsClient(name) {
		s.log.Warn("client not allowed for device", "client", name, "device_id", msg.DeviceID, "remote", remote)
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "auth", "message": "device does not allow this client"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "device_acl")
		return
	}

	mode := msg.Mode
	if mode == "" {
		mode = acl.EffectiveMode()
	}
	if mode != "rw" && mode != "ro" {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "bad_frame", "message": "mode must be rw or ro"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "bad_mode")
		return
	}
	if !acl.AllowsMode(mode) {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "read_only", "message": "token is read-only"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "read_only")
		return
	}

	now := time.Now()
	s.mu.Lock()
	ds := s.devices[msg.DeviceID]
	if ds == nil || ds.bridge == nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "offline", "message": "bridge is offline"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "offline")
		return
	}
	if ds.client != nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "busy", "message": "device already has a client"})
		s.audit("attach_err", "client", name, "device_id", msg.DeviceID, "remote", remote, "code", "busy")
		return
	}
	cc := newClientPeer(s, nc, w, name, msg.DeviceID, mode, s.cfg.Limits.ClientQueueBytes)
	ds.client = cc
	if mode == "rw" {
		ds.leaseUntil = now.Add(time.Duration(s.cfg.Limits.LeaseTTLS) * time.Second)
	} else {
		ds.leaseUntil = time.Time{}
	}
	bridge := ds.bridge
	bootID := ds.bootID
	oldest := ds.oldestSeq
	newest := ds.newestSeq
	serialOK := ds.serialOK
	s.mu.Unlock()

	if mode == "rw" {
		s.audit("lease_grant", "client", name, "device_id", msg.DeviceID, "ttl_s", s.cfg.Limits.LeaseTTLS)
	}

	_ = sendJSON(w, protocol.AttachAck, map[string]any{
		"device_id":   msg.DeviceID,
		"mode":        mode,
		"boot_id":     bootID,
		"oldest_seq":  oldest,
		"newest_seq":  newest,
		"serial_ok":   serialOK,
		"reset":       msg.BootID != "" && msg.BootID != bootID,
		"lease_ttl_s": s.cfg.Limits.LeaseTTLS,
	})

	// Replay first, then live: the bridge serialises REPLAY_REQ and
	// STREAM_START through its send mutex. ctlMu keeps this pair ordered
	// against a previous client's STREAM_STOP.
	fromSeq, lastN := msg.FromSeq, msg.LastN
	if msg.BootID != "" && msg.BootID != bootID {
		fromSeq, lastN = 0, uint64(s.cfg.Limits.MaxReplayBytes)
	}
	if lastN > uint64(s.cfg.Limits.MaxReplayBytes) {
		lastN = uint64(s.cfg.Limits.MaxReplayBytes)
	}
	ds.ctlMu.Lock()
	_ = bridge.sendJSON(protocol.ReplayReq, map[string]any{
		"from_seq":  fromSeq,
		"last_n":    lastN,
		"max_bytes": s.cfg.Limits.MaxReplayBytes,
	})
	_ = bridge.sendJSON(protocol.StreamStart, map[string]any{"device_id": msg.DeviceID})
	ds.ctlMu.Unlock()

	s.log.Info("client attached", "client", name, "device_id", msg.DeviceID, "mode", mode, "remote", remote)
	s.audit("client_attach", "client", name, "device_id", msg.DeviceID, "mode", mode, "remote", remote)

	go cc.writeLoop(ctx)
	go cc.leaseLoop(ctx)
	defer s.clientGone(cc, bridge)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrameLimit(nc, s.cfg.Limits.MaxFrame)
		if err != nil {
			s.audit("client_timeout", "client", name, "device_id", msg.DeviceID, "remote", remote, "err", err.Error())
			return
		}
		switch f.Type {
		case protocol.Tx:
			if !cc.leaseValid() {
				cc.sendError("read_only", cc.writeDeniedMessage())
				continue
			}
			if err := bridge.send(protocol.Frame{Type: protocol.Tx, Payload: f.Payload}); err != nil {
				cc.sendError("offline", "bridge write failed")
			}
		case protocol.Heartbeat:
			cc.renewLease()
			_ = w.send(protocol.Frame{Type: protocol.HeartbeatAck, Payload: f.Payload})
		case protocol.Detach:
			s.audit("client_detach", "client", name, "device_id", msg.DeviceID, "reason", "detach")
			return
		case protocol.Bye:
			return
		default:
			s.log.Debug("ignoring client frame", "client", name, "type", f.Type)
		}
	}
}

func (s *Server) clientGone(cc *clientPeer, bridge *writer) {
	// Stop the writer after it has drained queued control frames.
	cc.close()

	s.mu.Lock()
	ds := s.devices[cc.deviceID]
	s.mu.Unlock()

	if ds != nil {
		// STREAM_STOP must reach the bridge before the device slot is released,
		// otherwise the next client's STREAM_START can be followed by this
		// STREAM_STOP and live streaming stops silently.
		ds.ctlMu.Lock()
		if bridge != nil {
			_ = bridge.sendJSON(protocol.StreamStop, map[string]any{"device_id": cc.deviceID})
		}
		s.mu.Lock()
		if ds.client == cc {
			ds.client = nil
			ds.leaseUntil = time.Time{}
		}
		s.mu.Unlock()
		ds.ctlMu.Unlock()
	}

	s.log.Info("client detached", "client", cc.name, "device_id", cc.deviceID)
	s.audit("client_detach", "client", cc.name, "device_id", cc.deviceID)
}

func (s *Server) handleList(w *writer, f protocol.Frame, remote string) {
	var req struct {
		Protocol int    `json:"protocol"`
		Token    string `json:"token"`
	}
	if err := f.DecodeJSON(&req); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		return
	}
	if req.Protocol != protocol.Version {
		_ = sendError(w, "version", "unsupported protocol")
		return
	}
	name, acl, ok := s.tokens.ClientAuth(req.Token)
	if !ok {
		_ = sendError(w, "auth", "invalid client token")
		s.audit("list_err", "remote", remote, "code", "auth")
		return
	}

	type entry struct {
		DeviceID      string `json:"device_id"`
		Online        bool   `json:"online"`
		SerialOK      bool   `json:"serial_ok"`
		Busy          bool   `json:"busy"`
		BootID        string `json:"boot_id,omitempty"`
		OldestSeq     uint64 `json:"oldest_seq"`
		NewestSeq     uint64 `json:"newest_seq"`
		BridgeVersion string `json:"bridge_version,omitempty"`
		LastSeen      int64  `json:"last_seen,omitempty"`
	}

	s.mu.Lock()
	out := make([]entry, 0, len(s.devices))
	for id, ds := range s.devices {
		if !acl.Allows(id) || !s.tokens.Devices[id].AllowsClient(name) {
			continue
		}
		e := entry{
			DeviceID:      id,
			Online:        ds.bridge != nil,
			SerialOK:      ds.serialOK,
			Busy:          ds.client != nil,
			BootID:        ds.bootID,
			OldestSeq:     ds.oldestSeq,
			NewestSeq:     ds.newestSeq,
			BridgeVersion: ds.bridgeVersion,
		}
		if !ds.lastSeen.IsZero() {
			e.LastSeen = ds.lastSeen.UnixMilli()
		}
		out = append(out, e)
	}
	s.mu.Unlock()

	_ = sendJSON(w, protocol.ListResp, map[string]any{"devices": out})
}

// ---------------------------------------------------------------- client peer

type clientPeer struct {
	s        *Server
	nc       net.Conn
	w        *writer
	name     string
	deviceID string

	mu   sync.Mutex
	mode string

	// ctrl carries control frames (ERROR/GAP/STATUS/TX_ACK) and is never
	// dropped; data carries DATA frames and drops the oldest on overflow.
	ctrl     chan protocol.Frame
	data     chan protocol.Frame
	done     chan struct{}
	loopDone chan struct{}
	once     sync.Once

	dataMu    sync.Mutex
	dataBytes int
	budget    int

	gapMu     sync.Mutex
	gapLost   uint64
	gapOldest uint64
	gapNewest uint64

	dropped atomic.Uint64
}

func newClientPeer(s *Server, nc net.Conn, w *writer, name, deviceID, mode string, queueBytes int) *clientPeer {
	budget := queueBytes
	if budget <= 0 {
		budget = 512 << 10
	}
	return &clientPeer{
		s:        s,
		nc:       nc,
		w:        w,
		name:     name,
		deviceID: deviceID,
		mode:     mode,
		ctrl:     make(chan protocol.Frame, 64),
		data:     make(chan protocol.Frame, dataQueueFrames),
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
		budget:   budget,
	}
}

func frameSize(f protocol.Frame) int { return protocol.HeaderSize + len(f.Payload) }

func (c *clientPeer) enqueue(f protocol.Frame) {
	if f.Type == protocol.Data {
		c.enqueueData(f)
		return
	}
	c.enqueueCtrl(f)
}

// enqueueCtrl never drops: a client that cannot accept control frames is
// considered dead.
func (c *clientPeer) enqueueCtrl(f protocol.Frame) {
	select {
	case c.ctrl <- f:
	case <-c.done:
	case <-time.After(ctrlEnqueueTimeout):
		c.closeNow()
	}
}

// enqueueData keeps the queue inside the configured byte budget by dropping the
// oldest DATA frames and recording the resulting gap.
func (c *clientPeer) enqueueData(f protocol.Frame) {
	size := frameSize(f)
	c.dataMu.Lock()
	defer c.dataMu.Unlock()

	for i := 0; i < dataQueueFrames; i++ {
		if len(c.data) == 0 {
			break
		}
		if c.dataBytes+size <= c.budget && len(c.data) < cap(c.data) {
			break
		}
		select {
		case old := <-c.data:
			c.dataBytes -= frameSize(old)
			c.noteDropped(old)
		default:
			// The writer drained the queue concurrently; re-check.
		}
	}

	select {
	case c.data <- f:
		c.dataBytes += size
	default:
		c.noteDropped(f)
	}
}

func (c *clientPeer) noteDropped(f protocol.Frame) {
	if f.Type != protocol.Data {
		return
	}
	seq, data, err := protocol.ParseDataPayload(f.Payload)
	if err != nil {
		return
	}
	c.dropped.Add(uint64(len(data)))
	c.gapMu.Lock()
	if c.gapLost == 0 {
		c.gapOldest = seq
	}
	c.gapNewest = seq + uint64(len(data))
	c.gapLost += uint64(len(data))
	c.gapMu.Unlock()
}

func (c *clientPeer) writeLoop(ctx context.Context) {
	defer func() {
		close(c.loopDone)
		_ = c.nc.Close()
	}()
	for {
		// Control frames always win over queued DATA.
		select {
		case f := <-c.ctrl:
			if err := c.w.send(f); err != nil {
				c.closeNow()
				return
			}
			continue
		default:
		}
		if err := c.flushGap(); err != nil {
			c.closeNow()
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-c.done:
			c.drainCtrl()
			return
		case f := <-c.ctrl:
			if err := c.w.send(f); err != nil {
				c.closeNow()
				return
			}
		case f := <-c.data:
			c.dataMu.Lock()
			c.dataBytes -= frameSize(f)
			c.dataMu.Unlock()
			if err := c.flushGap(); err != nil {
				c.closeNow()
				return
			}
			if err := c.w.send(f); err != nil {
				c.closeNow()
				return
			}
		}
	}
}

// drainCtrl writes whatever control frames are still queued before the writer
// exits, so a closing client still learns why it was closed.
func (c *clientPeer) drainCtrl() {
	for {
		select {
		case f := <-c.ctrl:
			if err := c.w.send(f); err != nil {
				return
			}
		default:
			return
		}
	}
}

func (c *clientPeer) flushGap() error {
	gap := c.takeGap()
	if gap.lost == 0 {
		return nil
	}
	c.s.mu.Lock()
	var bootID string
	if ds := c.s.devices[c.deviceID]; ds != nil {
		bootID = ds.bootID
	}
	c.s.mu.Unlock()
	c.s.audit("gap_drop", "client", c.name, "device_id", c.deviceID,
		"lost_bytes", gap.lost, "oldest_seq", gap.oldest, "newest_seq", gap.newest)
	return c.w.sendJSON(protocol.Gap, map[string]any{
		"boot_id":    bootID,
		"oldest_seq": gap.oldest,
		"newest_seq": gap.newest,
		"lost_bytes": gap.lost,
	})
}

type gapInfo struct {
	oldest uint64
	newest uint64
	lost   uint64
}

func (c *clientPeer) takeGap() gapInfo {
	c.gapMu.Lock()
	defer c.gapMu.Unlock()
	g := gapInfo{oldest: c.gapOldest, newest: c.gapNewest, lost: c.gapLost}
	c.gapOldest, c.gapNewest, c.gapLost = 0, 0, 0
	return g
}

func (c *clientPeer) sendError(code, message string) {
	c.enqueueCtrl(mustJSON(protocol.Error, map[string]any{"code": code, "message": message}))
}

// close asks the writer to drain queued control frames and then exit.
func (c *clientPeer) close() {
	c.once.Do(func() { close(c.done) })
}

// closeNow drops the connection immediately (write failures).
func (c *clientPeer) closeNow() {
	c.once.Do(func() {
		close(c.done)
		_ = c.nc.Close()
	})
}

func (c *clientPeer) writeDeniedMessage() string {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	if mode != "rw" {
		return "client is read-only"
	}
	return "write lease expired"
}

func (c *clientPeer) leaseValid() bool {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	if mode != "rw" {
		return false
	}
	c.s.mu.Lock()
	ds := c.s.devices[c.deviceID]
	valid := ds != nil && ds.client == c && !ds.leaseUntil.IsZero() && time.Now().Before(ds.leaseUntil)
	c.s.mu.Unlock()
	return valid
}

func (c *clientPeer) renewLease() {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	if mode != "rw" {
		return
	}
	c.s.mu.Lock()
	ds := c.s.devices[c.deviceID]
	if ds != nil && ds.client == c {
		ds.leaseUntil = time.Now().Add(time.Duration(c.s.cfg.Limits.LeaseTTLS) * time.Second)
	}
	c.s.mu.Unlock()
}

func (c *clientPeer) leaseLoop(ctx context.Context) {
	ttl := time.Duration(c.s.cfg.Limits.LeaseTTLS) * time.Second
	interval := ttl / 3
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-ticker.C:
			if c.leaseExpired() {
				c.expire()
				return
			}
		}
	}
}

func (c *clientPeer) leaseExpired() bool {
	c.mu.Lock()
	mode := c.mode
	c.mu.Unlock()
	if mode != "rw" {
		return false
	}
	c.s.mu.Lock()
	ds := c.s.devices[c.deviceID]
	expired := ds != nil && ds.client == c && !ds.leaseUntil.IsZero() && time.Now().After(ds.leaseUntil)
	c.s.mu.Unlock()
	return expired
}

func (c *clientPeer) expire() {
	c.mu.Lock()
	c.mode = "ro"
	c.mu.Unlock()
	c.s.audit("lease_expire", "client", c.name, "device_id", c.deviceID)
	c.sendError("lease_expired", "write lease expired; client is now read-only")
}

// ---------------------------------------------------------------- helpers

type writer struct {
	mu sync.Mutex
	c  net.Conn
}

func (w *writer) send(f protocol.Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	// A stalled peer must not pin the relay: bound every write.
	_ = w.c.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := protocol.WriteFrame(w.c, f)
	_ = w.c.SetWriteDeadline(time.Time{})
	return err
}

func (w *writer) sendJSON(t protocol.Type, v any) error {
	f, err := protocol.NewJSONFrame(t, v)
	if err != nil {
		return err
	}
	return w.send(f)
}

func mustJSON(t protocol.Type, v any) protocol.Frame {
	f, err := protocol.NewJSONFrame(t, v)
	if err != nil {
		panic(fmt.Sprintf("relay: encode %s: %v", t, err))
	}
	return f
}

func sendJSON(w *writer, t protocol.Type, v any) error { return w.sendJSON(t, v) }

func sendError(w *writer, code, message string) error {
	return w.sendJSON(protocol.Error, map[string]any{"code": code, "message": message})
}

func serialOK(raw json.RawMessage) bool {
	var v struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.OK
}

// decodeStatus validates a STATUS payload before it is cached.
func decodeStatus(payload []byte) (bool, json.RawMessage) {
	var v struct {
		SerialOK bool `json:"serial_ok"`
	}
	if err := json.Unmarshal(payload, &v); err != nil {
		return false, nil
	}
	return true, append(json.RawMessage(nil), payload...)
}

func statusSerialOK(raw []byte) bool {
	var v struct {
		OK bool `json:"serial_ok"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.OK
}
