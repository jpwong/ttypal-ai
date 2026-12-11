// Package bridge wires the serial pump, history ring and relay link into the
// bridge runtime: HELLO/HEARTBEAT payloads, replay, live streaming, TX and
// STATUS forwarding.
package bridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/config"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/pump"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
)

// Device is the serial side used by the runtime. *pump.Pump implements it.
type Device interface {
	Write([]byte) error
	PortName() string
	Updates() <-chan struct{}
}

// Runtime implements link.Handler and owns replay/live state.
type Runtime struct {
	cfg     config.Config
	ring    *ringbuf.Ring
	dev     Device
	bootID  string
	version string
	log     *slog.Logger
	client  *link.Client

	updates <-chan struct{}

	mu       sync.RWMutex
	send     link.Sender
	sendMu   sync.Mutex
	nextSend uint64
	// liveHigh is the highest sequence number actually transmitted as live
	// DATA in this relay session (0 when nothing was streamed yet). Replay
	// uses it to avoid re-sending a window that live streaming already covered.
	liveHigh uint64

	streaming atomic.Bool
	serialOK  atomic.Bool
	shareRO   atomic.Bool

	// txInFlight bounds concurrent serial writes so a wedged driver cannot
	// accumulate goroutines.
	txInFlight atomic.Int64

	maxDataBytes   int
	maxReplayBytes int
	txTimeout      time.Duration

	wake chan struct{}
}

// maxTxInFlight caps how many serial writes may be outstanding at once.
const maxTxInFlight = 8

// defaultTxTimeout bounds one serial write. The serial library has no write
// timeout, so the write runs on its own goroutine and the caller gives up.
const defaultTxTimeout = 5 * time.Second

// New builds a runtime. logger may be nil; bootID is generated when empty.
func New(cfg config.Config, ring *ringbuf.Ring, dev Device, dial link.Dialer, bootID, version string, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	if bootID == "" {
		bootID = NewBootID()
	}
	if version == "" {
		version = "dev"
	}
	var updates <-chan struct{}
	if dev != nil {
		updates = dev.Updates()
	}
	linkCfg := link.Config{
		HeartbeatInterval: time.Duration(cfg.Reconnect.HeartbeatS) * time.Second,
		HeartbeatTimeout:  time.Duration(cfg.Reconnect.HeartbeatTimeoutS) * time.Second,
		MinBackoff:        time.Duration(cfg.Reconnect.MinDelayMS) * time.Millisecond,
		MaxBackoff:        time.Duration(cfg.Reconnect.MaxDelayMS) * time.Millisecond,
	}
	maxData := cfg.Buffer.MaxDataBytes
	if maxData <= 0 {
		maxData = 16 << 10
	}
	if maxData > protocol.MaxPayload-8 {
		maxData = protocol.MaxPayload - 8
	}
	maxReplay := cfg.Buffer.MaxReplayBytes
	if maxReplay <= 0 {
		maxReplay = 4 << 20
	}
	return &Runtime{
		cfg:            cfg,
		ring:           ring,
		dev:            dev,
		bootID:         bootID,
		version:        version,
		log:            logger,
		client:         link.NewClient(dial, linkCfg, logger),
		updates:        updates,
		wake:           make(chan struct{}, 1),
		maxDataBytes:   maxData,
		maxReplayBytes: maxReplay,
		txTimeout:      defaultTxTimeout,
	}
}

// Run starts the live streamer and the relay reconnect loop.
func (r *Runtime) Run(ctx context.Context) error {
	go r.Stream(ctx)
	return r.client.Run(ctx, r)
}

// Stream forwards live RX bytes while a consumer is attached.
func (r *Runtime) Stream(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-r.updates:
		}
		if err := r.flushLive(); err != nil {
			r.log.Warn("live stream failed", "err", err)
		}
	}
}

