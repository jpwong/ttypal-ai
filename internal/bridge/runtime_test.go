package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/config"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/pump"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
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

type captureSender struct {
	mu     sync.Mutex
	frames []protocol.Frame
	err    error
}

func (s *captureSender) Send(f protocol.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.frames = append(s.frames, f)
	return nil
}

func (s *captureSender) Frames() []protocol.Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.Frame(nil), s.frames...)
}

func testConfig() config.Config {
	cfg := config.Default()
	cfg.Platform = config.Platform{ID: "tester-01"}
	cfg.Endpoint = config.Endpoint{ID: "sv15"}
	cfg.Relay = config.Relay{
		URL:   "tls://relay.example:7443",
		Token: "token",
	}
	cfg.Buffer.MaxDataBytes = 16
	return cfg
}

func newRuntime(t *testing.T, cfg config.Config, ring *ringbuf.Ring, dev Device) *Runtime {
	t.Helper()
	dial := func(context.Context) (net.Conn, error) {
		return nil, errors.New("dial not used in unit tests")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, ring, dev, dial, "boot-1", "test", logger)
}

func ackFrame(t *testing.T, rt *Runtime, s link.Sender) {
	t.Helper()
	f := protocol.Frame{Type: protocol.HelloAck, Payload: []byte(`{}`)}
	if err := rt.OnHelloAck(f, s); err != nil {
		t.Fatal(err)
	}
}

func decodeData(t *testing.T, f protocol.Frame) (uint64, string, bool) {
	t.Helper()
	if f.Type != protocol.Data {
		t.Fatalf("frame type = %s, want DATA", f.Type)
	}
	seq, data, err := protocol.ParseDataPayload(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return seq, string(data), f.IsReplay()
}

func TestHelloAndHeartbeat(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	ring.Write([]byte("abc"))
	dev := newFakeDevice()
	rt := newRuntime(t, testConfig(), ring, dev)

	helloAny, err := rt.Hello()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(helloAny)
	var hello map[string]any
	if err := json.Unmarshal(raw, &hello); err != nil {
		t.Fatal(err)
	}
	if hello["platform_id"] != "tester-01" || hello["endpoint_id"] != "sv15" || hello["boot_id"] != "boot-1" {
		t.Fatalf("hello = %v", hello)
	}
	serial := hello["serial"].(map[string]any)
	if serial["port"] != "COM5" || serial["baud"].(float64) != 1500000 {
		t.Fatalf("serial = %v", serial)
	}
	buffer := hello["buffer"].(map[string]any)
	if buffer["newest_seq"].(float64) != 3 {
		t.Fatalf("buffer = %v", buffer)
	}

	hbAny, _ := rt.Heartbeat()
	raw, _ = json.Marshal(hbAny)
	var hb map[string]any
	_ = json.Unmarshal(raw, &hb)
	if hb["rx_seq"].(float64) != 3 || hb["consumers"].(float64) != 0 {
		t.Fatalf("heartbeat = %v", hb)
	}
}

func TestReplayLastN(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	ring.Write([]byte("0123456789"))
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	req := protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"last_n":4}`)}
	if err := rt.OnFrame(req, s); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 1 {
		t.Fatalf("frames = %d, want 1", len(frames))
	}
	seq, data, replay := decodeData(t, frames[0])
	if seq != 6 || data != "6789" || !replay {
		t.Fatalf("data seq=%d %q replay=%v", seq, data, replay)
	}
}

func TestReplayGapBeforeOldest(t *testing.T) {
	ring := ringbuf.New(8, "boot-1")
	ring.Write([]byte("0123456789AB")) // oldest=4 next=12
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	req := protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"from_seq":0}`)}
	if err := rt.OnFrame(req, s); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 2 || frames[0].Type != protocol.Gap {
		t.Fatalf("frames = %+v", frames)
	}
	var gap struct {
		OldestSeq uint64 `json:"oldest_seq"`
		LostBytes uint64 `json:"lost_bytes"`
	}
	if err := frames[0].DecodeJSON(&gap); err != nil {
		t.Fatal(err)
	}
	if gap.OldestSeq != 4 || gap.LostBytes != 4 {
		t.Fatalf("gap = %+v", gap)
	}
	seq, data, replay := decodeData(t, frames[1])
	if seq != 4 || data != "456789AB" || !replay {
		t.Fatalf("data seq=%d %q replay=%v", seq, data, replay)
	}
}

