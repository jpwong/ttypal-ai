// Package relay implements the remote-serial relay: device registration,
// token/ACL auth, attach/lease, replay orchestration and frame forwarding.
//
// The relay is supported on Linux only; the code itself is portable so it can
// be developed and tested elsewhere.
package relay

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// Config is the relay TOML configuration (design section 7.6).
type Config struct {
	Listen Listen        `toml:"listen"`
	Server ServerSection `toml:"server"`
	Auth   Auth          `toml:"auth"`
	Limits Limits        `toml:"limits"`
	Log    Log           `toml:"log"`

	// Warnings collects non-fatal problems found while loading (unknown keys,
	// suspicious values). It is never read from the TOML file.
	Warnings []string `toml:"-"`
}

// Listen is the [listen] section.
type Listen struct {
	Host    string `toml:"host"`
	Port    int    `toml:"port"`
	TLSCert string `toml:"tls_cert"`
	TLSKey  string `toml:"tls_key"`
}

// Server is the [server] section. PublicURL is the address advertised in
// pairing invites; listen.host may be a wildcard address and is not usable for
// that purpose. PIDFile lets `ttypal relay reload` and credential commands
// signal the running process without systemd.
type ServerSection struct {
	PublicURL string `toml:"public_url"`
	CAFile    string `toml:"ca_file"`
	PIDFile   string `toml:"pid_file"`
}

// Auth is the [auth] section. TokensFile is the legacy single table;
// CredentialsDir holds one TOML file per credential. At least one is required.
// Both are merged and reloaded on SIGHUP.
type Auth struct {
	TokensFile     string `toml:"tokens_file"`
	CredentialsDir string `toml:"credentials_dir"`
}

// Limits is the [limits] section.
type Limits struct {
	MaxFrame            int `toml:"max_frame"`
	ClientQueueBytes    int `toml:"client_queue_bytes"`
	HeartbeatS          int `toml:"heartbeat_s"`
	HeartbeatTimeoutS   int `toml:"heartbeat_timeout_s"`
	LeaseTTLS           int `toml:"lease_ttl_s"`
	MaxConnections      int `toml:"max_connections"`
	MaxClientsPerDevice int `toml:"max_clients_per_device"`
	MaxReplayBytes      int `toml:"max_replay_bytes"`
}

// Log is the [log] section.
type Log struct {
	Level string `toml:"level"`
	File  string `toml:"file"`
	Audit bool   `toml:"audit"`
}

// Default returns the design defaults.
func Default() Config {
	return Config{
		Listen: Listen{Host: "0.0.0.0", Port: 7443},
		Limits: Limits{
			MaxFrame:            65536,
			ClientQueueBytes:    512 << 10,
			HeartbeatS:          5,
			HeartbeatTimeoutS:   15,
			LeaseTTLS:           30,
			MaxConnections:      256,
			MaxClientsPerDevice: 1,
			MaxReplayBytes:      4 << 20,
		},
		Log: Log{Level: "info", Audit: true},
	}
}

// DefaultPath is the conventional Linux location.
func DefaultPath() string {
	if p := os.Getenv("TTYPAL_RELAY_CONFIG"); p != "" {
		return p
	}
	return "/etc/ttypal/relay.toml"
}

// Load reads the relay config and fills defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	}
	if _, err := os.Stat(path); err == nil {
		md, err := toml.DecodeFile(path, &cfg)
		if err != nil {
			return cfg, fmt.Errorf("relay config: parse %s: %w", path, err)
		}
		for _, key := range md.Undecoded() {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unknown config key %q ignored", key.String()))
		}
	} else if !os.IsNotExist(err) {
		return cfg, fmt.Errorf("relay config: stat %s: %w", path, err)
	} else {
		return cfg, fmt.Errorf("relay config: file not found: %s", path)
	}
	cfg.Log.File = os.ExpandEnv(cfg.Log.File)
	cfg.Listen.TLSCert = os.ExpandEnv(cfg.Listen.TLSCert)
	cfg.Listen.TLSKey = os.ExpandEnv(cfg.Listen.TLSKey)
	cfg.Server.CAFile = os.ExpandEnv(cfg.Server.CAFile)
	cfg.Server.PIDFile = os.ExpandEnv(cfg.Server.PIDFile)
	cfg.Auth.TokensFile = os.ExpandEnv(cfg.Auth.TokensFile)
	cfg.Auth.CredentialsDir = os.ExpandEnv(cfg.Auth.CredentialsDir)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Validate checks required fields and normalises limits.
