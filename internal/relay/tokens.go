package relay

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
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

// WildcardPlatform matches every platform in a consume scope. Publish scopes
// must name a concrete platform, because one credential claiming every platform
// would defeat per-machine isolation.
const WildcardPlatform = "*"

// Credential source limits. Credential files are small by design; the caps keep
// a misconfigured directory from exhausting memory or file descriptors.
const (
	maxCredentialFileBytes = 1 << 20
	maxCredentials         = 4096
)

// LoadAuth loads and merges every configured credential source. TokensFile is
// the legacy single table; CredentialsDir adds one file per credential so a
// caller can add or revoke a credential without rewriting the whole table.
// Names and tokens must be unique across all sources.
func LoadAuth(a Auth) (Tokens, []string, error) {
	m := &tokenMerger{
		credentials: make(map[string]Credential),
		origin:      make(map[string]string),
		tokens:      make(map[[sha256.Size]byte]string),
	}
	sources := 0
	if file := strings.TrimSpace(a.TokensFile); file != "" {
		if err := m.addFile(file); err != nil {
			return Tokens{}, nil, err
		}
		sources++
	}
	if dir := strings.TrimSpace(a.CredentialsDir); dir != "" {
		if err := m.addDir(dir); err != nil {
			return Tokens{}, nil, err
		}
		sources++
	}
	if sources == 0 {
		return Tokens{}, nil, fmt.Errorf("relay: no credential source configured (auth.tokens_file or auth.credentials_dir)")
	}
	return Tokens{Credentials: m.credentials}, m.warnings, nil
}

// LoadCredentialsDir loads a directory of per-credential TOML files. Each file
// uses the same [credentials.<name>] schema as tokens.toml. Files that start
// with "." or end in ".tmp" are ignored so an atomic write is never observed
// half-finished.
func LoadCredentialsDir(dir string) (Tokens, []string, error) {
	m := &tokenMerger{
		credentials: make(map[string]Credential),
		origin:      make(map[string]string),
		tokens:      make(map[[sha256.Size]byte]string),
	}
	if err := m.addDir(dir); err != nil {
		return Tokens{}, nil, err
	}
	return Tokens{Credentials: m.credentials}, m.warnings, nil
}

type tokenMerger struct {
	credentials map[string]Credential
	origin      map[string]string
	tokens      map[[sha256.Size]byte]string
	warnings    []string
}

func (m *tokenMerger) addFile(file string) error {
	t, err := LoadTokens(file)
	if err != nil {
		return err
	}
	return m.add(t, file)
}

func (m *tokenMerger) addDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("relay: credentials dir %s: %w", dir, err)
	}
	// Windows does not expose Unix permission bits; every file reads as
	// world-readable there, so the mode warnings would always fire.
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err == nil && info.Mode().Perm()&0o077 != 0 {
			m.warnings = append(m.warnings,
				fmt.Sprintf("credentials dir %s is readable by group/other; it should be 0700", dir))
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") || !strings.HasSuffix(name, ".toml") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("relay: credentials dir %s: %w", dir, err)
		}
		file := filepath.Join(dir, name)
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("relay: credentials file %s is a symlink", file)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("relay: credentials file %s is not a regular file", file)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			m.warnings = append(m.warnings,
				fmt.Sprintf("credentials file %s is readable by group/other; it must be 0600", file))
		}
		if err := m.addFile(file); err != nil {
			return err
		}
	}
	return nil
}

func (m *tokenMerger) add(t Tokens, source string) error {
	for _, name := range sortedKeys(t.Credentials) {
		c := t.Credentials[name]
		if prev, ok := m.origin[name]; ok {
			return fmt.Errorf("relay: credential %q is defined in both %s and %s", name, prev, source)
		}
		sum := sha256.Sum256([]byte(c.Token))
		if prev, ok := m.tokens[sum]; ok {
			return fmt.Errorf("relay: credential %q reuses the token of %q (%s)", name, prev, source)
		}
		if len(m.credentials) >= maxCredentials {
			return fmt.Errorf("relay: too many credentials (limit %d)", maxCredentials)
		}
		m.credentials[name] = c
		m.origin[name] = source
		m.tokens[sum] = name
	}
	return nil
}

// LoadTokens reads and validates the credential file.
func LoadTokens(file string) (Tokens, error) {
	var t Tokens
	if file == "" {
		return t, fmt.Errorf("relay: tokens file not configured")
	}
	if info, err := os.Stat(file); err != nil {
		return t, fmt.Errorf("relay: tokens file %s: %w", file, err)
	} else if info.Size() > maxCredentialFileBytes {
		return t, fmt.Errorf("relay: tokens file %s is larger than %d bytes", file, maxCredentialFileBytes)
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
	if !consume && s.Platform == WildcardPlatform {
		// A publish wildcard would let one credential claim endpoints on every
		// platform, which defeats per-machine isolation.
		return fmt.Errorf("relay: credential %q publish platform must not be %q", name, WildcardPlatform)
	}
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
		if s.Platform != WildcardPlatform && s.Platform != platform {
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
