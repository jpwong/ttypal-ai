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

	"github.com/jpwong/ttypal-ai/internal/protocol"
)

// Tokens is the relay credential table. One credential can publish endpoints,
// consume endpoints, or both; the relay is the only authority for those
// permissions.
type Tokens struct {
	Credentials map[string]Credential `toml:"credentials"`
}

// Credential is one token with its publish and consume scopes.
type Credential struct {
	Token   string           `toml:"token"`
	Publish []protocol.Scope `toml:"publish"`
	Consume []protocol.Scope `toml:"consume"`
}

// Scope re-exports the wire scope so relay code and tokens.toml share one type.
type Scope = protocol.Scope

// placeholderPrefix marks tokens shipped in tokens.toml.example. Accepting them
// would publish a working credential in the repository.
const placeholderPrefix = "REPLACE"

// LoadTokens reads and validates the credential file.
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
	if len(t.Credentials) == 0 {
		return t, fmt.Errorf("relay: tokens file must define at least one credential")
	}

	seen := make(map[string]string, len(t.Credentials))
	for _, name := range sortedKeys(t.Credentials) {
		c := t.Credentials[name]
		if strings.TrimSpace(name) == "" {
			return t, fmt.Errorf("relay: credential name must not be empty")
		}
		if !protocol.ValidName(name) {
			return t, fmt.Errorf("relay: credential name %q is invalid", name)
		}
		if strings.TrimSpace(c.Token) == "" {
			return t, fmt.Errorf("relay: credential %q has an empty token", name)
		}
		if strings.HasPrefix(c.Token, placeholderPrefix) {
			return t, fmt.Errorf("relay: credential %q still uses the %s* placeholder token", name, placeholderPrefix)
		}
		if prev, dup := seen[c.Token]; dup {
			return t, fmt.Errorf("relay: credential %q reuses the token of %q; tokens must be unique", name, prev)
		}
		seen[c.Token] = name
		if len(c.Publish)+len(c.Consume) == 0 {
			return t, fmt.Errorf("relay: credential %q has no publish or consume scope", name)
		}
		for _, scope := range c.Publish {
			if err := validateScope(name, "publish", scope, false); err != nil {
				return t, err
			}
		}
		for _, scope := range c.Consume {
			if err := validateScope(name, "consume", scope, true); err != nil {
				return t, err
			}
		}
	}
	return t, nil
}

func validateScope(name, kind string, s protocol.Scope, consume bool) error {
	if !protocol.ValidName(s.Platform) {
		return fmt.Errorf("relay: credential %q has an invalid %s platform %q", name, kind, s.Platform)
	}
	if len(s.Endpoints) == 0 {
		return fmt.Errorf("relay: credential %q %s scope for %q has no endpoints", name, kind, s.Platform)
	}
	for _, pattern := range s.Endpoints {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			return fmt.Errorf("relay: credential %q %s scope for %q has an empty endpoint pattern", name, kind, s.Platform)
		}
		if strings.ContainsRune(pattern, '/') {
			return fmt.Errorf("relay: credential %q has an invalid %s endpoint pattern %q", name, kind, pattern)
		}
		if _, err := path.Match(pattern, "probe"); err != nil {
			return fmt.Errorf("relay: credential %q has an invalid %s endpoint pattern %q: %w", name, kind, pattern, err)
		}
	}
	if consume {
		if s.Mode != "" && s.Mode != "rw" && s.Mode != "ro" {
			return fmt.Errorf("relay: credential %q consume mode must be rw or ro", name)
		}
	} else if s.Mode != "" {
		return fmt.Errorf("relay: credential %q publish scope must not set mode", name)
	}
	return nil
}

// tokenEqual compares tokens without leaking length or prefix through timing.
func tokenEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// Auth resolves a token to its credential. Iteration is over sorted names so a
// duplicated token (which LoadTokens rejects) still resolves deterministically
// for Tokens built in code.
func (t Tokens) Auth(token string) (string, Credential, bool) {
	for _, name := range sortedKeys(t.Credentials) {
		c := t.Credentials[name]
		if tokenEqual(c.Token, token) {
			return name, c, true
		}
	}
	return "", Credential{}, false
}

// CredentialFor returns a credential by name.
func (t Tokens) CredentialFor(name string) (Credential, bool) {
	c, ok := t.Credentials[name]
	return c, ok
}

// CanPublish reports whether the credential may publish endpoint on platform.
func (c Credential) CanPublish(platform, endpoint string) bool {
	return scopeAllows(c.Publish, platform, endpoint, "")
}

// CanConsume reports whether the credential may attach to endpoint with mode.
func (c Credential) CanConsume(platform, endpoint, mode string) bool {
	return scopeAllows(c.Consume, platform, endpoint, mode)
}

// CanSee reports whether LIST may show endpoint on platform.
func (c Credential) CanSee(platform, endpoint string) bool {
	return c.CanPublish(platform, endpoint) || scopeAllows(c.Consume, platform, endpoint, "ro")
}

func scopeAllows(scopes []protocol.Scope, platform, endpoint, mode string) bool {
	for _, s := range scopes {
		if s.Platform != platform {
			continue
		}
		if !scopeAllowsEndpoint(s, endpoint) {
			continue
		}
		switch mode {
		case "", "ro":
			return true
		case "rw":
			if s.Mode == "rw" {
				return true
			}
		}
	}
	return false
}

func scopeAllowsEndpoint(s protocol.Scope, endpoint string) bool {
	for _, pattern := range s.Endpoints {
		if pattern == "*" {
			return true
		}
		if ok, err := path.Match(strings.TrimSpace(pattern), endpoint); err == nil && ok {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
