// Package config loads the bridge TOML configuration
// (docs/remote-serial-design.md section 8.5).
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
)

// TokenEnv is the environment variable that overrides relay.token.
const TokenEnv = "TTYPAL_BRIDGE_TOKEN"

// Config is the full bridge configuration.
type Config struct {
	Platform  Platform      `toml:"platform"`
	Endpoint  Endpoint      `toml:"endpoint"`
	Relay     Relay         `toml:"relay"`
	Serial    serial.Config `toml:"serial"`
	Buffer    Buffer        `toml:"buffer"`
	Reconnect Reconnect     `toml:"reconnect"`
	Log       Log           `toml:"log"`

	// Warnings collects non-fatal problems found while loading (unknown keys,
	// ignored values). It is never read from the TOML file.
	Warnings []string `toml:"-"`
}

// Platform is the [platform] section: the host that owns the serial port.
type Platform struct {
	ID string `toml:"id"`
}

// Endpoint is the [endpoint] section: one serial channel on the platform.
type Endpoint struct {
	ID string `toml:"id"`
}

// Relay is the [relay] section.
type Relay struct {
	URL        string `toml:"url"`
	Token      string `toml:"token"`
	CAFile     string `toml:"ca_file"`
	CAPEM      string `toml:"ca_pem"`
	ServerName string `toml:"server_name"`
	Insecure   bool   `toml:"insecure"`
}

// Buffer is the [buffer] section.
type Buffer struct {
	HistoryBytes int `toml:"history_bytes"`
	// SendQueueBytes is reserved: the bridge streams straight from the ring and
	// has no separate send queue, so this value is currently ignored.
	SendQueueBytes int `toml:"send_queue_bytes"`
	MaxDataBytes   int `toml:"max_data_bytes"`
	MaxReplayBytes int `toml:"max_replay_bytes"`
}

// Reconnect is the [reconnect] section.
type Reconnect struct {
	MinDelayMS        int `toml:"min_delay_ms"`
	MaxDelayMS        int `toml:"max_delay_ms"`
	HeartbeatS        int `toml:"heartbeat_s"`
	HeartbeatTimeoutS int `toml:"heartbeat_timeout_s"`
}

// Log is the [log] section.
type Log struct {
	Dir       string `toml:"dir"`
	Level     string `toml:"level"`
	MaxSizeMB int    `toml:"max_size_mb"`
	MaxFiles  int    `toml:"max_files"`
}

// Default returns the design defaults.
func Default() Config {
	return Config{
		Serial: serial.DefaultConfig(),
		Buffer: Buffer{
			HistoryBytes:   8 << 20,
			SendQueueBytes: 256 << 10,
			MaxDataBytes:   16 << 10,
			MaxReplayBytes: 4 << 20,
		},
		Reconnect: Reconnect{
			MinDelayMS:        500,
			MaxDelayMS:        30000,
			HeartbeatS:        5,
			HeartbeatTimeoutS: 15,
		},
		Log: Log{
			Level:     "info",
			MaxSizeMB: 10,
			MaxFiles:  5,
		},
	}
}

// DefaultPath mirrors the design lookup: executable directory first, then
// %PROGRAMDATA%\ttypal.
func DefaultPath() string {
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "ttypal-bridge.toml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if programData := os.Getenv("ProgramData"); programData != "" {
		return filepath.Join(programData, "ttypal", "bridge.toml")
	}
	return "ttypal-bridge.toml"
}