// NewBootID returns a random boot identifier for this bridge process.
func NewBootID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Hello builds the HELLO payload (section 6.5).
func (r *Runtime) Hello() (any, error) {
	st := r.ring.Stats()
	port := r.cfg.Serial.Port
	if r.dev != nil {
		if name := r.dev.PortName(); name != "" {
			port = name
		}
	}
	return map[string]any{
		"protocol":       protocol.Version,
		"platform_id":    r.cfg.Platform.ID,
		"endpoint_id":    r.cfg.Endpoint.ID,
		"token":          r.cfg.Relay.Token,
		"boot_id":        r.bootID,
		"bridge_version": r.version,
		"serial": map[string]any{
			"port":      port,
			"baud":      r.cfg.Serial.Baud,
			"data_bits": r.cfg.Serial.DataBits,
			"parity":    r.cfg.Serial.Parity,
			"stop_bits": r.cfg.Serial.StopBits,
			"flow":      r.cfg.Serial.Flow,
			"dtr":       r.cfg.Serial.DTR,
			"rts":       r.cfg.Serial.RTS,
			"ok":        r.serialOK.Load(),
		},
		"buffer": map[string]any{
			"history_bytes": st.HistoryBytes,
			"oldest_seq":    st.OldestSeq,
			"newest_seq":    st.NextSeq,
		},
		"capabilities": []string{"replay", "status", "ro"},
	}, nil
}

// Heartbeat builds the periodic HEARTBEAT payload (section 6.8).
func (r *Runtime) Heartbeat() (any, error) {
	st := r.ring.Stats()
	consumers := 0
	if r.streaming.Load() {
		consumers = 1
	}
	return map[string]any{
		"rx_seq":     st.NextSeq,
		"oldest_seq": st.OldestSeq,
		"newest_seq": st.NextSeq,
		"serial_ok":  r.serialOK.Load(),
		"consumers":  consumers,
	}, nil
}

// OnHelloAck stores the sender and resets per-session stream state.
func (r *Runtime) OnHelloAck(_ protocol.Frame, sender link.Sender) error {
	r.mu.Lock()
	r.send = sender
	r.mu.Unlock()

	r.streaming.Store(false)
	r.sendMu.Lock()
	r.nextSend = r.ring.Stats().NextSeq
	r.liveHigh = 0
	r.sendMu.Unlock()

	r.log.Info("relay handshake complete", "platform", r.cfg.Platform.ID, "endpoint", r.cfg.Endpoint.ID)
	return nil
}

// OnDisconnect drops the sender so stale sessions cannot be used.
func (r *Runtime) OnDisconnect(err error) {
	r.mu.Lock()
	r.send = nil
	r.mu.Unlock()
	r.streaming.Store(false)
	if err != nil {
		r.log.Warn("relay disconnected", "err", err)
	}
}

// OnFrame handles relay control frames (section 6.4).
//
// Recoverable problems (a malformed control frame, a replay window that keeps
// moving, a serial write failure) are reported to the relay as ERROR frames and
// must NOT end the relay session: tearing the link down also drops every
// attached client.
func (r *Runtime) OnFrame(f protocol.Frame, sender link.Sender) error {
	switch f.Type {
	case protocol.ReplayReq:
		var req struct {
			FromSeq  uint64 `json:"from_seq"`
			LastN    uint64 `json:"last_n"`
			MaxBytes int    `json:"max_bytes"`
		}
		if err := f.DecodeJSON(&req); err != nil {
			r.log.Warn("ignoring malformed REPLAY_REQ", "err", err)
			return r.sendError(sender, "bad_frame", "malformed REPLAY_REQ")
		}
		return r.replay(sender, req.FromSeq, req.LastN, req.MaxBytes)

	case protocol.StreamStart:
		r.streaming.Store(true)
		r.kick()
		return nil

	case protocol.StreamStop:
		r.streaming.Store(false)
		return nil

	case protocol.Tx:
		return r.writeTX(sender, f.Payload)

	case protocol.Bye:
		r.log.Info("relay closed the session")
		return nil

	case protocol.Error:
		r.log.Warn("relay error frame", "payload", string(f.Payload))
		return nil

	default:
		r.log.Debug("ignoring relay frame", "type", f.Type)
		return nil
	}
}

