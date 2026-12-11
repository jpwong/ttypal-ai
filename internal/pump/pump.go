// Package pump supervises the serial port: it keeps reading RX bytes into the
// history ring, reopens the port after errors and exposes a serialized write
// path for TX.
//
// It deliberately depends on a small Port interface so the reconnect state
// machine can be unit tested without hardware.
package pump

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
)

// ErrOffline is returned by Write when no serial port is currently open.
var ErrOffline = errors.New("pump: serial port offline")

// ErrReopenExhausted is returned by Run when the port cannot be reopened after
// MaxReopenAttempts consecutive failures.
var ErrReopenExhausted = errors.New("pump: serial reopen attempts exhausted")

// Port is the subset of serial.Port the pump needs.
type Port interface {
	io.ReadWriter
	SetReadTimeout(time.Duration) error
	Close() error
}

// Opener opens a serial port and reports the resolved name (for STATUS).
type Opener func() (Port, string, error)

// Status is the serial STATUS payload from the design (section 6.7).
type Status struct {
	SerialOK bool   `json:"serial_ok"`
	Port     string `json:"port,omitempty"`
	Error    string `json:"error,omitempty"`
	At       int64  `json:"ts"`
}

// Config controls the read loop and reopen backoff.
type Config struct {
	ReadSize       int
	ReadTimeout    time.Duration
	ReopenDelay    time.Duration
	MaxReopenDelay time.Duration
	// MaxReopenAttempts bounds consecutive failed reopen attempts before Run
	// gives up. Zero selects the default (5); a negative value retries forever.
	MaxReopenAttempts int
}

// DefaultConfig matches the design defaults: 4 KiB reads, short read timeout,
// a bounded reopen backoff and at most 5 consecutive reopen attempts.
func DefaultConfig() Config {
	return Config{
		ReadSize:          4096,
		ReadTimeout:       100 * time.Millisecond,
		ReopenDelay:       500 * time.Millisecond,
		MaxReopenDelay:    5 * time.Second,
		MaxReopenAttempts: 5,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.ReadSize <= 0 {
		c.ReadSize = d.ReadSize
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = d.ReadTimeout
	}
	if c.ReopenDelay <= 0 {
		c.ReopenDelay = d.ReopenDelay
	}
	if c.MaxReopenDelay < c.ReopenDelay {
		c.MaxReopenDelay = c.ReopenDelay
	}
	if c.MaxReopenAttempts == 0 {
		c.MaxReopenAttempts = d.MaxReopenAttempts
	}
	return c
}

// Pump owns the serial read loop and the current port handle.
type Pump struct {
	open     Opener
	ring     *ringbuf.Ring
	cfg      Config
	log      *slog.Logger
	onStatus func(Status)

	mu   sync.RWMutex
	port Port
	name string

	// ioMu serialises port.Write against port.Close. The serial library has no
	// write timeout and its Read/Write are not safe against a concurrent Close
	// (Windows reads the handle without a lock, Unix can write to a recycled
	// fd), so a close never happens while a write is in flight.
	ioMu sync.Mutex

	wake chan struct{}
}

// New builds a pump. onStatus and logger may be nil.
func New(open Opener, ring *ringbuf.Ring, cfg Config, logger *slog.Logger, onStatus func(Status)) *Pump {
	if logger == nil {
		logger = slog.Default()
	}
	return &Pump{
		open:     open,
		ring:     ring,
		cfg:      cfg.withDefaults(),
		log:      logger,
		onStatus: onStatus,
		wake:     make(chan struct{}, 1),
	}
}

// Ring exposes the shared history ring (the relay layer replays from it).
func (p *Pump) Ring() *ringbuf.Ring { return p.ring }

// Updates is signalled (coalesced, non-blocking) after new RX bytes are
// appended, so the relay layer can stream live data without polling.
func (p *Pump) Updates() <-chan struct{} { return p.wake }

func (p *Pump) notify() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run reads the port until ctx is cancelled. Port errors trigger a reopen with
// exponential backoff capped at MaxReopenDelay; the ring keeps growing across
// reconnects as long as the process lives. After MaxReopenAttempts consecutive
// failures Run returns ErrReopenExhausted so the caller can exit instead of
// retrying a missing device forever.
func (p *Pump) Run(ctx context.Context) error {
	delay := p.cfg.ReopenDelay
	attempts := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		port, name, err := p.open()
		if err == nil {
			err = port.SetReadTimeout(p.cfg.ReadTimeout)
		}
		if err != nil {
			if port != nil {
				_ = port.Close()
			}
			p.status(false, name, err)
			attempts++
			if p.cfg.MaxReopenAttempts > 0 && attempts >= p.cfg.MaxReopenAttempts {
				p.log.Error("serial open gave up", "port", name, "err", err, "attempts", attempts)
				target := name
				if target == "" {
					target = "serial port"
				}
				return fmt.Errorf("%w after %d attempts: %s: %v", ErrReopenExhausted, attempts, target, err)
			}
			p.log.Warn("serial open failed", "port", name, "err", err, "attempt", attempts, "max", p.cfg.MaxReopenAttempts, "retry_in", delay)
			if !sleepCtx(ctx, delay) {
				return ctx.Err()
			}
			delay = nextDelay(delay, p.cfg.MaxReopenDelay)
			continue
		}

		attempts = 0
		delay = p.cfg.ReopenDelay
		p.setPort(port, name)
		p.status(true, name, nil)
		p.log.Info("serial open", "port", name)

		// Cancellation is observed by readLoop through the read timeout, so no
		// second goroutine closes the handle underneath a pending Read/Write.
		readErr := p.readLoop(ctx, port)

		p.setPort(nil, "")
		p.closePort(port)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.status(false, name, readErr)
		p.log.Warn("serial read stopped", "port", name, "err", readErr)
		if !sleepCtx(ctx, delay) {
			return ctx.Err()
		}
		delay = nextDelay(delay, p.cfg.MaxReopenDelay)
	}
}

