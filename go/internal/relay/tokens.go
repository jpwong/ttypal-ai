package relay

import (
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/BurntSushi/toml"
)

// Tokens is the token/ACL file (design section 7.6).
type Tokens struct {
	Devices map[string]DeviceACL `toml:"devices"`
	Clients map[string]ClientACL `toml:"clients"`
}

// DeviceACL grants one bridge token access to one device id.
type DeviceACL struct {
	Token   string   `toml:"token"`
	Clients []string `toml:"clients"`
}

// ClientACL grants one client token access to device patterns.
type ClientACL struct {
	Token   string   `toml:"token"`
	Devices []string `toml:"devices"`
	Mode    string   `toml:"mode"` // rw or ro
}

// LoadTokens reads and validates the tokens file.
func LoadTokens(path string) (Tokens, error) {
	var t Tokens
	if path == "" {
		return t, fmt.Errorf("relay: tokens file not configured")
	}
	if _, err := os.Stat(path); err != nil {
		return t, fmt.Errorf("relay: tokens file %s: %w", path, err)
	}
	if _, err := toml.DecodeFile(path, &t); err != nil {
		return t, fmt.Errorf("relay: parse %s: %w", path, err)
	}
	if len(t.Devices) == 0 || len(t.Clients) == 0 {
		return t, fmt.Errorf("relay: tokens file must define at least one device and one client")
	}
	for id, d := range t.Devices {
		if strings.TrimSpace(d.Token) == "" {
			return t, fmt.Errorf("relay: device %q has an empty token", id)
		}
	}
	for name, c := range t.Clients {
		if strings.TrimSpace(c.Token) == "" {
			return t, fmt.Errorf("relay: client %q has an empty token", name)
		}
		if c.Mode != "" && c.Mode != "rw" && c.Mode != "ro" {
			return t, fmt.Errorf("relay: client %q mode must be rw or ro", name)
		}
		if len(c.Devices) == 0 {
			return t, fmt.Errorf("relay: client %q has no device patterns", name)
		}
	}
	return t, nil
}

// DeviceAuth returns the device ACL for id/token.
func (t Tokens) DeviceAuth(id, token string) (DeviceACL, bool) {
	d, ok := t.Devices[id]
	if !ok || d.Token != token {
		return DeviceACL{}, false
	}
	return d, true
}

// ClientAuth returns the client name and ACL for a token.
func (t Tokens) ClientAuth(token string) (string, ClientACL, bool) {
	for name, c := range t.Clients {
		if c.Token == token {
			return name, c, true
		}
	}
	return "", ClientACL{}, false
}

// Allows reports whether the client ACL covers deviceID.
func (c ClientACL) Allows(deviceID string) bool {
	for _, pattern := range c.Devices {
		ok, err := path.Match(strings.TrimSpace(pattern), deviceID)
		if err == nil && ok {
			return true
		}
	}
	return false
}

// AllowsMode reports whether the ACL permits the requested mode.
func (c ClientACL) AllowsMode(mode string) bool {
	if mode == "" {
		return true
	}
	if c.Mode == "" || c.Mode == "rw" {
		return mode == "rw" || mode == "ro"
	}
	return mode == "ro"
}