func TestLiveStreamAfterReplay(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	ring.Write([]byte("hello"))
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s) // nextSend = 5

	ring.Write([]byte(" world"))
	rt.streaming.Store(true)
	if err := rt.flushLive(); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 1 {
		t.Fatalf("frames = %d", len(frames))
	}
	seq, data, replay := decodeData(t, frames[0])
	if seq != 5 || data != " world" || replay {
		t.Fatalf("live seq=%d %q replay=%v", seq, data, replay)
	}
}

func TestLiveStreamGapOnOverflow(t *testing.T) {
	ring := ringbuf.New(4, "boot-1")
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s) // nextSend = 0

	ring.Write([]byte("0123456789")) // oldest=6 next=10
	rt.streaming.Store(true)
	if err := rt.flushLive(); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 2 || frames[0].Type != protocol.Gap {
		t.Fatalf("frames = %+v", frames)
	}
	seq, data, _ := decodeData(t, frames[1])
	if seq != 6 || data != "6789" {
		t.Fatalf("data seq=%d %q", seq, data)
	}
}

func TestReplayChunking(t *testing.T) {
	cfg := testConfig()
	cfg.Buffer.MaxDataBytes = 4
	ring := ringbuf.New(64, "boot-1")
	ring.Write([]byte("0123456789"))
	rt := newRuntime(t, cfg, ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	req := protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"last_n":10}`)}
	if err := rt.OnFrame(req, s); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 3 {
		t.Fatalf("frames = %d, want 3", len(frames))
	}
	want := []struct {
		seq  uint64
		data string
	}{{0, "0123"}, {4, "4567"}, {8, "89"}}
	for i, w := range want {
		seq, data, _ := decodeData(t, frames[i])
		if seq != w.seq || data != w.data {
			t.Fatalf("frame %d = seq=%d %q", i, seq, data)
		}
	}
}

func TestTXWritesSerialAndAcks(t *testing.T) {
	dev := newFakeDevice()
	rt := newRuntime(t, testConfig(), ringbuf.New(16, "boot-1"), dev)
	s := &captureSender{}
	ackFrame(t, rt, s)

	if err := rt.OnFrame(protocol.Frame{Type: protocol.Tx, Payload: []byte("ls\r")}, s); err != nil {
		t.Fatal(err)
	}
	if got := string(dev.Written()); got != "ls\r" {
		t.Fatalf("written = %q", got)
	}
	frames := s.Frames()
	if len(frames) != 1 || frames[0].Type != protocol.TxAck {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestSerialStatusForwardedAndTracked(t *testing.T) {
	rt := newRuntime(t, testConfig(), ringbuf.New(16, "boot-1"), newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	rt.OnSerialStatus(pump.Status{SerialOK: false, Port: "COM5", Error: "gone", At: 1})
	frames := s.Frames()
	if len(frames) != 1 || frames[0].Type != protocol.Status {
		t.Fatalf("frames = %+v", frames)
	}

	hbAny, _ := rt.Heartbeat()
	raw, _ := json.Marshal(hbAny)
	var hb map[string]any
	_ = json.Unmarshal(raw, &hb)
	if hb["serial_ok"].(bool) {
		t.Fatal("serial_ok should be false after STATUS")
	}
}

func TestDisconnectDropsSender(t *testing.T) {
	rt := newRuntime(t, testConfig(), ringbuf.New(16, "boot-1"), newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)
	rt.OnDisconnect(errors.New("EOF"))

	rt.OnSerialStatus(pump.Status{SerialOK: false, Port: "COM5", Error: "gone"})
	if frames := s.Frames(); len(frames) != 0 {
		t.Fatalf("frames after disconnect = %+v", frames)
	}
}

func TestNewBootID(t *testing.T) {
	a, b := NewBootID(), NewBootID()
	if a == "" || a == b {
		t.Fatalf("boot ids: %q %q", a, b)
	}
}

func TestReplayReplansAfterRingAdvanced(t *testing.T) {
	ring := ringbuf.New(8, "boot-1")
	ring.Write([]byte("0123456789AB")) // oldest=4 next=12
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	// Hold the send lock so the ring can advance between the request arriving
	// and the replay being planned. A plan taken before the lock would fall out
	// of the buffer and (previously) killed the whole relay session.
	rt.sendMu.Lock()
	done := make(chan error, 1)
	go func() {
		req := protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"from_seq":0}`)}
		done <- rt.OnFrame(req, s)
	}()
	time.Sleep(20 * time.Millisecond)
	ring.Write([]byte("CD")) // oldest=6 next=14
	rt.sendMu.Unlock()

	if err := <-done; err != nil {
		t.Fatalf("replay failed after the ring advanced: %v", err)
	}
	frames := s.Frames()
	if len(frames) != 2 || frames[0].Type != protocol.Gap {
		t.Fatalf("frames = %+v", frames)
	}
	var gap struct {
		LostBytes uint64 `json:"lost_bytes"`
	}
	if err := frames[0].DecodeJSON(&gap); err != nil {
		t.Fatal(err)
	}
	if gap.LostBytes != 6 {
		t.Fatalf("lost_bytes = %d, want 6", gap.LostBytes)
	}
	seq, data, replay := decodeData(t, frames[1])
	if seq != 6 || data != "6789ABCD" || !replay {
		t.Fatalf("data seq=%d %q replay=%v", seq, data, replay)
	}
}

