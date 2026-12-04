package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/protocol"
)

const handshakeTimeout = 10 * time.Second

// Server is the relay state machine.
type Server struct {
	cfg    Config
	tokens Tokens
	log    *slog.Logger

	mu      sync.Mutex
	devices map[string]*deviceState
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

// Serve accepts connections until ctx is cancelled or the listener fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			defer nc.Close()
			s.handle(ctx, nc)
		}()
	}
}

func (s *Server) handle(ctx context.Context, nc net.Conn) {
	_ = nc.SetReadDeadline(time.Now().Add(handshakeTimeout))
	f, err := protocol.ReadFrame(nc)
	if err != nil {
		return
	}
	w := &writer{c: nc}
	switch f.Type {
	case protocol.Hello:
		s.handleBridge(ctx, nc, w, f)
	case protocol.Attach:
		s.handleClient(ctx, nc, w, f)
	case protocol.ListReq:
		s.handleList(w, f)
	default:
		_ = sendError(w, "bad_frame", "expected HELLO, ATTACH or LIST_REQ")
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
	var hello helloMsg
	if err := f.DecodeJSON(&hello); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		return
	}
	if hello.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		return
	}
	if _, ok := s.tokens.DeviceAuth(hello.DeviceID, hello.Token); !ok {
		s.log.Warn("bridge auth failed", "device_id", hello.DeviceID, "remote", nc.RemoteAddr().String())
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "auth", "message": "invalid device token"})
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
		"max_frame":           protocol.MaxPayload,
		"max_replay_bytes":    s.cfg.Limits.MaxReplayBytes,
	})

	s.log.Info("bridge connected", "device_id", hello.DeviceID, "remote", nc.RemoteAddr().String())
	defer s.bridgeGone(ds, w, nc)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrame(nc)
		if err != nil {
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

		case protocol.Gap, protocol.Status:
			if f.Type == protocol.Status {
				s.mu.Lock()
				ds.status = append(json.RawMessage(nil), f.Payload...)
				ds.serialOK = statusSerialOK(f.Payload)
				ds.lastSeen = now
				s.mu.Unlock()
			}
			s.forwardToClient(ds, f)

		case protocol.TxAck:
			s.forwardToClient(ds, f)

		case protocol.Heartbeat:
			var hb struct {
				RxSeq     uint64 `json:"rx_seq"`
				OldestSeq uint64 `json:"oldest_seq"`
				NewestSeq uint64 `json:"newest_seq"`
				SerialOK  bool   `json:"serial_ok"`
			}
			_ = f.DecodeJSON(&hb)
			s.mu.Lock()
			ds.oldestSeq = hb.OldestSeq
			ds.newestSeq = hb.NewestSeq
			ds.serialOK = hb.SerialOK
			ds.lastSeen = now
			s.mu.Unlock()
			_ = sendJSON(w, protocol.HeartbeatAck, json.RawMessage(f.Payload))

		case protocol.Bye:
			s.log.Info("bridge said bye", "device_id", hello.DeviceID)
			return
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
	if client != nil {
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
	var msg attachMsg
	if err := f.DecodeJSON(&msg); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		return
	}
	if msg.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		return
	}
	name, acl, ok := s.tokens.ClientAuth(msg.Token)
	if !ok || !acl.Allows(msg.DeviceID) {
		s.log.Warn("client auth failed", "client", name, "device_id", msg.DeviceID, "remote", nc.RemoteAddr().String())
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "auth", "message": "invalid client token or device"})
		return
	}
	mode := msg.Mode
	if mode == "" {
		mode = acl.Mode
	}
	if mode == "" {
		mode = "ro"
	}
	if !acl.AllowsMode(mode) {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "read_only", "message": "token is read-only"})
		return
	}

	now := time.Now()
	s.mu.Lock()
	ds := s.devices[msg.DeviceID]
	if ds == nil || ds.bridge == nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "offline", "message": "bridge is offline"})
		return
	}
	if ds.client != nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "busy", "message": "device already has a client"})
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
	// STREAM_START through its send mutex.
	fromSeq, lastN := msg.FromSeq, msg.LastN
	if msg.BootID != "" && msg.BootID != bootID {
		fromSeq, lastN = 0, uint64(s.cfg.Limits.MaxReplayBytes)
	}
	_ = bridge.sendJSON(protocol.ReplayReq, map[string]any{
		"from_seq":  fromSeq,
		"last_n":    lastN,
		"max_bytes": s.cfg.Limits.MaxReplayBytes,
	})
	_ = bridge.sendJSON(protocol.StreamStart, map[string]any{"device_id": msg.DeviceID})

	s.log.Info("client attached", "client", name, "device_id", msg.DeviceID,
		"mode", mode, "remote", nc.RemoteAddr().String())

	go cc.writeLoop(ctx)
	go cc.leaseLoop(ctx)
	defer s.clientGone(cc, bridge)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrame(nc)
		if err != nil {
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
			_ = sendJSON(w, protocol.HeartbeatAck, json.RawMessage(f.Payload))
		case protocol.Detach:
			return
		case protocol.Bye:
			return
		}
	}
}

