package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"time"
)

// Client talks to a local ttypal API endpoint (unix path or tcp://host:port).
type Client struct {
	endpoint string
	token    string
	timeout  time.Duration
}

// NewClient builds a one-shot request client.
func NewClient(endpoint string, timeout time.Duration) *Client {
	return NewClientWithToken(endpoint, "", timeout)
}

// NewClientWithToken builds a client that authenticates with token. The loopback
// TCP endpoint requires it; UNIX sockets do not.
func NewClientWithToken(endpoint, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{endpoint: endpoint, token: token, timeout: timeout}
}

// Endpoint returns the resolved endpoint.
func (c *Client) Endpoint() string { return c.endpoint }

// Request sends one JSON request and returns the response.
func (c *Client) Request(req map[string]any) (map[string]any, error) {
	conn, err := dialEndpoint(c.endpoint, c.timeout)
	if err != nil {
		return nil, fmt.Errorf("api: connect %s: %w", c.endpoint, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(c.timeout))

	if c.token != "" {
		req = cloneWithToken(req, c.token)
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if _, err := conn.Write(data); err != nil {
		return nil, fmt.Errorf("api: write: %w", err)
	}

	r := bufio.NewReaderSize(conn, 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, fmt.Errorf("api: read: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("api: decode response: %w", err)
	}
	return resp, nil
}

func cloneWithToken(req map[string]any, token string) map[string]any {
	out := make(map[string]any, len(req)+1)
	for k, v := range req {
		out[k] = v
	}
	// "auth" rather than "token": the latter is the bridge device token.
	out["auth"] = token
	return out
}

func dialEndpoint(endpoint string, timeout time.Duration) (net.Conn, error) {
	if strings.HasPrefix(endpoint, "tcp://") {
		return net.DialTimeout("tcp", strings.TrimPrefix(endpoint, "tcp://"), timeout)
	}
	return net.DialTimeout("unix", endpoint, timeout)
}

// Lookup resolves a session endpoint by name or board profile. With neither,
// exactly one live session file must exist.
func Lookup(session, profile string) (string, error) {
	info, err := LookupInfo(session, profile)
	if err != nil {
		return "", err
	}
	return info.Socket, nil
}

// LookupInfo is Lookup but returns the whole session record, including the
// token needed by the loopback TCP endpoint.
func LookupInfo(session, profile string) (SessionInfo, error) {
	_, info, err := Locate(session, profile)
	return info, err
}

// Locate resolves a session by name or board profile and returns both the
// resolved name and its record. With neither argument, exactly one live session
// file must exist.
func Locate(session, profile string) (string, SessionInfo, error) {
	if session != "" {
		info, ok := LoadSession(session)
		if !ok {
			return "", SessionInfo{}, fmt.Errorf("session %q not found", session)
		}
		return session, info, nil
	}

	entries, err := os.ReadDir(Dir())
	if err != nil {
		return "", SessionInfo{}, fmt.Errorf("api: read %s: %w", Dir(), err)
	}
	type match struct {
		name string
		info SessionInfo
	}
	var matches []match
	for _, e := range entries {
		name := strings.TrimPrefix(e.Name(), "ttypal-")
		if name == e.Name() || !strings.HasSuffix(name, ".session") {
			continue
		}
		name = strings.TrimSuffix(name, ".session")
		info, ok := LoadSession(name)
		if !ok {
			continue
		}
		if profile != "" && info.Profile != profile {
			continue
		}
		matches = append(matches, match{name: name, info: info})
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].name < matches[j].name })
	switch len(matches) {
	case 0:
		if profile != "" {
			return "", SessionInfo{}, fmt.Errorf("no session for profile %q", profile)
		}
		return "", SessionInfo{}, fmt.Errorf("no active ttypal session")
	case 1:
		return matches[0].name, matches[0].info, nil
	default:
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.name)
		}
		return "", SessionInfo{}, fmt.Errorf("multiple sessions (%s), use -S to choose", strings.Join(names, ", "))
	}
}

// LiveSession reports whether the named session's API still answers. A
// discovery file left behind by a crashed process is not live.
func LiveSession(name string) (SessionInfo, bool) {
	info, ok := LoadSession(name)
	if !ok {
		return SessionInfo{}, false
	}
	resp, err := NewClientWithToken(info.Socket, info.Token, 300*time.Millisecond).
		Request(map[string]any{"cmd": "status"})
	if err != nil || resp["status"] != "ok" {
		return info, false
	}
	if data, ok := resp["data"].(map[string]any); ok {
		if port, ok := data["port"].(string); ok && port != "" {
			info.Port = port
		}
	}
	return info, true
}

// LoadSession reads one session metadata file. Files that are not regular,
// not owned by this user, or that point somewhere unexpected are rejected: the
// directory is shared, so a planted file must not redirect our requests.
func LoadSession(name string) (SessionInfo, bool) {
	path := SessionPath(name)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || !ownedByCurrentUser(fi) {
		return SessionInfo{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return SessionInfo{}, false
	}
	var info SessionInfo
	if err := json.Unmarshal(data, &info); err != nil || !ValidSocket(info.Socket) {
		return SessionInfo{}, false
	}
	return info, true
}
