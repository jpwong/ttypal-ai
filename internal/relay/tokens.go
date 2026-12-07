package relay

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Tokens is the token/ACL file (design section 7.6).
type Tokens struct {
	Devices map[string]DeviceACL `toml:"devices"`
	Clients map[string]ClientACL `toml:"clients"`
}

// DeviceACL grants one bridge token access to one device id. Clients, when not
// empty, is an additional allowlist: only the named clients may attach to this
// device even if their own device patterns match.
type DeviceACL struct {
	Token   string   `toml:"token"`
	Clients []string `toml:"clients"`
}

// ClientACL grants one client token access to device patterns.
type ClientACL struct {
	Token   string   `toml:"token"`
	Devices []string `toml:"devices"`
	Mode    string   `toml:"mode"` // rw or ro; empty means ro
}

// placeholderPrefix marks the tokens shipped in tokens.toml.example. Accepting
// them would publish a working credential in the repository.
const placeholderPrefix = "REPLACE"

// LoadTokens reads and validates the tokens file.
func LoadTokens(file string) (Tokens, error) {
	var t Tokens
	if file == "" {
		return t, fmt.Errorf("relay: tokens file not configured")
	}
	if _, err := os.Stat(file); err != nil {
		return t, fmt.Errorf("relay: tokens file %s: %w", file, err)
	}
	if _, err := toml.DecodeFile(file, &t); err != nil {
		return t, fmt.Errorf("relay: parse %s: %w", file, err)
	}
	if len(t.Devices) == 0 || len(t.Clients) == 0 {
		return t, fmt.Errorf("relay: tokens file must define at least one device and one client")
	}

	seen := make(map[string]string, len(t.Devices)+len(t.Clients))
	claim := func(kind, name, token string) error {
		if strings.TrimSpace(token) == "" {
			return fmt.Errorf("relay: %s %q has an empty token", kind, name)
		}
		if strings.HasPrefix(token, placeholderPrefix) {
			return fmt.Errorf("relay: %s %q still uses the %s* placeholder token", kind, name, placeholderPrefix)
		}
		if prev, dup := seen[token]; dup {
			return fmt.Errorf("relay: %s %q reuses the token of %s; tokens must be unique", kind, name, prev)
		}
		seen[token] = kind + " " + name
		return nil
	}

	for _, id := range sortedKeys(t.Devices) {
		if err := claim("device", id, t.Devices[id].Token); err != nil {
			return t, err
		}
	}
	for _, name := range sortedKeys(t.Clients) {
		c := t.Clients[name]
		if err := claim("client", name, c.Token); err != nil {
			return t, err
		}
		if c.Mode != "" && c.Mode != "rw" && c.Mode != "ro" {
			return t, fmt.Errorf("relay: client %q mode must be rw or ro", name)
		}
		if len(c.Devices) == 0 {
			return t, fmt.Errorf("relay: client %q has no device patterns", name)
		}
		for _, pattern := range c.Devices {
			if _, err := path.Match(strings.TrimSpace(pattern), "probe"); err != nil {
				return t, fmt.Errorf("relay: client %q has an invalid device pattern %q: %w", name, pattern, err)
			}
		}
	}
	return t, nil
}

// tokenEqual compares two tokens without leaking length or prefix through
// timing: both sides are hashed first so the comparison is over fixed-size
// digests.
func tokenEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// DeviceAuth returns the device ACL for id/token.
func (t Tokens) DeviceAuth(id, token string) (DeviceACL, bool) {
	d, ok := t.Devices[id]
	if !ok || !tokenEqual(d.Token, token) {
		return DeviceACL{}, false
	}
	return d, true
}

// ClientAuth returns the client name and ACL for a token. Iteration is over
// sorted names so a duplicated token (which LoadTokens rejects) still resolves
// deterministically for Tokens built in code.
func (t Tokens) ClientAuth(token string) (string, ClientACL, bool) {
	for _, name := range sortedKeys(t.Clients) {
		if c := t.Clients[name]; tokenEqual(c.Token, token) {
			return name, c, true
		}
	}
	return "", ClientACL{}, false
}

// AllowsClient reports whether the device entry lists name. An empty list means
// "no device-side restriction": the client's own patterns decide.
func (d DeviceACL) AllowsClient(name string) bool {
	if len(d.Clients) == 0 {
		return true
	}
	for _, c := range d.Clients {
		if c == name {
			return true
		}
	}
	return false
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

// AllowsMode reports whether the ACL permits the requested mode. An ACL without
// an explicit mode is read-only: write access must be granted deliberately.
func (c ClientACL) AllowsMode(mode string) bool {
	switch mode {
	case "", "ro":
		return true
	case "rw":
		return c.Mode == "rw"
	default:
		return false
	}
}

// EffectiveMode returns the mode a client gets when it does not request one.
func (c ClientACL) EffectiveMode() string {
	if c.Mode == "rw" {
		return "rw"
	}
	return "ro"
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
