package protocol

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Hello is the bridge handshake payload. One bridge connection owns exactly one
// endpoint; platform_id and endpoint_id are explicit so the relay never has to
// split an opaque device id.
type HelloPayload struct {
	Protocol      int             `json:"protocol"`
	PlatformID    string          `json:"platform_id"`
	EndpointID    string          `json:"endpoint_id"`
	Token         string          `json:"token"`
	BootID        string          `json:"boot_id"`
	BridgeVersion string          `json:"bridge_version"`
	Serial        json.RawMessage `json:"serial"`
	Buffer        BufferInfo      `json:"buffer"`
	Capabilities  []string        `json:"capabilities,omitempty"`
}

// BufferInfo describes the bridge ring in the HELLO payload.
type BufferInfo struct {
	HistoryBytes int    `json:"history_bytes"`
	OldestSeq    uint64 `json:"oldest_seq"`
	NewestSeq    uint64 `json:"newest_seq"`
}

// Attach is the client handshake payload.
type AttachPayload struct {
	Protocol   int    `json:"protocol"`
	PlatformID string `json:"platform_id"`
	EndpointID string `json:"endpoint_id"`
	Token      string `json:"token"`
	Mode       string `json:"mode"`
	FromSeq    uint64 `json:"from_seq"`
	BootID     string `json:"boot_id"`
	LastN      uint64 `json:"last_n"`
	Client     string `json:"client"`
}

// Scope authorises one platform namespace. Endpoints supports "*" and path
// patterns; Mode is only meaningful for consume scopes.
type Scope struct {
	Platform  string   `json:"platform" toml:"platform"`
	Endpoints []string `json:"endpoints" toml:"endpoints"`
	Mode      string   `json:"mode,omitempty" toml:"mode"`
}

// EndpointInfo is one endpoint row in LIST_RESP.
type EndpointInfo struct {
	EndpointID    string `json:"endpoint_id"`
	Online        bool   `json:"online"`
	SerialOK      bool   `json:"serial_ok"`
	Busy          bool   `json:"busy"`
	BootID        string `json:"boot_id,omitempty"`
	OldestSeq     uint64 `json:"oldest_seq"`
	NewestSeq     uint64 `json:"newest_seq"`
	BridgeVersion string `json:"bridge_version,omitempty"`
	LastSeen      int64  `json:"last_seen,omitempty"`
}

// PlatformInfo groups the endpoints of one platform in LIST_RESP.
type PlatformInfo struct {
	PlatformID string         `json:"platform_id"`
	Endpoints  []EndpointInfo `json:"endpoints"`
}

// ListResp is the LIST_RESP payload. The scopes are advisory: the relay checks
// every HELLO/ATTACH against its own token table regardless of what the client
// believes it may do.
type ListResponse struct {
	Credential string         `json:"credential,omitempty"`
	Publish    []Scope        `json:"publish,omitempty"`
	Consume    []Scope        `json:"consume,omitempty"`
	Platforms  []PlatformInfo `json:"platforms"`
}

// ValidName reports whether s is usable as a platform_id or endpoint_id: it must
// be non-empty, at most 64 bytes, contain no '/', and contain no whitespace or
// control characters. Unicode letters are allowed so board names can be human
// readable.
func ValidName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	if strings.ContainsRune(s, '/') {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}