// Load reads path (or DefaultPath when empty), applies environment overrides
// and validates the result.
func Load(path string) (Config, error) {
	cfg, err := Read(path)
	if err != nil {
		return cfg, err
	}
	ApplyEnv(&cfg)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Read decodes the config file (or defaults when it does not exist) without
// applying environment overrides or validation. Callers that need CLI
// overrides use Read, then mutate, then Validate.
func Read(path string) (Config, error) {
	cfg := Default()
	explicit := path != ""
	if path == "" {
		path = DefaultPath()
	}

	if _, err := os.Stat(path); err == nil {
		md, err := toml.DecodeFile(path, &cfg)
		if err != nil {
			return cfg, fmt.Errorf("config: parse %s: %w", path, err)
		}
		for _, key := range md.Undecoded() {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unknown config key %q ignored", key.String()))
		}
	} else if !os.IsNotExist(err) {
		return cfg, fmt.Errorf("config: stat %s: %w", path, err)
	} else if explicit {
		return cfg, fmt.Errorf("config: file not found: %s", path)
	}

	// Paths may use $VAR or %VAR% on every platform.
	cfg.Log.Dir = expandPath(cfg.Log.Dir)
	cfg.Relay.CAFile = expandPath(cfg.Relay.CAFile)
	return cfg, nil
}

// expandPath expands both $VAR and Windows-style %VAR% in paths.
func expandPath(s string) string {
	s = os.ExpandEnv(s)
	for i := 0; i < 8; i++ {
		start := strings.Index(s, "%")
		if start < 0 {
			return s
		}
		end := strings.Index(s[start+1:], "%")
		if end < 0 {
			return s
		}
		name := s[start+1 : start+1+end]
		val, ok := os.LookupEnv(name)
		if !ok || val == "" {
			return s
		}
		s = s[:start] + val + s[start+1+end+1:]
	}
	return s
}

// ApplyEnv applies environment overrides (currently the relay token).
func ApplyEnv(c *Config) {
	if token := os.Getenv(TokenEnv); token != "" {
		c.Relay.Token = token
	}
}

// Validate normalises zero-valued limits and rejects unusable configs.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Platform.ID) == "" {
		return fmt.Errorf("config: platform.id is required")
	}
	if !protocol.ValidName(c.Platform.ID) {
		return fmt.Errorf("config: platform.id %q is invalid", c.Platform.ID)
	}
	if strings.TrimSpace(c.Endpoint.ID) == "" {
		return fmt.Errorf("config: endpoint.id is required")
	}
	if !protocol.ValidName(c.Endpoint.ID) {
		return fmt.Errorf("config: endpoint.id %q is invalid", c.Endpoint.ID)
	}
	if strings.TrimSpace(c.Relay.Token) == "" {
		return fmt.Errorf("config: relay token is required (set %s or relay.token)", TokenEnv)
	}
	u, err := url.Parse(c.Relay.URL)
	if err != nil || (u.Scheme != "tls" && u.Scheme != "tls+tcp") || u.Host == "" {
		return fmt.Errorf("config: relay.url must be tls://host:port, got %q", c.Relay.URL)
	}
	if u.Port() == "" {
		// Without a port the dialer would retry forever on "missing port".
		return fmt.Errorf("config: relay.url must include a port, got %q", c.Relay.URL)
	}
	if c.Serial.Baud <= 0 {
		return fmt.Errorf("config: serial.baud must be positive")
	}
	if c.Serial.DataBits != 5 && c.Serial.DataBits != 6 && c.Serial.DataBits != 7 && c.Serial.DataBits != 8 {
		return fmt.Errorf("config: serial.data_bits must be 5..8")
	}
	if err := serial.ValidateFraming(c.Serial); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if c.Buffer.HistoryBytes <= 0 {
		return fmt.Errorf("config: buffer.history_bytes must be > 0 (a ring of 0 cannot replay anything)")
	}
	const maxHistoryBytes = 1 << 30
	if c.Buffer.HistoryBytes > maxHistoryBytes {
		return fmt.Errorf("config: buffer.history_bytes must be <= %d", maxHistoryBytes)
	}
	if c.Buffer.MaxDataBytes <= 0 {
		c.Buffer.MaxDataBytes = Default().Buffer.MaxDataBytes
	}
	if max := protocol.MaxPayload - 8; c.Buffer.MaxDataBytes > max {
		return fmt.Errorf("config: buffer.max_data_bytes must be <= %d", max)
	}
	if c.Buffer.MaxReplayBytes <= 0 {
		c.Buffer.MaxReplayBytes = Default().Buffer.MaxReplayBytes
	}
	if c.Reconnect.MinDelayMS <= 0 {
		c.Reconnect.MinDelayMS = Default().Reconnect.MinDelayMS
	}
	if c.Reconnect.MaxDelayMS < c.Reconnect.MinDelayMS {
		c.Reconnect.MaxDelayMS = c.Reconnect.MinDelayMS
	}
	if c.Reconnect.HeartbeatS <= 0 {
		c.Reconnect.HeartbeatS = Default().Reconnect.HeartbeatS
	}
	if c.Reconnect.HeartbeatTimeoutS <= 0 {
		c.Reconnect.HeartbeatTimeoutS = Default().Reconnect.HeartbeatTimeoutS
	}
	if c.Reconnect.HeartbeatTimeoutS <= c.Reconnect.HeartbeatS {
		return fmt.Errorf("config: reconnect.heartbeat_timeout_s must be greater than reconnect.heartbeat_s")
	}
	if c.Buffer.SendQueueBytes != 0 {
		c.Warnings = append(c.Warnings, "buffer.send_queue_bytes is reserved and ignored")
	}
	return nil
}
