// Package api implements the local JSON-over-socket control interface used by
// the raw console, AI agents and scripts: one JSON request line, one JSON response
// line.
package api

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
)

// BridgeStatus is reported to API clients.
type BridgeStatus struct {
	Enabled    bool   `json:"enabled"`
	State      string `json:"state"`
	PlatformID string `json:"platform_id,omitempty"`
	EndpointID string `json:"endpoint_id,omitempty"`
	Relay      string `json:"relay,omitempty"`
	Error      string `json:"error,omitempty"`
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
	ConfigureBridge(relay, platform, endpoint, token, caFile string, insecure bool) error
	ShareMode() string
	SetShareMode(mode string) error
}

// Server is the local socket server.
type Server struct {
	backend Backend
	name    string
	port    string
	network string
	address string
	socket  string
	baud    int
	log     *slog.Logger

	// token authenticates requests on the loopback TCP endpoint: file
	// permissions cannot protect a TCP port from other local processes.
	token        string
	requireToken bool
	// webURL and webToken describe the optional browser console. They are set
	// before Start so the discovery file records them in one write.
	webURL   string
	webToken string
	// id identifies this instance in the session file so Close only removes the
	// socket it created (inode checks are unreliable: tmpfs reuses inodes).
	id string

	mu     sync.Mutex
	ln     net.Listener
	closed bool
	once   sync.Once
}

// maxRequestLine bounds one JSON request line. Without it a local client that
// never sends a newline makes the server allocate until the deadline.
const maxRequestLine = 1 << 20

// MaxSendBytes bounds the command text accepted by send, send_wait,
// expect_send and expect_send_wait. The API appends CRLF before writing, so up
// to two more bytes reach the device. A serial write blocks other writers for
// as long as the UART needs to drain it, and a command is meant to be a line,
// not a bulk transfer.
const MaxSendBytes = 4096

// sendDataError validates the data field of a write command. It returns nil
// when the data may be written.
func sendDataError(data string) map[string]any {
	if data == "" {
		return errorResp("bad_request", "missing field: data")
	}
	if len(data) > MaxSendBytes {
		return errorResp("too_large", fmt.Sprintf(
			"send data is %d bytes, over the %d-byte limit (CRLF is appended automatically); split the payload into shorter sends",
			len(data), MaxSendBytes))
	}
	return nil
}

// New builds a server. The listener is only created by Start.
func New(backend Backend, name, port string, baud int, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	network := "unix"
	address := SocketPath(name)
	if runtime.GOOS == "windows" {
		// Older Windows releases lack AF_UNIX. Use loopback TCP guarded by a
		// per-session token stored in the 0600 discovery file.
		network = "tcp"
		address = "127.0.0.1:0"
	}
	return &Server{
		backend:      backend,
		name:         name,
		port:         port,
		network:      network,
		address:      address,
		socket:       address,
		baud:         baud,
		log:          logger,
		token:        newToken(),
		id:           newToken(),
		requireToken: network == "tcp",
	}
}

func newToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// SocketPath returns the path clients connect to.
func (s *Server) SocketPath() string { return s.socket }

// SetWeb records the browser console address in the discovery file. It must be
// called before Start: the file is written once, so there is no rewrite race
// with readers.
func (s *Server) SetWeb(url, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return errors.New("api: SetWeb must be called before Start")
	}
	s.webURL = url
	s.webToken = token
	return nil
}

// Start listens on the Unix socket and writes the discovery file.
func (s *Server) Start() error {
	if s.network == "unix" {
		_ = os.Remove(s.address)
	}
	ln, err := net.Listen(s.network, s.address)
	if err != nil {
		return fmt.Errorf("api: listen %s: %w", s.address, err)
	}
	if s.network == "unix" {
		// The socket is the only thing guarding a serial console that may be a
		// root shell: never leave it group/world accessible.
		if err := os.Chmod(s.address, 0o600); err != nil {
			_ = ln.Close()
			_ = os.Remove(s.address)
			return fmt.Errorf("api: secure socket %s: %w", s.address, err)
		}
		if ul, ok := ln.(*net.UnixListener); ok {
			// Go unlinks the socket path on Close by default, which would delete
			// the socket of a newer session that took this name over. Close
			// removes it only when the session file still names this instance.
			ul.SetUnlinkOnClose(false)
		}
	}
	s.mu.Lock()
	s.ln = ln
	if s.network == "tcp" {
		s.socket = "tcp://" + ln.Addr().String()
	} else {
		s.socket = s.address
	}
	socket := s.socket
	webURL, webToken := s.webURL, s.webToken
	s.mu.Unlock()

	info := SessionInfo{
		Port:     s.port,
		Baudrate: s.baud,
		Socket:   socket,
		PID:      os.Getpid(),
		ID:       s.id,
		Web:      webURL,
		WebToken: webToken,
	}
	if s.requireToken {
		info.Token = s.token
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
		// A newer session with the same name takes both files over; only the
		// owner may remove them.
		if s.ownsSession() {
			if s.network == "unix" {
				_ = os.Remove(s.address)
			}
			RemoveSession(s.name, os.Getpid())
		}
	})
}

