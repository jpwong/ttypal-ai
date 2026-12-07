// Package ringbuf implements the bounded RX history buffer used by the
// bridge (docs/remote-serial-design.md section 8.3).
//
// Every byte read from the serial port is appended to a fixed-size ring and
// assigned a monotonically increasing sequence number starting at 0. The ring
// survives relay outages: the bridge keeps reading the COM port and the last
// history_bytes bytes remain available for replay.
package ringbuf

import (
	"errors"
	"sync"
)

// ErrOutOfRange is returned by Snapshot when the requested window is not
// fully covered by the buffer.
var ErrOutOfRange = errors.New("ringbuf: range outside buffer")

// Stats is a consistent snapshot of the ring state, suitable for HELLO and
// HEARTBEAT payloads.
type Stats struct {
	BootID       string `json:"boot_id"`
	HistoryBytes int    `json:"history_bytes"`
	Buffered     int    `json:"buffered_bytes"`
	OldestSeq    uint64 `json:"oldest_seq"`
	NextSeq      uint64 `json:"newest_seq"`
	LostBytes    uint64 `json:"lost_bytes"`
}

// Ring is a concurrency-safe fixed-size history buffer.
type Ring struct {
	mu     sync.RWMutex
	buf    []byte
	start  int
	size   int
	oldest uint64
	next   uint64
	lost   uint64
	bootID string
}

// New creates a ring that retains at most size bytes. size <= 0 disables
// history (writes still advance the sequence numbers).
func New(size int, bootID string) *Ring {
	if size < 0 {
		size = 0
	}
	return &Ring{
		buf:    make([]byte, size),
		bootID: bootID,
	}
}

// BootID identifies the bridge process that produced the stream.
func (r *Ring) BootID() string { return r.bootID }

// Write appends p to the history, dropping the oldest bytes when full.
// The sequence number advances by len(p) even for bytes that are dropped.
func (r *Ring) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	total := len(p)
	r.mu.Lock()
	defer r.mu.Unlock()

	capLen := len(r.buf)
	if capLen == 0 {
		r.lost += uint64(total)
		r.next += uint64(total)
		r.oldest = r.next
		return
	}

	if len(p) >= capLen {
		// The incoming slice alone fills the whole ring; everything already
		// buffered plus the prefix of p is lost.
		dropped := len(p) - capLen
		r.lost += uint64(r.size + dropped)
		p = p[dropped:]
		r.start = 0
		r.size = 0
	} else if r.size+len(p) > capLen {
		drop := r.size + len(p) - capLen
		r.lost += uint64(drop)
		r.start = (r.start + drop) % capLen
		r.size -= drop
	}

	end := (r.start + r.size) % capLen
	n := copy(r.buf[end:], p)
	copy(r.buf, p[n:])
	r.size += len(p)
	r.next += uint64(total)
	r.oldest = r.next - uint64(r.size)
}

// Snapshot copies the byte range [from, to) out of the ring. The range must
// be fully buffered; use PlanReplay to clamp or detect gaps first.
func (r *Ring) Snapshot(from, to uint64) ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if from < r.oldest || to > r.next || from > to {
		return nil, ErrOutOfRange
	}
	n := int(to - from)
	if n == 0 {
		return []byte{}, nil
	}
	out := make([]byte, n)
	begin := (r.start + int(from-r.oldest)) % len(r.buf)
	copied := copy(out, r.buf[begin:])
	copy(out[copied:], r.buf)
	return out, nil
}

// Stats returns a consistent snapshot of the ring state.
func (r *Ring) Stats() Stats {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return Stats{
		BootID:       r.bootID,
		HistoryBytes: len(r.buf),
		Buffered:     r.size,
		OldestSeq:    r.oldest,
		NextSeq:      r.next,
		LostBytes:    r.lost,
	}
}

// ReplayPlan describes which byte range the bridge should replay to a client.
type ReplayPlan struct {
	// Requested is the from_seq the client asked for (0 for last_n requests).
	Requested uint64
	// From and To delimit the replay window [From, To).
	From uint64
	To   uint64
	// Gap is true when the requested history is no longer (or not yet)
	// available, so the client must be told about lost bytes first.
	Gap bool
}

// Bytes returns the number of bytes the plan will replay.
func (p ReplayPlan) Bytes() uint64 { return p.To - p.From }

// PlanReplay implements the attach rules from section 6.6:
//
//   - last_n > 0 takes precedence over from_seq and is clamped to the oldest
//     buffered byte (best effort, no gap);
//   - from_seq inside [oldest, next] replays from there;
//   - from_seq before oldest or after next marks a gap and starts at the
//     oldest buffered byte (or at next when the buffer is empty);
//   - maxBytes > 0 caps the window, keeping the newest bytes. A cap that
//     drops requested history on a from_seq request sets Gap.
func (r *Ring) PlanReplay(fromSeq uint64, lastN uint64, maxBytes int) ReplayPlan {
	r.mu.RLock()
	defer r.mu.RUnlock()

	next, oldest := r.next, r.oldest
	plan := ReplayPlan{Requested: fromSeq, To: next}

	fromSeqRequest := lastN == 0
	if fromSeqRequest {
		if fromSeq < oldest || fromSeq > next {
			plan.From = oldest
			plan.Gap = true
		} else {
			plan.From = fromSeq
		}
	} else {
		if lastN < next {
			plan.From = next - lastN
		}
		if plan.From < oldest {
			plan.From = oldest
		}
	}

	if maxBytes > 0 && plan.To-plan.From > uint64(maxBytes) {
		plan.From = plan.To - uint64(maxBytes)
		if fromSeqRequest {
			plan.Gap = true
		}
	}
	return plan
}
