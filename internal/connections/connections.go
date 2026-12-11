// Package connections loads the per-user relay connection profiles used by
// bridge, attach and pair. Permissions are never stored here: the relay is the
// only authority for publish/consume scopes.
package connections

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// EnvPath overrides the connections file path.
const EnvPath = "TTYPAL_CONNECTIONS"

// File is the on-disk connections.toml document.
type File struct {
	Default     string                `toml:"default,omitempty"`
	Relays      map[string]Relay      `toml:"relays"`
	Connections map[string]Connection `toml:"connections"`
}

// Relay is one relay endpoint and its trust material.
type Relay struct {
	URL        string `toml:"url"`
	CAFile     string `toml:"ca_file,omitempty"`
	CAPEM      string `toml:"ca_pem,omitempty"`
	ServerName string `toml:"server_name,omitempty"`
	Insecure   bool   `toml:"insecure,omitempty"`
}

// Connection binds a relay to one credential.
type Connection struct {
	Relay     string `toml:"relay"`
	Token     string `toml:"token,omitempty"`
	TokenEnv  string `toml:"token_env,omitempty"`
	TokenFile string `toml:"token_file,omitempty"`
	// Platform is the default platform id for a bridge started from this
	// profile. Pairing fills it from the invite, so the tester does not have to
	// repeat the platform name on the command line.
	Platform string `toml:"platform,omitempty"`
}

// Resolved is the effective settings for one command.
type Resolved struct {
	Name       string
	Platform   string
	URL        string
	CAFile     string
	CAPEM      string
	ServerName string
	Insecure   bool
	Token      string
}

// Path returns the user's connections.toml path (TTYPAL_CONNECTIONS overrides).
func Path() (string, error) {
	if p := strings.TrimSpace(os.Getenv(EnvPath)); p != "" {
		return expandPath(p), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("connections: locate config dir: %w", err)
	}
	return filepath.Join(dir, "ttypal", "connections.toml"), nil
}

// Load reads path. A missing file yields an empty document so first-run pair
// can create it. Unknown keys are ignored.
func Load(path string) (File, error) {
	var f File
	if path == "" {
		p, err := Path()
		if err != nil {
			return f, err
		}
		path = p
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return File{Relays: map[string]Relay{}, Connections: map[string]Connection{}}, nil
		}
		return f, fmt.Errorf("connections: read %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("connections: parse %s: %w", path, err)
	}
	if f.Relays == nil {
		f.Relays = map[string]Relay{}
	}
	if f.Connections == nil {
		f.Connections = map[string]Connection{}
	}
	return f, nil
}

// Save writes path with owner-only permissions.
func Save(path string, f File) error {
	if path == "" {
		p, err := Path()
		if err != nil {
			return err
		}
		path = p
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("connections: create config dir: %w", err)
	}
	data, err := toml.Marshal(f)
	if err != nil {
		return fmt.Errorf("connections: encode: %w", err)
	}
	return os.WriteFile(path, data, 0o600)
}

// Resolve combines a connection profile with command-line overrides. The
// override values are used when non-empty.
func (f File) Resolve(name, token, relayURL, caFile, serverName string, insecure bool) (Resolved, error) {
	if strings.TrimSpace(name) == "" {
		name = f.Default
	}
	if strings.TrimSpace(name) == "" {
		return Resolved{}, fmt.Errorf("connections: no connection selected and no default is configured")
	}
	conn, ok := f.Connections[name]
	if !ok {
		return Resolved{}, fmt.Errorf("connections: unknown connection %q", name)
	}
	relay, ok := f.Relays[conn.Relay]
	if !ok {
		return Resolved{}, fmt.Errorf("connections: connection %q references unknown relay %q", name, conn.Relay)
	}
	if relayURL == "" {
		relayURL = relay.URL
	}
	if caFile == "" {
		caFile = expandPath(relay.CAFile)
	}
	if serverName == "" {
		serverName = relay.ServerName
	}
	insecure = insecure || relay.Insecure
	if token == "" {
		token = resolveToken(conn)
	}
	return Resolved{
		Name:       name,
		Platform:   conn.Platform,
		URL:        relayURL,
		CAFile:     caFile,
		CAPEM:      relay.CAPEM,
		ServerName: serverName,
		Insecure:   insecure,
		Token:      token,
	}, nil
}