// ownsSession reports whether the session file still describes this instance.
// A newer session with the same name takes the path over; removing it on exit
// would silently break that session's control API.
func (s *Server) ownsSession() bool {
	info, ok := LoadSession(s.name)
	return ok && info.ID == s.id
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
	Cmd        string  `json:"cmd"`
	Data       string  `json:"data"`
	Prompt     string  `json:"prompt"`
	Expect     string  `json:"expect"`
	Timeout    float64 `json:"timeout"`
	Action     string  `json:"action"`
	Mode       string  `json:"mode"`
	Relay      string  `json:"relay"`
	PlatformID string  `json:"platform_id"`
	EndpointID string  `json:"endpoint_id"`
	Token      string  `json:"token"`
	CAFile     string  `json:"ca_file"`
	Insecure   bool    `json:"insecure"`
	Auth       string  `json:"auth"`
}

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	// The read deadline only covers receiving the request. Waiting for a prompt
	// can take much longer than that, so the response write gets its own
	// deadline below; otherwise a long send_wait would lose its answer.
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))

	r := bufio.NewReaderSize(io.LimitReader(c, maxRequestLine+1), 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	if len(line) > maxRequestLine {
		writeResp(c, errorResp("bad_request", "request too large"))
		return
	}
	var req request
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		writeResp(c, errorResp("bad_request", "invalid JSON: "+err.Error()))
		return
	}
	if s.requireToken && !s.authorised(req.Auth) {
		s.log.Warn("api request rejected", "remote", c.RemoteAddr().String(), "reason", "bad token")
		writeResp(c, errorResp("unauthorized", "missing or invalid API token"))
		return
	}
	resp := s.dispatch(req)
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	writeResp(c, resp)
}

// authorised compares the request token in constant time.
func (s *Server) authorised(got string) bool {
	if s.token == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *Server) dispatch(req request) map[string]any {
	cmd := req.Cmd
	if cmd == "" {
		cmd = "send"
	}
	switch cmd {
	case "send":
		if resp := sendDataError(req.Data); resp != nil {
			return resp
		}
		if err := s.backend.Write(appendCRLF(req.Data)); err != nil {
			return errorResp("write_error", err.Error())
		}
		return ok()

	case "send_wait":
		if resp := sendDataError(req.Data); resp != nil {
			return resp
		}
		return s.sendWait(req)

	case "expect_send", "expect_send_wait":
		if resp := sendDataError(req.Data); resp != nil {
			return resp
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
	out, matched := waitFor(sub, prompt, timeout, 1<<20, req.Data)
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

	if _, matched := waitFor(sub, req.Expect, timeout, 1<<20, ""); !matched {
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
	out, matched := waitFor(sub2, prompt, timeout, 1<<20, req.Data)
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
		if req.Relay != "" || req.PlatformID != "" || req.EndpointID != "" || req.Token != "" || req.CAFile != "" {
			if err := s.backend.ConfigureBridge(req.Relay, req.PlatformID, req.EndpointID, req.Token, req.CAFile, req.Insecure); err != nil {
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

// waitFor collects RX until needle appears.
//
// When cmd is not empty, the command echo is located first and the needle is
// only searched after it: a prompt that also occurs inside the echoed command
// line (for example `echo __DONE__` with prompt `__DONE__`) must not complete
// the wait. While the echo has not arrived, the needle must additionally end its
// line, so a prefixed prompt such as "~ # " still matches.
func waitFor(sub *session.Subscriber, needle string, timeout time.Duration, maxBytes int, cmd string) (string, bool) {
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
			if needle == "" {
				continue
			}
			text := buf.String()
			start, echoFound := echoEnd(text, cmd)
			if findPrompt(text[start:], needle, !echoFound) >= 0 {
				return text, true
			}
		}
	}
}

// echoEnd returns the offset just after the echoed command line, if it has been
// received. The last non-empty line of a multi-line command is used, and a
// suffix of at least 32 bytes is accepted when a long line was redrawn.
func echoEnd(text, cmd string) (int, bool) {
	cmd = strings.ReplaceAll(cmd, "\r", "")
	if strings.TrimSpace(cmd) == "" {
		return 0, false
	}
	lines := strings.Split(cmd, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			cmd = lines[i]
			break
		}
	}
	if pos := strings.LastIndex(text, cmd); pos >= 0 {
		return pos + len(cmd), true
	}
	const minSuffix = 32
	if len(cmd) < minSuffix {
		return 0, false
	}
	for start := 1; start <= len(cmd)-minSuffix; start++ {
		suffix := cmd[start:]
		if pos := strings.LastIndex(text, suffix); pos >= 0 {
			return pos + len(suffix), true
		}
	}
	return 0, false
}

// findPrompt returns the index of needle in text, or -1. With requireLineEnd
// the match must be followed only by whitespace up to the end of its line.
func findPrompt(text, needle string, requireLineEnd bool) int {
	variants := []string{needle}
	if stripped := strings.TrimRight(needle, " \t"); stripped != "" && stripped != needle {
		variants = append(variants, stripped)
	}
	best := -1
	for _, v := range variants {
		start := 0
		for {
			pos := strings.Index(text[start:], v)
			if pos < 0 {
				break
			}
			pos += start
			if requireLineEnd {
				rest := text[pos+len(v):]
				if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
					rest = rest[:nl]
				}
				if strings.TrimSpace(rest) != "" {
					start = pos + 1
					continue
				}
			}
			if best < 0 || pos < best {
				best = pos
			}
			break
		}
	}
	return best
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
