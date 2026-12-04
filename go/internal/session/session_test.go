package session

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
)

type fakeDevice struct {
	mu      sync.Mutex
	written []byte
	name    string
	updates chan struct{}
}

func newFakeDevice() *fakeDevice {
	return &fakeDevice{name: "COM5", updates: make(chan struct{}, 1)}
}

func (d *fakeDevice) Write(p []byte) error {
	d.mu.Lock()
	d.written = append(d.written, p...)
	d.mu.Unlock()
	return nil
}

func (d *fakeDevice) PortName() string         { return d.name }
func (d *fakeDevice) Updates() <-chan struct{} { return d.updates }
func (d *fakeDevice) Written() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.written...)
}

func recvEvent(t *testing.T, sub *Subscriber) Event {
	t.Helper()
	select {
	case ev := <-sub.C:
		return ev
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func TestLiveAndReplay(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	s := New(ring, newFakeDevice(), Options{Buffer: 8})

	live := s.Subscribe(0)
	ring.Write([]byte("hello"))
	s.Flush()
	ev := recvEvent(t, live)
	if ev.Seq != 0 || string(ev.Data) != "hello" || ev.Gap != 0 {
		t.Fatalf("live event = %+v", ev)
	}

	ring.Write([]byte("world"))
	s.Flush()
	ev = recvEvent(t, live)
	if ev.Seq != 5 || string(ev.Data) != "world" {
		t.Fatalf("live event = %+v", ev)
	}

	replay := s.Subscribe(10)
	ev = recvEvent(t, replay)
	if ev.Seq != 0 || string(ev.Data) != "helloworld" || ev.Gap != 0 {
		t.Fatalf("replay event = %+v", ev)
	}

	ring.Write([]byte("!"))
	s.Flush()
	ev = recvEvent(t, replay)
	if ev.Seq != 10 || string(ev.Data) != "!" {
		t.Fatalf("post-replay event = %+v", ev)
	}
}

func TestGapOnOverflow(t *testing.T) {
	ring := ringbuf.New(4, "boot")
	s := New(ring, newFakeDevice(), Options{Buffer: 4})

	sub := s.Subscribe(0)
	ring.Write([]byte("0123456789")) // oldest=6 next=10
	s.Flush()

	ev := recvEvent(t, sub)
	if ev.Seq != 6 || string(ev.Data) != "6789" || ev.Gap != 6 {
		t.Fatalf("event = %+v", ev)
	}
}

func TestSlowSubscriberGap(t *testing.T) {
	ring := ringbuf.New(64, "boot")
	s := New(ring, newFakeDevice(), Options{Buffer: 1})
	sub := s.Subscribe(0)

	ring.Write([]byte("aa"))
	s.Flush() // queued
	ring.Write([]byte("bb"))
	s.Flush() // channel full: dropped
	ring.Write([]byte("cc"))
	s.Flush() // dropped

	ev := recvEvent(t, sub)
	if string(ev.Data) != "aa" || ev.Gap != 0 {
		t.Fatalf("first event = %+v", ev)
	}

	ring.Write([]byte("dd"))
	s.Flush()
	ev = recvEvent(t, sub)
	if ev.Seq != 6 || string(ev.Data) != "dd" || ev.Gap != 4 {
		t.Fatalf("gap event = %+v", ev)
	}
}

func TestWriteForwardsToDevice(t *testing.T) {
	dev := newFakeDevice()
	s := New(ringbuf.New(16, "boot"), dev, Options{})
	if err := s.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	if got := string(dev.Written()); got != "ls\r" {
		t.Fatalf("written = %q", got)
	}
}

func TestLogWriterReceivesRawBytes(t *testing.T) {
	ring := ringbuf.New(16, "boot")
	var log bytes.Buffer
	s := New(ring, newFakeDevice(), Options{LogWriter: &log})

	ring.Write([]byte("log bytes"))
	s.Flush()

	if log.String() != "log bytes" {
		t.Fatalf("log = %q", log.String())
	}
}

func TestUnsubscribeStopsEvents(t *testing.T) {
	ring := ringbuf.New(16, "boot")
	s := New(ring, newFakeDevice(), Options{})
	sub := s.Subscribe(0)
	s.Unsubscribe(sub)

	ring.Write([]byte("x"))
	s.Flush()

	select {
	case ev := <-sub.C:
		t.Fatalf("unexpected event: %+v", ev)
	default:
	}
}

func TestNoDuplicateOnRepeatedFlush(t *testing.T) {
	ring := ringbuf.New(16, "boot")
	s := New(ring, newFakeDevice(), Options{Buffer: 4})
	sub := s.Subscribe(0)

	ring.Write([]byte("abc"))
	s.Flush()
	s.Flush()

	if ev := recvEvent(t, sub); string(ev.Data) != "abc" {
		t.Fatalf("event = %+v", ev)
	}
	select {
	case ev := <-sub.C:
		t.Fatalf("duplicate event: %+v", ev)
	default:
	}
}
