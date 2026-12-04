// Package api implements the local JSON-over-socket control interface used by
// the TUI, AI agents and scripts. It is wire-compatible with the existing
// Python TtypalClient (one JSON request line, one JSON response line).
package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/go/internal/session"
)

// BridgeStatus is reported to API clients.
type BridgeStatus struct {
	Enabled  bool   `json:"enabled"`
	State    string `json:"state"`
	DeviceID string `json:"device_id,omitempty"`
	Relay    string `json:"relay,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Backend is the session/control surface the API exposes.
type Backend interface {
	Write([]byte) error
	Stats() ringbuf.Stats
	PortName() string
	LogPath() string
	SubscribeFrom(uint64) *session.Subscriber
	Unsubscribe(*session.Subscriber)
	BridgeStatus() BridgeStatus
	SetBridge(enabled bool) error
	ConfigureBridge(relay, device, token, caFile string, insecure bool) error
	ShareMode() string
	SetShareMode(mode string) error
}

// Server is the local socket server.
type Server struct {
	backend Backend
	name    string
	profile string
	port    string
	network string
	address string
	socket  string
	baud    int
	log     *slog.Logger

	mu     sync.Mutex
	ln     net.Listener
	closed bool
	once   sync.Once
}

// New builds a server. The listener is only created by Start.
func New(backend Backend, name, profile string, port string, baud int, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	if profile == "" {
		profile = name
	}
	network := "unix"
	address := SocketPath(name)
	if runtime.GOOS == "windows" {
		// Python on Windows does not expose AF_UNIX, so use loopback TCP.
		network = "tcp"
		address = "127.0.0.1:0"
	}
	return &Server{
		backend: backend,
		name:    name,
		profile: profile,
		port:    port,
		network: network,
		address: address,
		socket:  address,
		baud:    baud,
		log:     logger,
	}
}

// SocketPath returns the path clients connect to.
func (s *Server) SocketPath() string { return s.socket }

// Start listens on the Unix socket and writes the discovery file.
func (s *Server) Start() error {
	if s.network == "unix" {
		_ = os.Remove(s.address)
	}
	ln, err := net.Listen(s.network, s.address)
	if err != nil {
		return fmt.Errorf("api: listen %s: %w", s.address, err)
	}
	s.mu.Lock()
	s.ln = ln
	if s.network == "tcp" {
		s.socket = "tcp://" + ln.Addr().String()
	} else {
		s.socket = s.address
	}
	socket := s.socket
	s.mu.Unlock()

	info := SessionInfo{
		Profile:  s.profile,
		Port:     s.port,
		Baudrate: s.baud,
		Socket:   socket,
		PID:      os.Getpid(),
	}
	if info.Port == "" {
		info.Port = s.backend.PortName()
	}
	if err := WriteSession(s.name, info); err != nil {
		_ = ln.Close()
		if s.network == "unix" {
			_ = os.Remove(s.address)
		}
		return fmt.Errorf("api: write session file: %w", err)
	}

	s.log.Info("api listening", "socket", socket)
	go s.accept()
	return nil
}

// Close stops the listener and removes the socket and session file.
func (s *Server) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		ln := s.ln
		s.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		if s.network == "unix" {
			_ = os.Remove(s.address)
		}
		RemoveSession(s.name, os.Getpid())
	})
}

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

type request struct {
	Cmd      string  `json:"cmd"`
	Data     string  `json:"data"`
	Prompt   string  `json:"prompt"`
	Expect   string  `json:"expect"`
	Timeout  float64 `json:"timeout"`
	Action   string  `json:"action"`
	Mode     string  `json:"mode"`
	Relay    string  `json:"relay"`
	DeviceID string  `json:"device_id"`
	Token    string  `json:"token"`
	CAFile   string  `json:"ca_file"`
	Insecure bool    `json:"insecure"`
}

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))

	r := bufio.NewReaderSize(c, 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req request
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		writeResp(c, errorResp("bad_request", "invalid JSON: "+err.Error()))
		return
	}
	writeResp(c, s.dispatch(req))
}

func (s *Server) dispatch(req request) map[string]any {
	cmd := req.Cmd
	if cmd == "" {
		cmd = "send"
	}
	switch cmd {
	case "send":
		if req.Data == "" {
			return errorResp("bad_request", "missing field: data")
		}
		if err := s.backend.Write(appendCRLF(req.Data)); err != nil {
			return errorResp("write_error", err.Error())
		}
		return ok()

	case "send_wait":
		if req.Data == "" {
			return errorResp("bad_request", "missing field: data")
		}
		return s.sendWait(req)

	case "expect_send", "expect_send_wait":
		if req.Data == "" {
			return errorResp("bad_request", "missing field: data")
		}
		if req.Expect == "" {
			return errorResp("bad_request", "missing field: expect")
		}
		return s.expectSend(req, cmd == "expect_send_wait")

	case "probe":
		return s.probe(req)

	case "status":
		return s.status()

	case "bridge":
		return s.bridge(req)

	case "share":
		return s.share(req)

	case "log":
		return map[string]any{"status": "ok", "path": s.backend.LogPath()}

	default:
		return errorResp("unknown_command", "unknown cmd: "+cmd)
	}
}

func (s *Server) sendWait(req request) map[string]any {
	timeout := timeoutOrDefault(req.Timeout, 10*time.Second)
	prompt := req.Prompt
	if prompt == "" {
		prompt = "# "
	}
	mark := s.backend.Stats().NextSeq
	sub := s.backend.SubscribeFrom(mark)
	defer s.backend.Unsubscribe(sub)

	if err := s.backend.Write(appendCRLF(req.Data)); err != nil {
		return errorResp("write_error", err.Error())
	}
	out, matched := waitFor(sub, prompt, timeout, 1<<20)
	if !matched {
		return map[string]any{
			"status":  "error",
			"code":    "wait_timeout",
			"message": fmt.Sprintf("等待 prompt '%s' 超时", prompt),
			"output":  out,
		}
	}
	return map[string]any{"status": "ok", "output": out}
}

func (s *Server) expectSend(req request, alsoWait bool) map[string]any {
	timeout := timeoutOrDefault(req.Timeout, 10*time.Second)

	mark := s.backend.Stats().NextSeq
	sub := s.backend.SubscribeFrom(mark)
	defer s.backend.Unsubscribe(sub)

	if _, matched := waitFor(sub, req.Expect, timeout, 1<<20); !matched {
		return map[string]any{
			"status":  "error",
			"code":    "wait_timeout",
			"message": fmt.Sprintf("等待 '%s' 超时", req.Expect),
		}
	}
	if !alsoWait {
		if err := s.backend.Write(appendCRLF(req.Data)); err != nil {
			return errorResp("write_error", err.Error())
		}
		return ok()
	}

	prompt := req.Prompt
	if prompt == "" {
		prompt = "# "
	}
	mark = s.backend.Stats().NextSeq
	sub2 := s.backend.SubscribeFrom(mark)
	defer s.backend.Unsubscribe(sub2)
	if err := s.backend.Write(appendCRLF(req.Data)); err != nil {
		return errorResp("write_error", err.Error())
	}
	out, matched := waitFor(sub2, prompt, timeout, 1<<20)
	if !matched {
		return map[string]any{
			"status":  "error",
			"code":    "wait_timeout",
			"message": fmt.Sprintf("等待 prompt '%s' 超时", prompt),
			"output":  out,
		}
	}
	return map[string]any{"status": "ok", "output": out}
}

func (s *Server) probe(req request) map[string]any {
	timeout := timeoutOrDefault(req.Timeout, 2*time.Second)
	mark := s.backend.Stats().NextSeq
	sub := s.backend.SubscribeFrom(mark)
	defer s.backend.Unsubscribe(sub)

	if err := s.backend.Write([]byte("\r\n")); err != nil {
		return errorResp("write_error", err.Error())
	}
	out := collectFor(sub, timeout, 1<<20)
	return map[string]any{"status": "ok", "output": cleanOutput(out)}
}

func (s *Server) status() map[string]any {
	st := s.backend.Stats()
	return map[string]any{
		"status": "ok",
		"data": map[string]any{
			"session":    s.name,
			"socket":     s.socket,
			"port":       s.backend.PortName(),
			"baud":       s.baud,
			"rx_seq":     st.NextSeq,
			"oldest_seq": st.OldestSeq,
			"newest_seq": st.NextSeq,
			"lost_bytes": st.LostBytes,
			"bridge":     s.backend.BridgeStatus(),
			"share":      s.backend.ShareMode(),
			"log":        s.backend.LogPath(),
		},
	}
}

func (s *Server) bridge(req request) map[string]any {
	switch req.Action {
	case "", "status":
		return map[string]any{"status": "ok", "bridge": s.backend.BridgeStatus()}
	case "on":
		if req.Relay != "" || req.DeviceID != "" || req.Token != "" || req.CAFile != "" {
			if err := s.backend.ConfigureBridge(req.Relay, req.DeviceID, req.Token, req.CAFile, req.Insecure); err != nil {
				return errorResp("bridge_error", err.Error())
			}
		}
		if err := s.backend.SetBridge(true); err != nil {
			return errorResp("bridge_error", err.Error())
		}
		return map[string]any{"status": "ok", "bridge": s.backend.BridgeStatus()}
	case "off":
		if err := s.backend.SetBridge(false); err != nil {
			return errorResp("bridge_error", err.Error())
		}
		return map[string]any{"status": "ok", "bridge": s.backend.BridgeStatus()}
	default:
		return errorResp("bad_request", "action must be on, off or status")
	}
}

func (s *Server) share(req request) map[string]any {
	if req.Mode == "" {
		return map[string]any{"status": "ok", "share": s.backend.ShareMode()}
	}
	if err := s.backend.SetShareMode(req.Mode); err != nil {
		return errorResp("bad_request", err.Error())
	}
	return map[string]any{"status": "ok", "share": s.backend.ShareMode()}
}

func waitFor(sub *session.Subscriber, needle string, timeout time.Duration, maxBytes int) (string, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var buf bytes.Buffer
	for {
		select {
		case <-timer.C:
			return buf.String(), false
		case <-sub.Done():
			return buf.String(), false
		case ev := <-sub.C:
			buf.Write(ev.Data)
			if buf.Len() > maxBytes {
				b := buf.Bytes()
				trimmed := append([]byte(nil), b[len(b)-maxBytes:]...)
				buf.Reset()
				buf.Write(trimmed)
			}
			if needle != "" && strings.Contains(buf.String(), needle) {
				return buf.String(), true
			}
		}
	}
}

func collectFor(sub *session.Subscriber, timeout time.Duration, maxBytes int) string {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var buf bytes.Buffer
	for {
		select {
		case <-timer.C:
			return buf.String()
		case <-sub.Done():
			return buf.String()
		case ev := <-sub.C:
			buf.Write(ev.Data)
			if buf.Len() > maxBytes {
				b := buf.Bytes()
				trimmed := append([]byte(nil), b[len(b)-maxBytes:]...)
				buf.Reset()
				buf.Write(trimmed)
			}
		}
	}
}

func appendCRLF(s string) []byte {
	if !strings.HasSuffix(s, "\n") {
		s += "\r\n"
	}
	return []byte(s)
}

func cleanOutput(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	return strings.TrimSpace(s)
}

func timeoutOrDefault(seconds float64, def time.Duration) time.Duration {
	if seconds <= 0 {
		return def
	}
	if seconds > 3600 {
		seconds = 3600
	}
	return time.Duration(seconds * float64(time.Second))
}

func ok() map[string]any { return map[string]any{"status": "ok"} }

func errorResp(code, message string) map[string]any {
	return map[string]any{"status": "error", "code": code, "message": message}
}

func writeResp(c net.Conn, resp map[string]any) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = c.Write(data)
}
