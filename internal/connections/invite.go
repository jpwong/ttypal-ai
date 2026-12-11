package connections

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// InvitePrefix is the pairing URL prefix.
const InvitePrefix = "ttypal://pair/"

// Invite is the one-time distribution format. It deliberately carries no
// permissions and no endpoint list: the relay looks both up from its own
// credential table.
type Invite struct {
	Version int    `json:"v"`
	Name    string `json:"name"`
	Relay   string `json:"relay"`
	CAPEM   string `json:"ca_pem,omitempty"`
	Token   string `json:"token"`
	// Platform is the platform id the bridge should publish under. It is
	// optional so older invites keep decoding, and it grants no permission:
	// the relay still checks the credential's publish scope.
	Platform string `json:"platform,omitempty"`
}

// Encode returns the ttypal://pair/... URL form.
func (i Invite) Encode() (string, error) {
	data, err := json.Marshal(i)
	if err != nil {
		return "", err
	}
	return InvitePrefix + base64.RawURLEncoding.EncodeToString(data), nil
}

// DecodeInvite accepts a ttypal://pair/... URL, a bare base64 payload or raw
// JSON.
func DecodeInvite(s string) (Invite, error) {
	var inv Invite
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		if err := json.Unmarshal([]byte(s), &inv); err != nil {
			return inv, fmt.Errorf("pair: invalid JSON invite: %w", err)
		}
	} else {
		payload := strings.TrimPrefix(s, InvitePrefix)
		if payload == s && strings.HasPrefix(s, "ttypal://") {
			return inv, fmt.Errorf("pair: unsupported invite URL %q", s)
		}
		data, err := base64.RawURLEncoding.DecodeString(payload)
		if err != nil {
			return inv, fmt.Errorf("pair: invalid invite encoding: %w", err)
		}
		if err := json.Unmarshal(data, &inv); err != nil {
			return inv, fmt.Errorf("pair: invalid invite payload: %w", err)
		}
	}
	if inv.Version != 1 {
		return inv, fmt.Errorf("pair: unsupported invite version %d", inv.Version)
	}
	u, err := url.Parse(inv.Relay)
	if err != nil || (u.Scheme != "tls" && u.Scheme != "tls+tcp") || u.Host == "" || u.Port() == "" {
		return inv, fmt.Errorf("pair: relay must be tls://host:port, got %q", inv.Relay)
	}
	if strings.TrimSpace(inv.Name) == "" {
		return inv, fmt.Errorf("pair: invite name is required")
	}
	if !protocol.ValidName(inv.Name) {
		return inv, fmt.Errorf("pair: invite name %q is invalid", inv.Name)
	}
	if strings.TrimSpace(inv.Token) == "" {
		return inv, fmt.Errorf("pair: invite token is required")
	}
	if platform := strings.TrimSpace(inv.Platform); platform != "" && !protocol.ValidName(platform) {
		return inv, fmt.Errorf("pair: invite platform %q is invalid", platform)
	}
	return inv, nil
}