// OnSerialStatus forwards STATUS and tracks serial health.
func (r *Runtime) OnSerialStatus(st pump.Status) {
	r.sendStatus(r.sender(), st)
}

func (r *Runtime) sendStatus(sender link.Sender, st pump.Status) {
	r.serialOK.Store(st.SerialOK)
	if sender == nil {
		return
	}
	f, err := protocol.NewJSONFrame(protocol.Status, st)
	if err != nil {
		return
	}
	if err := sender.Send(f); err != nil {
		r.log.Warn("send STATUS failed", "err", err)
	}
}

// sendError reports a bridge-side failure to the relay, which forwards it to the
// attached client.
func (r *Runtime) sendError(sender link.Sender, code, message string) error {
	if sender == nil {
		return nil
	}
	f, err := protocol.NewJSONFrame(protocol.Error, map[string]any{"code": code, "message": message})
	if err != nil {
		return err
	}
	return sender.Send(f)
}

// replay answers a REPLAY_REQ. Planning and snapshotting both happen under the
// send lock: the ring keeps advancing while a slow send holds it, so a plan
// taken before the lock can fall out of the buffer and must not be treated as a
// fatal error.
func (r *Runtime) replay(sender link.Sender, fromSeq, lastN uint64, maxBytes int) error {
	if maxBytes <= 0 || maxBytes > r.maxReplayBytes {
		maxBytes = r.maxReplayBytes
	}

	r.sendMu.Lock()
	defer r.sendMu.Unlock()

	for attempt := 0; attempt < 4; attempt++ {
		plan := r.ring.PlanReplay(fromSeq, lastN, maxBytes)

		// Live streaming may already have covered part of this window while we
		// waited for the lock; re-sending it would duplicate bytes.
		gapLost := uint64(0)
		if plan.Gap && fromSeq < plan.From {
			gapLost = plan.From - fromSeq
		}
		if r.liveHigh > plan.From {
			if r.liveHigh >= plan.To {
				r.log.Debug("replay window already streamed live", "from", plan.From, "to", plan.To)
				return nil
			}
			gapLost += r.liveHigh - plan.From
			plan.From = r.liveHigh
		}

		data, err := r.ring.Snapshot(plan.From, plan.To)
		if err != nil {
			// The ring advanced again; re-plan instead of dropping the session.
			continue
		}
		if plan.Gap || gapLost > 0 {
			if err := r.sendGapLocked(sender, gapLost); err != nil {
				return err
			}
		}
		if err := r.sendDataLocked(sender, plan.From, data, true); err != nil {
			return err
		}
		if plan.To > r.nextSend {
			r.nextSend = plan.To
		}
		r.log.Info("replayed history", "from", plan.From, "to", plan.To, "gap", plan.Gap)
		return nil
	}

	// The window kept moving: skip the history, tell the client honestly and
	// let live streaming continue from the current position.
	st := r.ring.Stats()
	lost := uint64(0)
	if st.NextSeq > fromSeq {
		lost = st.NextSeq - fromSeq
	}
	r.log.Warn("replay window kept moving; skipping history", "from_seq", fromSeq, "newest", st.NextSeq)
	if err := r.sendGapLocked(sender, lost); err != nil {
		return err
	}
	if st.NextSeq > r.nextSend {
		r.nextSend = st.NextSeq
	}
	return nil
}

