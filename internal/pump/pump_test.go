package pump

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
)

type readResult struct {
	data []byte
	err  error
}

type fakePort struct {
	reads   chan readResult
	closed  chan struct{}
	once    sync.Once
	idle    bool
	writeFn func([]byte) (int, error)
}

func newFakePort(buf int) *fakePort {
	return &fakePort{
		reads:  make(chan readResult, buf),
		closed: make(chan struct{}),
	}
}

func (f *fakePort) Read(p []byte) (int, error) {
	if f.idle {
		// Simulate a driver read timeout: no data, no error.
		time.Sleep(time.Millisecond)
		select {
		case <-f.closed:
			return 0, errors.New("port closed")
		default:
			return 0, nil
		}
	}
	select {
	case r := <-f.reads:
		if r.err != nil {
			return 0, r.err
		}
		return copy(p, r.data), nil
	case <-f.closed:
		return 0, errors.New("port closed")
	}
}

func (f *fakePort) Write(p []byte) (int, error) {
	if f.writeFn != nil {
		return f.writeFn(p)
	}
	return len(p), nil
}

func (f *fakePort) SetReadTimeout(time.Duration) error { return nil }
func (f *fakePort) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestPumpReadsAcrossReconnect(t *testing.T) {
	ring := ringbuf.New(1024, "boot")
	first := newFakePort(2)
	first.reads <- readResult{data: []byte("abc")}
	first.reads <- readResult{err: errors.New("device removed")}

	second := newFakePort(2)
	second.reads <- readResult{data: []byte("def")}
	second.reads <- readResult{err: errors.New("stop")}

	var opens int
	var mu sync.Mutex
	opener := func() (Port, string, error) {
		mu.Lock()
		defer mu.Unlock()
		opens++
		if opens == 1 {
			return first, "COM7", nil
		}
		return second, "COM8", nil
	}

	var statuses []Status
	collect := func(s Status) {
		mu.Lock()
		statuses = append(statuses, s)
		mu.Unlock()
	}

	cfg := Config{ReadSize: 8, ReadTimeout: 10 * time.Millisecond, ReopenDelay: time.Millisecond}
	p := New(opener, ring, cfg, nil, collect)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	waitFor(t, func() bool { return ring.Stats().NextSeq == 6 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}

	got, err := ring.Snapshot(0, 6)
	if err != nil || string(got) != "abcdef" {
		t.Fatalf("history = %q, %v", got, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(statuses) < 3 {
		t.Fatalf("want at least 3 status events, got %d: %+v", len(statuses), statuses)
	}
	if !statuses[0].SerialOK || statuses[0].Port != "COM7" {
		t.Fatalf("first status = %+v", statuses[0])
	}
	if statuses[1].SerialOK || statuses[1].Error == "" {
		t.Fatalf("second status = %+v", statuses[1])
	}
	if !statuses[2].SerialOK || statuses[2].Port != "COM8" {
		t.Fatalf("third status = %+v", statuses[2])
	}
}

func TestPumpRetriesOpenErrors(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	port := newFakePort(2)
	port.reads <- readResult{data: []byte("x")}
	port.reads <- readResult{err: errors.New("stop")}

	var opens int
	opener := func() (Port, string, error) {
		opens++
		if opens == 1 {
			return nil, "", errors.New("no such port")
		}
		return port, "COM9", nil
	}

	var mu sync.Mutex
	var statuses []Status
	p := New(opener, ring, Config{ReopenDelay: time.Millisecond}, nil, func(s Status) {
		mu.Lock()
		statuses = append(statuses, s)
		mu.Unlock()
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	waitFor(t, func() bool { return ring.Stats().NextSeq == 1 })
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(statuses) < 2 || statuses[0].SerialOK || !statuses[1].SerialOK {
		t.Fatalf("unexpected statuses: %+v", statuses)
	}
}

func TestPumpGivesUpAfterMaxReopenAttempts(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	var opens int
	opener := func() (Port, string, error) {
		opens++
		return nil, "", errors.New("no such port")
	}

	p := New(opener, ring, Config{
		ReopenDelay:       time.Millisecond,
		MaxReopenAttempts: 5,
	}, nil, nil)

	err := p.Run(context.Background())
	if !errors.Is(err, ErrReopenExhausted) {
		t.Fatalf("Run returned %v, want ErrReopenExhausted", err)
	}
	if opens != 5 {
		t.Fatalf("opened %d times, want 5", opens)
	}
}

func TestPumpReopenAttemptsResetAfterSuccessfulOpen(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	port := newFakePort(3)
	port.reads <- readResult{data: []byte("x")}
	port.reads <- readResult{err: errors.New("device removed")}
	port.reads <- readResult{err: errors.New("stop")}

	var mu sync.Mutex
	var opens int
	opener := func() (Port, string, error) {
		mu.Lock()
		defer mu.Unlock()
		opens++
		// Fail a few times before each successful open; the budget resets once
		// the port opens, so this must not exhaust five attempts.
		if opens%3 != 0 {
			return nil, "", errors.New("transient open failure")
		}
		return port, "COM7", nil
	}

	p := New(opener, ring, Config{
		ReopenDelay:       time.Millisecond,
		MaxReopenAttempts: 5,
	}, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return opens >= 6
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}
}

func TestPumpReadTimeoutsDoNotReopen(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	port := newFakePort(1)
	port.idle = true

	var opens int
	opener := func() (Port, string, error) {
		opens++
		return port, "COM7", nil
	}

	p := New(opener, ring, Config{ReopenDelay: time.Millisecond}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	<-done

	if opens != 1 {
		t.Fatalf("opened %d times, want 1 (timeouts must not reopen)", opens)
	}
}

func TestWriteRequiresOnlinePort(t *testing.T) {
	ring := ringbuf.New(16, "boot")
	p := New(func() (Port, string, error) { return nil, "", errors.New("offline") }, ring, Config{}, nil, nil)
	if err := p.Write([]byte("x")); !errors.Is(err, ErrOffline) {
		t.Fatalf("want ErrOffline, got %v", err)
	}

	port := newFakePort(1)
	port.writeFn = func(b []byte) (int, error) { return len(b) - 1, nil }
	p.setPort(port, "COM7")
	if err := p.Write([]byte("abc")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("want io.ErrShortWrite, got %v", err)
	}
}

func TestNextDelay(t *testing.T) {
	if got := nextDelay(time.Second, 3*time.Second); got != 2*time.Second {
		t.Fatalf("got %v", got)
	}
	if got := nextDelay(2*time.Second, 3*time.Second); got != 3*time.Second {
		t.Fatalf("got %v", got)
	}
}

func TestWriteIsNeverRacedByClose(t *testing.T) {
	ring := ringbuf.New(16, "boot")
	started := make(chan struct{})
	release := make(chan struct{})
	port := newFakePort(1)
	port.writeFn = func(b []byte) (int, error) {
		close(started)
		<-release
		return len(b), nil
	}

	p := New(func() (Port, string, error) { return port, "COM7", nil }, ring, Config{}, nil, nil)
	p.setPort(port, "COM7")

	writeDone := make(chan error, 1)
	go func() { writeDone <- p.Write([]byte("x")) }()
	<-started

	// Closing while a write is in flight must be skipped, not raced.
	p.closePort(port)
	select {
	case <-port.closed:
		t.Fatal("port was closed while a write was in flight")
	default:
	}

	close(release)
	if err := <-writeDone; err != nil {
		t.Fatalf("write = %v", err)
	}

	p.closePort(port)
	select {
	case <-port.closed:
	default:
		t.Fatal("port was not closed after the write finished")
	}

	p.setPort(nil, "")
	if err := p.Write([]byte("y")); !errors.Is(err, ErrOffline) {
		t.Fatalf("want ErrOffline after the port went away, got %v", err)
	}
}
