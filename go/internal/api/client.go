package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Client talks to a local ttypal API endpoint (unix path or tcp://host:port).
type Client struct {
	endpoint string
	timeout  time.Duration
}

// NewClient builds a one-shot request client.
func NewClient(endpoint string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{endpoint: endpoint, timeout: timeout}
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

func dialEndpoint(endpoint string, timeout time.Duration) (net.Conn, error) {
	if strings.HasPrefix(endpoint, "tcp://") {
		return net.DialTimeout("tcp", strings.TrimPrefix(endpoint, "tcp://"), timeout)
	}
	return net.DialTimeout("unix", endpoint, timeout)
}

// Lookup resolves a session endpoint by name or board profile. With neither,
// exactly one live session file must exist.
func Lookup(session, profile string) (string, error) {
	if session != "" {
		info, ok := LoadSession(session)
		if !ok {
			return "", fmt.Errorf("session %q not found", session)
		}
		return info.Socket, nil
	}

	entries, err := os.ReadDir(Dir())
	if err != nil {
		return "", fmt.Errorf("api: read %s: %w", Dir(), err)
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
		data, err := os.ReadFile(filepath.Join(Dir(), e.Name()))
		if err != nil {
			continue
		}
		var info SessionInfo
		if json.Unmarshal(data, &info) != nil || info.Socket == "" {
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
			return "", fmt.Errorf("no session for profile %q", profile)
		}
		return "", fmt.Errorf("no active ttypal session")
	case 1:
		return matches[0].info.Socket, nil
	default:
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.name)
		}
		return "", fmt.Errorf("multiple sessions (%s), use -S to choose", strings.Join(names, ", "))
	}
}

// LoadSession reads one session metadata file.
func LoadSession(name string) (SessionInfo, bool) {
	data, err := os.ReadFile(SessionPath(name))
	if err != nil {
		return SessionInfo{}, false
	}
	var info SessionInfo
	if err := json.Unmarshal(data, &info); err != nil || info.Socket == "" {
		return SessionInfo{}, false
	}
	return info, true
}