func (c *Config) Validate() error {
	if c.Listen.Port <= 0 || c.Listen.Port > 65535 {
		return fmt.Errorf("relay config: listen.port must be 1..65535")
	}
	if c.Listen.TLSCert == "" || c.Listen.TLSKey == "" {
		return fmt.Errorf("relay config: listen.tls_cert and listen.tls_key are required")
	}
	if c.Auth.TokensFile == "" && c.Auth.CredentialsDir == "" {
		return fmt.Errorf("relay config: auth.tokens_file or auth.credentials_dir is required")
	}
	d := Default().Limits
	if c.Limits.MaxFrame <= 0 {
		c.Limits.MaxFrame = d.MaxFrame
	}
	if c.Limits.MaxFrame > protocol.MaxPayload {
		c.Warnings = append(c.Warnings, fmt.Sprintf(
			"limits.max_frame %d exceeds the protocol maximum %d; clamped",
			c.Limits.MaxFrame, protocol.MaxPayload))
		c.Limits.MaxFrame = protocol.MaxPayload
	}
	if c.Limits.ClientQueueBytes <= 0 {
		c.Limits.ClientQueueBytes = d.ClientQueueBytes
	}
	if c.Limits.ClientQueueBytes < 64<<10 {
		c.Warnings = append(c.Warnings, fmt.Sprintf(
			"limits.client_queue_bytes %d is very small; slow clients will drop data",
			c.Limits.ClientQueueBytes))
	}
	if c.Limits.HeartbeatS <= 0 {
		c.Limits.HeartbeatS = d.HeartbeatS
	}
	if c.Limits.HeartbeatTimeoutS <= 0 {
		c.Limits.HeartbeatTimeoutS = d.HeartbeatTimeoutS
	}
	if c.Limits.HeartbeatTimeoutS <= c.Limits.HeartbeatS {
		return fmt.Errorf("relay config: limits.heartbeat_timeout_s must be greater than limits.heartbeat_s")
	}
	if c.Limits.LeaseTTLS <= 0 {
		c.Limits.LeaseTTLS = d.LeaseTTLS
	}
	if c.Limits.LeaseTTLS <= c.Limits.HeartbeatTimeoutS {
		return fmt.Errorf("relay config: limits.lease_ttl_s must be greater than limits.heartbeat_timeout_s")
	}
	if c.Limits.MaxConnections <= 0 {
		c.Limits.MaxConnections = d.MaxConnections
	}
	if c.Limits.MaxClientsPerDevice <= 0 {
		c.Limits.MaxClientsPerDevice = d.MaxClientsPerDevice
	}
	if c.Limits.MaxClientsPerDevice != 1 {
		return fmt.Errorf("relay config: limits.max_clients_per_device must be 1 (multi-consumer fan-out is not implemented)")
	}
	if c.Limits.MaxReplayBytes <= 0 {
		c.Limits.MaxReplayBytes = d.MaxReplayBytes
	}
	return nil
}

// Addr returns host:port for net.Listen.
func (c Config) Addr() string {
	host := c.Listen.Host
	if host == "" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, strconv.Itoa(c.Listen.Port))
}

// ParseAddr validates and normalises a host:port override.
func ParseAddr(s string) (string, error) {
	u, err := url.Parse("tcp://" + s)
	if err != nil || u.Host == "" || u.Port() == "" {
		return "", fmt.Errorf("relay: invalid listen address %q", s)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", fmt.Errorf("relay: invalid listen address %q", s)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", fmt.Errorf("relay: invalid listen port %q", port)
	}
	_ = host
	return u.Host, nil
}

// TokensFileDefault is the conventional Linux path.
func TokensFileDefault() string {
	return filepath.Join("/etc/ttypal", "tokens.toml")
}

// CleanPattern trims whitespace around device patterns.
func CleanPattern(p string) string { return strings.TrimSpace(p) }
