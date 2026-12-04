// Package session is the local serial hub: it owns the history ring, fans RX
// bytes out to local consumers (TUI, tail, scripts), writes the local log and
// can feed an optional bridge publisher.
//
// Data may come from a local serial port (pump) or, later, from a remote
// device; consumers do not care which.
package session

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"

	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
)

// ErrClosed is returned when writing after the session stopped.
var ErrClosed = errors.New("session: closed")

// Device is the byte source/sink behind a session. *pump.Pump implements it.
type Device interface {
	Write([]byte) error
	PortName() string
	Updates() <-chan struct{}
}

// Event is one chunk of RX bytes delivered to a subscriber. Gap is the number
// of bytes lost immediately before this chunk (ring overflow or slow reader).
type Event struct {
	Seq  uint64
	Data []byte
	Gap  uint64
}

// Subscriber receives live events. C is closed only via Done; readers should
// select on both.
type Subscriber struct {
	C    <-chan Event
	ch   chan Event
	done chan struct{}
	once sync.Once

	nextSeq    uint64
	pendingGap uint64
}

// Done is closed when the subscriber is removed or the session stops.
func (s *Subscriber) Done() <-chan struct{} { return s.done }

func (s *Subscriber) close() { s.once.Do(func() { close(s.done) }) }

// Options configures a session.
type Options struct {
	// LogWriter receives every RX chunk synchronously (raw bytes).
	LogWriter io.Writer
	Logger    *slog.Logger
	// Buffer is the per-subscriber event queue length. Defaults to 256.
	Buffer int
}

// Session is the local hub.
type Session struct {
	ring   *ringbuf.Ring
	dev    Device
	log    io.Writer
	logger *slog.Logger
	buf    int

	mu     sync.Mutex
	subs   map[*Subscriber]struct{}
	fanout uint64
	closed bool

	wake chan struct{}
	txMu sync.Mutex
}

// New builds a session around an existing ring and device.
func New(ring *ringbuf.Ring, dev Device, opts Options) *Session {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Buffer <= 0 {
		opts.Buffer = 256
	}
	return &Session{
		ring:   ring,
		dev:    dev,
		log:    opts.LogWriter,
		logger: opts.Logger,
		buf:    opts.Buffer,
		subs:   make(map[*Subscriber]struct{}),
		wake:   make(chan struct{}, 1),
	}
}

// Ring exposes the shared history ring.
func (s *Session) Ring() *ringbuf.Ring { return s.ring }

// Stats returns the ring statistics.
func (s *Session) Stats() ringbuf.Stats { return s.ring.Stats() }

// PortName returns the resolved source name.
func (s *Session) PortName() string {
	if s.dev == nil {
		return ""
	}
	return s.dev.PortName()
}

// Updates mirrors the device wake-ups so the bridge publisher can react to new
// RX without polling.
func (s *Session) Updates() <-chan struct{} {
	if s.dev == nil {
		return nil
	}
	return s.dev.Updates()
}

// Write sends TX bytes to the underlying device. All writers (local TUI, API,
// remote clients) are serialized here.
func (s *Session) Write(p []byte) error {
	if s.dev == nil {
		return ErrClosed
	}
	s.txMu.Lock()
	defer s.txMu.Unlock()
	return s.dev.Write(p)
}

// Kick asks the dispatcher to flush pending bytes (tests and manual pumps).
func (s *Session) Kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run fans RX out until ctx is cancelled.
func (s *Session) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			s.Close()
			return
		case <-s.wake:
		case <-s.Updates():
		}
		s.Flush()
	}
}

// Flush publishes all bytes appended since the last call.
func (s *Session) Flush() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	st := s.ring.Stats()
	if s.fanout >= st.NextSeq {
		s.mu.Unlock()
		return
	}
	from := s.fanout
	if from < st.OldestSeq {
		from = st.OldestSeq
	}
	to := st.NextSeq
	data, err := s.ring.Snapshot(from, to)
	if err != nil {
		s.mu.Unlock()
		return
	}
	s.fanout = to
	subs := make([]*Subscriber, 0, len(s.subs))
	for sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.Unlock()

	if s.log != nil {
		if _, err := s.log.Write(data); err != nil {
			s.logger.Warn("session log write failed", "err", err)
		}
	}
	for _, sub := range subs {
		sub.deliver(from, data)
	}
}

// Subscribe registers a consumer. When lastN > 0 the ring history is replayed
// before live events; gaps are reported on the first event.
func (s *Session) Subscribe(lastN uint64) *Subscriber {
	from := s.ring.Stats().NextSeq
	if lastN > 0 {
		if lastN < from {
			from -= lastN
		} else {
			from = 0
		}
	}
	return s.SubscribeFrom(from)
}

// SubscribeFrom registers a consumer that replays from an absolute sequence
// number (clamped to the oldest buffered byte) and then follows live data.
func (s *Session) SubscribeFrom(from uint64) *Subscriber {
	s.mu.Lock()
	st := s.ring.Stats()
	var replayGap uint64
	if from < st.OldestSeq {
		replayGap = st.OldestSeq - from
		from = st.OldestSeq
	}
	if from > st.NextSeq {
		from = st.NextSeq
	}
	replay, _ := s.ring.Snapshot(from, st.NextSeq)
	liveFrom := st.NextSeq

	sub := &Subscriber{
		ch:      make(chan Event, s.buf),
		done:    make(chan struct{}),
		nextSeq: liveFrom,
	}
	sub.C = sub.ch
	s.subs[sub] = struct{}{}
	s.mu.Unlock()

	if len(replay) > 0 || replayGap > 0 {
		sub.ch <- Event{
			Seq:  from,
			Data: replay,
			Gap:  replayGap,
		}
	}
	return sub
}

// Unsubscribe removes a consumer.
func (s *Session) Unsubscribe(sub *Subscriber) {
	s.mu.Lock()
	delete(s.subs, sub)
	s.mu.Unlock()
	sub.close()
}

// Close stops the session and releases subscribers.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	subs := make([]*Subscriber, 0, len(s.subs))
	for sub := range s.subs {
		subs = append(subs, sub)
	}
	s.subs = nil
	s.mu.Unlock()

	for _, sub := range subs {
		sub.close()
	}
}

func (sub *Subscriber) deliver(seq uint64, data []byte) {
	if sub.nextSeq >= seq+uint64(len(data)) {
		return
	}
	if seq > sub.nextSeq {
		sub.pendingGap += seq - sub.nextSeq
	}
	if seq < sub.nextSeq {
		data = data[sub.nextSeq-seq:]
		seq = sub.nextSeq
	}
	ev := Event{Seq: seq, Data: data, Gap: sub.pendingGap}
	select {
	case <-sub.done:
		return
	case sub.ch <- ev:
		sub.nextSeq = seq + uint64(len(data))
		sub.pendingGap = 0
	default:
		// Slow consumer: drop this chunk and carry the gap forward.
		sub.pendingGap += uint64(len(data))
		sub.nextSeq = seq + uint64(len(data))
	}
}