func TestReplaySkipsWindowAlreadyStreamedLive(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	ring.Write([]byte("0123456789"))
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	ring.Write([]byte("abcdefghij")) // [10,20)
	if err := rt.OnFrame(protocol.Frame{Type: protocol.StreamStart}, s); err != nil {
		t.Fatal(err)
	}
	if err := rt.flushLive(); err != nil {
		t.Fatal(err)
	}
	live := s.Frames()
	if len(live) != 1 {
		t.Fatalf("live frames = %d, want 1", len(live))
	}
	if seq, data, _ := decodeData(t, live[0]); seq != 10 || data != "abcdefghij" {
		t.Fatalf("live data seq=%d %q", seq, data)
	}

	// A replay covering only what live already sent must produce nothing.
	if err := rt.OnFrame(protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"from_seq":0}`)}, s); err != nil {
		t.Fatal(err)
	}
	if got := len(s.Frames()); got != 1 {
		t.Fatalf("frames = %d, want 1 (no duplicate of the live window)", got)
	}

	// A replay overlapping the live window must start after it.
	ring.Write([]byte("KLMNO")) // [20,25)
	if err := rt.OnFrame(protocol.Frame{Type: protocol.ReplayReq, Payload: []byte(`{"from_seq":0}`)}, s); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 3 {
		t.Fatalf("frames = %+v", frames)
	}
	if frames[1].Type != protocol.Gap {
		t.Fatalf("expected a GAP for the already-streamed part, got %s", frames[1].Type)
	}
	if seq, data, replay := decodeData(t, frames[2]); seq != 20 || data != "KLMNO" || !replay {
		t.Fatalf("replay seq=%d %q replay=%v", seq, data, replay)
	}
	if rt.nextSend < 25 {
		t.Fatalf("nextSend regressed to %d", rt.nextSend)
	}
}

func TestMalformedReplayReqIsReportedNotFatal(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	rt := newRuntime(t, testConfig(), ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)

	if err := rt.OnFrame(protocol.Frame{Type: protocol.ReplayReq, Payload: []byte("not json")}, s); err != nil {
		t.Fatalf("malformed REPLAY_REQ must not end the session: %v", err)
	}
	frames := s.Frames()
	if len(frames) != 1 || frames[0].Type != protocol.Error {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestWriteFailureAndTimeoutAreReported(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	dev := &blockingDevice{release: make(chan struct{}), fail: errors.New("device removed")}
	rt := newRuntime(t, testConfig(), ring, dev)
	s := &captureSender{}
	ackFrame(t, rt, s)

	// A hanging serial write must not block the caller: it answers with an
	// ERROR once the timeout elapses.
	rt.txTimeout = 50 * time.Millisecond
	start := time.Now()
	if err := rt.OnFrame(protocol.Frame{Type: protocol.Tx, Payload: []byte("ls\r")}, s); err != nil {
		t.Fatalf("write timeout must not end the session: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("TX blocked the caller for %v", elapsed)
	}
	frames := s.Frames()
	if len(frames) != 2 || frames[0].Type != protocol.Status || frames[1].Type != protocol.Error {
		t.Fatalf("frames = %+v, want STATUS then ERROR", frames)
	}
	if rt.serialOK.Load() {
		t.Fatal("serial_ok must be false after a write timeout")
	}

	// A failing write reports an ERROR as well.
	close(dev.release)
	dev.setFail(errors.New("device removed"))
	s2 := &captureSender{}
	if err := rt.OnFrame(protocol.Frame{Type: protocol.Tx, Payload: []byte("ls\r")}, s2); err != nil {
		t.Fatalf("write failure must not end the session: %v", err)
	}
	frames = s2.Frames()
	if len(frames) == 0 || frames[len(frames)-1].Type != protocol.Error {
		t.Fatalf("frames = %+v, want a trailing ERROR", frames)
	}
}

func TestReadOnlyShareRejectsTX(t *testing.T) {
	ring := ringbuf.New(64, "boot-1")
	dev := newFakeDevice()
	rt := newRuntime(t, testConfig(), ring, dev)
	s := &captureSender{}
	ackFrame(t, rt, s)
	rt.SetShareReadOnly(true)

	if err := rt.OnFrame(protocol.Frame{Type: protocol.Tx, Payload: []byte("reboot\r")}, s); err != nil {
		t.Fatal(err)
	}
	frames := s.Frames()
	if len(frames) != 1 || frames[0].Type != protocol.Error {
		t.Fatalf("frames = %+v, want one ERROR", frames)
	}
	if len(dev.Written()) != 0 {
		t.Fatalf("read-only share wrote %q to the device", dev.Written())
	}
}

func TestFlushLiveKicksWhenBacklogRemains(t *testing.T) {
	cfg := testConfig()
	cfg.Buffer.MaxDataBytes = 8
	ring := ringbuf.New(4096, "boot-1")
	ring.Write(make([]byte, 64*8+8)) // one chunk more than a single flush pass
	rt := newRuntime(t, cfg, ring, newFakeDevice())
	s := &captureSender{}
	ackFrame(t, rt, s)
	rt.nextSend = 0
	if err := rt.OnFrame(protocol.Frame{Type: protocol.StreamStart}, s); err != nil {
		t.Fatal(err)
	}
	if err := rt.flushLive(); err != nil {
		t.Fatal(err)
	}
	if st := ring.Stats(); rt.nextSend >= st.NextSeq {
		t.Fatalf("expected a remaining backlog: nextSend=%d next=%d", rt.nextSend, st.NextSeq)
	}
	if len(rt.wake) == 0 {
		t.Fatal("flushLive must re-kick itself when a backlog remains")
	}
}

type blockingDevice struct {
	mu      sync.Mutex
	release chan struct{}
	fail    error
}

func (d *blockingDevice) Write(p []byte) error {
	if d.release != nil {
		<-d.release
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.fail
}

func (d *blockingDevice) setFail(err error) {
	d.mu.Lock()
	d.fail = err
	d.mu.Unlock()
}

func (d *blockingDevice) PortName() string         { return "COM5" }
func (d *blockingDevice) Updates() <-chan struct{} { return nil }
