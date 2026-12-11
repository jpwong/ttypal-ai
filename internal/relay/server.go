package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

const (
	handshakeTimeout   = 10 * time.Second
	writeTimeout       = 10 * time.Second
	ctrlEnqueueTimeout = 5 * time.Second
	dataQueueFrames    = 128
)

// Server is the relay state machine.
type Server struct {
	cfg Config
	// creds is an immutable credential snapshot. SIGHUP reloads replace it
	// atomically, so an in-flight handshake always sees one consistent table.
	creds atomic.Pointer[Tokens]
	gen   atomic.Uint64
	log   *slog.Logger

	mu      sync.Mutex
	devices map[endpointKey]*deviceState

	conns atomic.Int64
}

// endpointKey is the relay's identity for one serial endpoint. Platform and
// endpoint are explicit fields so no code has to split a device_id string.
type endpointKey struct {
	Platform string
	Endpoint string
}

func (k endpointKey) String() string { return k.Platform + "/" + k.Endpoint }

type deviceState struct {
	key           endpointKey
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
	s := &Server{
		cfg:     cfg,
		log:     logger,
		devices: make(map[endpointKey]*deviceState),
	}
	s.creds.Store(&tokens)
	return s
}

// auth resolves a token against the current immutable snapshot.
func (s *Server) auth(token string) (string, Credential, bool) {
	if t := s.creds.Load(); t != nil {
		return t.Auth(token)
	}
	return "", Credential{}, false
}

// Reload re-reads every credential source and atomically replaces the table.
// Invalid input leaves the previous snapshot in place; the caller decides
// whether a failed reload is fatal (it is at startup, it is not on SIGHUP).
func (s *Server) Reload() error {
	next, warnings, err := LoadAuth(s.cfg.Auth)
	if err != nil {
		s.audit("credentials_reload_failed", "err", err.Error())
		return err
	}
	for _, w := range warnings {
		s.log.Warn("credentials warning", "detail", w)
	}
	old := s.creds.Swap(&next)
	gen := s.gen.Add(1)
	added, removed := diffCredentials(old, &next)
	s.log.Info("credentials reloaded",
		"generation", gen, "count", len(next.Credentials), "added", added, "removed", removed)
	s.audit("credentials_reloaded", "generation", gen, "count", len(next.Credentials))
	return nil
}

// Generation is the number of successful reloads since process start.
func (s *Server) Generation() uint64 { return s.gen.Load() }

// CredentialCount is the size of the current snapshot.
func (s *Server) CredentialCount() int {
	if t := s.creds.Load(); t != nil {
		return len(t.Credentials)
	}
	return 0
}