func (r *Runtime) flushLive() error {
	if !r.streaming.Load() {
		return nil
	}
	sender := r.sender()
	if sender == nil {
		return nil
	}

	r.sendMu.Lock()
	defer r.sendMu.Unlock()

	for i := 0; i < 64; i++ {
		if !r.streaming.Load() {
			// STREAM_STOP arrived while this flush was in progress.
			return nil
		}
		st := r.ring.Stats()
		if r.nextSend >= st.NextSeq {
			return nil
		}
		from := r.nextSend
		if from < st.OldestSeq {
			if err := r.sendGapLocked(sender, st.OldestSeq-from); err != nil {
				return err
			}
			from = st.OldestSeq
		}
		to := from + uint64(r.maxDataBytes)
		if to > st.NextSeq {
			to = st.NextSeq
		}
		data, err := r.ring.Snapshot(from, to)
		if err != nil {
			// The ring advanced under us; retry on the next wake-up.
			break
		}
		if err := r.sendDataLocked(sender, from, data, false); err != nil {
			return err
		}
		r.nextSend = to
		r.liveHigh = to
	}

	// A backlog larger than one pass (or a snapshot race) needs another
	// wake-up: nothing else will produce one when the port goes quiet.
	if st := r.ring.Stats(); r.streaming.Load() && r.nextSend < st.NextSeq {
		r.kick()
	}
	return nil
}

func (r *Runtime) sendDataLocked(sender link.Sender, seq uint64, data []byte, replay bool) error {
	if len(data) == 0 {
		return nil
	}
	chunk := r.maxDataBytes
	var flags uint8
	if replay {
		flags = protocol.FlagReplay
	}
	for off := 0; off < len(data); off += chunk {
		n := chunk
		if n > len(data)-off {
			n = len(data) - off
		}
		f := protocol.Frame{
			Type:    protocol.Data,
			Flags:   flags,
			Payload: protocol.DataPayload(seq+uint64(off), data[off:off+n]),
		}
		if err := sender.Send(f); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) sendGapLocked(sender link.Sender, lost uint64) error {
	st := r.ring.Stats()
	f, err := protocol.NewJSONFrame(protocol.Gap, map[string]any{
		"boot_id":    r.bootID,
		"oldest_seq": st.OldestSeq,
		"newest_seq": st.NextSeq,
		"lost_bytes": lost,
	})
	if err != nil {
		return err
	}
	return sender.Send(f)
}

// writeTX pushes client bytes to the serial port.
//
// The write runs on its own goroutine with a timeout: the serial library has no
// write timeout, and blocking here would stall the relay read loop (and with it
// heartbeats and control frames). The caller is always answered, either with a
// TX_ACK or with an ERROR the relay forwards to the client.
func (r *Runtime) writeTX(sender link.Sender, data []byte) error {
	if r.shareRO.Load() {
		return r.sendError(sender, "read_only", "local share is read-only")
	}
	if r.dev == nil {
		return r.sendError(sender, "internal", "bridge has no serial device")
	}
	if r.txInFlight.Add(1) > maxTxInFlight {
		r.txInFlight.Add(-1)
		return r.sendError(sender, "limit", "too many serial writes in flight")
	}

	done := make(chan error, 1)
	go func() {
		defer r.txInFlight.Add(-1)
		done <- r.dev.Write(data)
	}()

	select {
	case err := <-done:
		if err != nil {
			r.sendStatus(sender, pump.Status{
				SerialOK: false,
				Port:     r.dev.PortName(),
				Error:    err.Error(),
				At:       time.Now().UnixMilli(),
			})
			return r.sendError(sender, "write_failed", "serial write failed: "+err.Error())
		}
		ack, err := protocol.NewJSONFrame(protocol.TxAck, map[string]any{"bytes": len(data)})
		if err != nil {
			return err
		}
		return sender.Send(ack)

	case <-time.After(r.txTimeout):
		r.log.Warn("serial write timed out", "bytes", len(data))
		r.sendStatus(sender, pump.Status{
			SerialOK: false,
			Port:     r.dev.PortName(),
			Error:    "write timeout",
			At:       time.Now().UnixMilli(),
		})
		return r.sendError(sender, "write_timeout", "serial write timed out")
	}
}

// SetShareReadOnly rejects remote TX while keeping sharing enabled.
func (r *Runtime) SetShareReadOnly(ro bool) { r.shareRO.Store(ro) }

func (r *Runtime) sender() link.Sender {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.send
}

func (r *Runtime) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