// closePort closes port unless a write is still in flight. Skipping the close
// leaks one handle in that pathological case, which is preferable to racing the
// driver: the fd is not reused, so no bytes can reach the wrong descriptor.
func (p *Pump) closePort(port Port) {
	if !p.ioMu.TryLock() {
		p.log.Warn("serial write still in flight; leaving port handle open", "port", p.PortName())
		return
	}
	defer p.ioMu.Unlock()
	_ = port.Close()
}

func (p *Pump) readLoop(ctx context.Context, port Port) error {
	buf := make([]byte, p.cfg.ReadSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := port.Read(buf)
		if n > 0 {
			p.ring.Write(buf[:n])
			p.notify()
		}
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		return err
	}
}

// Write sends TX bytes to the current port. It is serialized with respect to
// other writers, fails fast when the port is offline and never runs
// concurrently with a close. TX is never queued.
func (p *Pump) Write(data []byte) error {
	p.mu.RLock()
	port := p.port
	p.mu.RUnlock()
	if port == nil {
		return ErrOffline
	}

	p.ioMu.Lock()
	defer p.ioMu.Unlock()

	// The port may have been replaced or dropped while we waited for the lock.
	p.mu.RLock()
	current := p.port
	p.mu.RUnlock()
	if current == nil || current != port {
		return ErrOffline
	}

	n, err := port.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// PortName returns the currently open port name, or "" when offline.
func (p *Pump) PortName() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.name
}

func (p *Pump) setPort(port Port, name string) {
	p.mu.Lock()
	p.port = port
	p.name = name
	p.mu.Unlock()
}

func (p *Pump) status(ok bool, port string, err error) {
	if p.onStatus == nil {
		return
	}
	st := Status{SerialOK: ok, Port: port, At: time.Now().UnixMilli()}
	if err != nil {
		st.Error = err.Error()
	}
	p.onStatus(st)
}

func nextDelay(delay, max time.Duration) time.Duration {
	next := delay * 2
	if next > max {
		return max
	}
	return next
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