func diffCredentials(old, next *Tokens) (added, removed []string) {
	if old == nil {
		old = &Tokens{}
	}
	for name := range next.Credentials {
		if _, ok := old.Credentials[name]; !ok {
			added = append(added, name)
		}
	}
	for name := range old.Credentials {
		if _, ok := next.Credentials[name]; !ok {
			removed = append(removed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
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

func (s *Server) handleBridge(ctx context.Context, nc net.Conn, w *writer, f protocol.Frame) {
	remote := nc.RemoteAddr().String()
	var hello protocol.HelloPayload
	if err := f.DecodeJSON(&hello); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		s.audit("hello_err", "remote", remote, "code", "bad_frame")
		return
	}
	if hello.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		s.audit("hello_err", "platform", hello.PlatformID, "endpoint", hello.EndpointID, "remote", remote, "code", "version")
		return
	}
	key := endpointKey{Platform: hello.PlatformID, Endpoint: hello.EndpointID}
	if !protocol.ValidName(key.Platform) || !protocol.ValidName(key.Endpoint) {
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "bad_endpoint", "message": "invalid platform or endpoint name"})
		s.audit("hello_err", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "bad_endpoint")
		return
	}
	credential, cred, ok := s.auth(hello.Token)
	if !ok {
		s.log.Warn("bridge auth failed", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote)
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "auth", "message": "invalid token"})
		s.audit("hello_err", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "auth")
		return
	}
	if !cred.CanPublish(key.Platform, key.Endpoint) {
		s.log.Warn("bridge publish denied", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote)
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "not_allowed", "message": "credential may not publish this endpoint"})
		s.audit("hello_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "not_allowed")
		return
	}

	now := time.Now()
	s.mu.Lock()
	ds := s.devices[key]
	if ds == nil {
		ds = &deviceState{key: key}
		s.devices[key] = ds
	}
	if ds.bridge != nil {
		s.mu.Unlock()
		s.log.Warn("duplicate bridge", "platform", key.Platform, "endpoint", key.Endpoint)
		_ = sendJSON(w, protocol.HelloErr, map[string]any{"code": "duplicate", "message": "endpoint already connected"})
		s.audit("hello_err", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "duplicate")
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
		"platform_id":         key.Platform,
		"endpoint_id":         key.Endpoint,
		"credential":          credential,
		"heartbeat_s":         s.cfg.Limits.HeartbeatS,
		"heartbeat_timeout_s": s.cfg.Limits.HeartbeatTimeoutS,
		"lease_ttl_s":         s.cfg.Limits.LeaseTTLS,
		"max_frame":           s.cfg.Limits.MaxFrame,
		"max_replay_bytes":    s.cfg.Limits.MaxReplayBytes,
	})

	s.log.Info("bridge connected", "platform", key.Platform, "endpoint", key.Endpoint, "credential", credential, "remote", remote)
	s.audit("bridge_connect", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "bridge_version", hello.BridgeVersion)
	defer s.bridgeGone(ds, w, nc)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrameLimit(nc, s.cfg.Limits.MaxFrame)
		if err != nil {
			s.audit("bridge_disconnect", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "err", err.Error())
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
				s.log.Warn("ignoring malformed STATUS from bridge", "platform", key.Platform, "endpoint", key.Endpoint)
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
				s.log.Warn("ignoring malformed HEARTBEAT from bridge", "platform", key.Platform, "endpoint", key.Endpoint, "err", err)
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
			s.log.Info("bridge said bye", "platform", key.Platform, "endpoint", key.Endpoint)
			return

		default:
			s.log.Debug("ignoring bridge frame", "platform", key.Platform, "endpoint", key.Endpoint, "type", f.Type)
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

	s.log.Info("bridge disconnected", "platform", ds.key.Platform, "endpoint", ds.key.Endpoint, "remote", nc.RemoteAddr().String())
	s.audit("bridge_offline", "platform", ds.key.Platform, "endpoint", ds.key.Endpoint, "remote", nc.RemoteAddr().String())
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

func (s *Server) handleClient(ctx context.Context, nc net.Conn, w *writer, f protocol.Frame) {
	remote := nc.RemoteAddr().String()
	var msg protocol.AttachPayload
	if err := f.DecodeJSON(&msg); err != nil {
		_ = sendError(w, "bad_frame", err.Error())
		s.audit("attach_err", "remote", remote, "code", "bad_frame")
		return
	}
	if msg.Protocol != protocol.Version {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "version", "message": "unsupported protocol"})
		s.audit("attach_err", "platform", msg.PlatformID, "endpoint", msg.EndpointID, "remote", remote, "code", "version")
		return
	}
	key := endpointKey{Platform: msg.PlatformID, Endpoint: msg.EndpointID}
	if !protocol.ValidName(key.Platform) || !protocol.ValidName(key.Endpoint) {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "bad_endpoint", "message": "invalid platform or endpoint name"})
		s.audit("attach_err", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "bad_endpoint")
		return
	}
	credential, cred, ok := s.auth(msg.Token)
	if !ok {
		s.log.Warn("client auth failed", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote)
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "auth", "message": "invalid token"})
		s.audit("attach_err", "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "auth")
		return
	}

	mode := msg.Mode
	if mode == "" {
		mode = "ro"
	}
	if mode != "rw" && mode != "ro" {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "bad_mode", "message": "mode must be rw or ro"})
		s.audit("attach_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "bad_mode")
		return
	}
	if !cred.CanConsume(key.Platform, key.Endpoint, "ro") {
		s.log.Warn("client consume denied", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote)
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "not_allowed", "message": "credential may not consume this endpoint"})
		s.audit("attach_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "not_allowed")
		return
	}
	if mode == "rw" && !cred.CanConsume(key.Platform, key.Endpoint, "rw") {
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "read_only", "message": "token is read-only"})
		s.audit("attach_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "read_only")
		return
	}

	now := time.Now()
	s.mu.Lock()
	ds := s.devices[key]
	if ds == nil || ds.bridge == nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "offline", "message": "bridge is offline"})
		s.audit("attach_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "offline")
		return
	}
	if ds.client != nil {
		s.mu.Unlock()
		_ = sendJSON(w, protocol.AttachErr, map[string]any{"code": "busy", "message": "endpoint already has a client"})
		s.audit("attach_err", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "code", "busy")
		return
	}
	cc := newClientPeer(s, nc, w, credential, key, mode, s.cfg.Limits.ClientQueueBytes)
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
		s.audit("lease_grant", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "ttl_s", s.cfg.Limits.LeaseTTLS)
	}

	_ = sendJSON(w, protocol.AttachAck, map[string]any{
		"platform_id": key.Platform,
		"endpoint_id": key.Endpoint,
		"credential":  credential,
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
	_ = bridge.sendJSON(protocol.StreamStart, map[string]any{
		"platform_id": key.Platform,
		"endpoint_id": key.Endpoint,
	})
	ds.ctlMu.Unlock()

	s.log.Info("client attached", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "mode", mode, "remote", remote)
	s.audit("client_attach", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "mode", mode, "remote", remote)

	go cc.writeLoop(ctx)
	go cc.leaseLoop(ctx)
	defer s.clientGone(cc, bridge)

	timeout := time.Duration(s.cfg.Limits.HeartbeatTimeoutS) * time.Second
	for {
		_ = nc.SetReadDeadline(time.Now().Add(timeout))
		f, err := protocol.ReadFrameLimit(nc, s.cfg.Limits.MaxFrame)
		if err != nil {
			s.audit("client_timeout", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "remote", remote, "err", err.Error())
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
			s.audit("client_detach", "credential", credential, "platform", key.Platform, "endpoint", key.Endpoint, "reason", "detach")
			return
		case protocol.Bye:
			return
		default:
			s.log.Debug("ignoring client frame", "credential", credential, "type", f.Type)
		}
	}
}

func (s *Server) clientGone(cc *clientPeer, bridge *writer) {
	// Stop the writer after it has drained queued control frames.
	cc.close()

	s.mu.Lock()
	ds := s.devices[cc.key]
	s.mu.Unlock()

	if ds != nil {
		// STREAM_STOP must reach the bridge before the device slot is released,
		// otherwise the next client's STREAM_START can be followed by this
		// STREAM_STOP and live streaming stops silently.
		ds.ctlMu.Lock()
		if bridge != nil {
			_ = bridge.sendJSON(protocol.StreamStop, map[string]any{
				"platform_id": cc.key.Platform,
				"endpoint_id": cc.key.Endpoint,
			})
		}
		s.mu.Lock()
		if ds.client == cc {
			ds.client = nil
			ds.leaseUntil = time.Time{}
		}
		s.mu.Unlock()
		ds.ctlMu.Unlock()
	}

	s.log.Info("client detached", "credential", cc.name, "platform", cc.key.Platform, "endpoint", cc.key.Endpoint)
	s.audit("client_detach", "credential", cc.name, "platform", cc.key.Platform, "endpoint", cc.key.Endpoint)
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
	credential, cred, ok := s.auth(req.Token)
	if !ok {
		_ = sendError(w, "auth", "invalid token")
		s.audit("list_err", "remote", remote, "code", "auth")
		return
	}

	s.mu.Lock()
	groups := make(map[string][]protocol.EndpointInfo)
	for key, ds := range s.devices {
		if !cred.CanSee(key.Platform, key.Endpoint) {
			continue
		}
		e := protocol.EndpointInfo{
			EndpointID:    key.Endpoint,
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
		groups[key.Platform] = append(groups[key.Platform], e)
	}
	s.mu.Unlock()

	platforms := make([]string, 0, len(groups))
	for platform := range groups {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	out := make([]protocol.PlatformInfo, 0, len(platforms))
	for _, platform := range platforms {
		entries := groups[platform]
		sort.Slice(entries, func(i, j int) bool { return entries[i].EndpointID < entries[j].EndpointID })
		out = append(out, protocol.PlatformInfo{PlatformID: platform, Endpoints: entries})
	}

	_ = sendJSON(w, protocol.ListResp, protocol.ListResponse{
		Credential: credential,
		Publish:    cred.Publish,
		Consume:    cred.Consume,
		Platforms:  out,
	})
}

// ---------------------------------------------------------------- client peer

type clientPeer struct {
	s    *Server
	nc   net.Conn
	w    *writer
	name string
	key  endpointKey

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

func newClientPeer(s *Server, nc net.Conn, w *writer, name string, key endpointKey, mode string, queueBytes int) *clientPeer {
	budget := queueBytes
	if budget <= 0 {
		budget = 512 << 10
	}
	return &clientPeer{
		s:        s,
		nc:       nc,
		w:        w,
		name:     name,
		key:      key,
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
	if ds := c.s.devices[c.key]; ds != nil {
		bootID = ds.bootID
	}
	c.s.mu.Unlock()
	c.s.audit("gap_drop", "credential", c.name, "platform", c.key.Platform, "endpoint", c.key.Endpoint,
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
	ds := c.s.devices[c.key]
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
	ds := c.s.devices[c.key]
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
	ds := c.s.devices[c.key]
	expired := ds != nil && ds.client == c && !ds.leaseUntil.IsZero() && time.Now().After(ds.leaseUntil)
	c.s.mu.Unlock()
	return expired
}

func (c *clientPeer) expire() {
	c.mu.Lock()
	c.mode = "ro"
	c.mu.Unlock()
	c.s.audit("lease_expire", "credential", c.name, "platform", c.key.Platform, "endpoint", c.key.Endpoint)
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