func (s *Server) clientGone(cc *clientPeer, bridge *writer) {
	cc.close()
	s.mu.Lock()
	ds := s.devices[cc.deviceID]
	if ds != nil && ds.client == cc {
		ds.client = nil
		ds.leaseUntil = time.Time{}
	}
	s.mu.Unlock()

	if bridge != nil {
		_ = bridge.sendJSON(protocol.StreamStop, map[string]any{"device_id": cc.deviceID})
	}
	s.log.Info("client detached", "client", cc.name, "device_id", cc.deviceID)
}

func (s *Server) handleList(w *writer, f protocol.Frame) {
	var req struct {
		Protocol int    `json:"protocol"`
		Token    string `json:"token"`
	}
	if err := f.DecodeJSON(&req); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		return
	}
	_, acl, ok := s.tokens.ClientAuth(req.Token)
	if !ok {
		_ = sendError(w, "auth", "invalid client token")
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
		if !acl.Allows(id) {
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

	queue chan protocol.Frame
	done  chan struct{}
	once  sync.Once

	gapMu     sync.Mutex
	gapLost   uint64
	gapOldest uint64
	gapNewest uint64

	dropped atomic.Uint64
}

func newClientPeer(s *Server, nc net.Conn, w *writer, name, deviceID, mode string, queueBytes int) *clientPeer {
	capacity := queueBytes / 4096
	if capacity < 16 {
		capacity = 16
	}
	return &clientPeer{
		s:        s,
		nc:       nc,
		w:        w,
		name:     name,
		deviceID: deviceID,
		mode:     mode,
		queue:    make(chan protocol.Frame, capacity),
		done:     make(chan struct{}),
	}
}

func (c *clientPeer) enqueue(f protocol.Frame) {
	select {
	case c.queue <- f:
		return
	default:
	}
	// Queue full: drop the oldest frame and remember the gap.
	select {
	case old := <-c.queue:
		c.noteDropped(old)
	default:
	}
	select {
	case c.queue <- f:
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case f := <-c.queue:
			if f.Type == protocol.Data {
				if gap := c.takeGap(); gap.lost > 0 {
					_ = c.w.sendJSON(protocol.Gap, map[string]any{
						"oldest_seq": gap.oldest,
						"newest_seq": gap.newest,
						"lost_bytes": gap.lost,
					})
				}
			}
			if err := c.w.send(f); err != nil {
				c.close()
				return
			}
		}
	}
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
	select {
	case c.queue <- mustJSON(protocol.Error, map[string]any{"code": code, "message": message}):
	default:
	}
}

func (c *clientPeer) close() {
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
	defer c.mu.Unlock()
	if c.mode != "rw" {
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
	return protocol.WriteFrame(w.c, f)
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

func statusSerialOK(raw []byte) bool {
	var v struct {
		OK bool `json:"serial_ok"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.OK
}