func resolveToken(conn Connection) string {
	if conn.Token != "" {
		return conn.Token
	}
	if conn.TokenFile != "" {
		if data, err := os.ReadFile(expandPath(conn.TokenFile)); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	if conn.TokenEnv != "" {
		return os.Getenv(conn.TokenEnv)
	}
	return ""
}

// Upsert stores one relay/connection pair. The relay key is the connection name
// so one invite creates a self-contained profile.
func (f *File) Upsert(name string, relay Relay, conn Connection) {
	if f.Relays == nil {
		f.Relays = map[string]Relay{}
	}
	if f.Connections == nil {
		f.Connections = map[string]Connection{}
	}
	f.Relays[name] = relay
	f.Connections[name] = conn
	if f.Default == "" {
		f.Default = name
	}
}

// Names returns the sorted connection profile names.
func (f File) Names() []string {
	out := make([]string, 0, len(f.Connections))
	for name := range f.Connections {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Import decodes raw (a ttypal://pair URL, base64 payload or JSON) and stores
// it. name overrides the invite's profile name when non-empty.
func Import(path, raw, name string, overwrite bool) (profile, caFile string, err error) {
	inv, err := DecodeInvite(raw)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(name) != "" {
		if !protocol.ValidName(name) {
			return "", "", fmt.Errorf("pair: profile name %q is invalid", name)
		}
		inv.Name = name
	}
	return ImportInvite(path, inv, overwrite)
}

// ImportInvite stores one decoded invite. It writes the CA next to
// connections.toml and leaves permissions to the relay.
func ImportInvite(path string, inv Invite, overwrite bool) (profile, caFile string, err error) {
	if path == "" {
		path, err = Path()
		if err != nil {
			return "", "", err
		}
	}
	doc, err := Load(path)
	if err != nil {
		return "", "", err
	}
	if _, exists := doc.Connections[inv.Name]; exists && !overwrite {
		return "", "", fmt.Errorf("connection %q already exists; use --force to replace it", inv.Name)
	}
	if strings.TrimSpace(inv.CAPEM) != "" {
		caFile, err = WriteCAAt(path, inv.Name, inv.CAPEM)
		if err != nil {
			return "", "", err
		}
	}
	doc.Upsert(inv.Name, Relay{
		URL:    inv.Relay,
		CAFile: caFile,
	}, Connection{
		Relay:    inv.Name,
		Token:    inv.Token,
		Platform: strings.TrimSpace(inv.Platform),
	})
	if err := Save(path, doc); err != nil {
		return "", "", err
	}
	return inv.Name, caFile, nil
}

// WriteCA stores a CA bundle next to the connections file and returns its path.
func WriteCA(name, pem string) (string, error) {
	return WriteCAAt("", name, pem)
}

// WriteCAAt is WriteCA with an explicit connections.toml path.
func WriteCAAt(connPath, name, pem string) (string, error) {
	if connPath == "" {
		p, err := Path()
		if err != nil {
			return "", err
		}
		connPath = p
	}
	caDir := filepath.Join(filepath.Dir(connPath), "ca")
	if err := os.MkdirAll(caDir, 0o700); err != nil {
		return "", fmt.Errorf("connections: create CA dir: %w", err)
	}
	path := filepath.Join(caDir, safeFileName(name)+".pem")
	if err := os.WriteFile(path, []byte(pem), 0o600); err != nil {
		return "", fmt.Errorf("connections: write CA: %w", err)
	}
	return path, nil
}

func safeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "relay"
	}
	return b.String()
}

func expandPath(p string) string {
	if p == "" {
		return ""
	}
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}
