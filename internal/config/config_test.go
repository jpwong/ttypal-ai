package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minimalTOML = `
[platform]
id = "tester-01"

[endpoint]
id = "sv15"

[relay]
url = "tls://relay.example:7443"
token = "secret"

[serial]
port = "COM7"
baud = 1500000
`

func writeTemp(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bridge.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultsMatchDesign(t *testing.T) {
	cfg := Default()
	if cfg.Serial.Baud != 1500000 || cfg.Serial.Port != "auto" {
		t.Fatalf("serial defaults: %+v", cfg.Serial)
	}
	if cfg.Buffer.HistoryBytes != 8<<20 {
		t.Fatalf("history_bytes = %d", cfg.Buffer.HistoryBytes)
	}
	if cfg.Buffer.MaxReplayBytes != 4<<20 {
		t.Fatalf("max_replay_bytes = %d", cfg.Buffer.MaxReplayBytes)
	}
	if cfg.Reconnect.HeartbeatS != 5 || cfg.Reconnect.HeartbeatTimeoutS != 15 {
		t.Fatalf("reconnect defaults: %+v", cfg.Reconnect)
	}
}

func TestLoadKeepsDefaultsForMissingKeys(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalTOML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Serial.Port != "COM7" {
		t.Fatalf("port = %q", cfg.Serial.Port)
	}
	if cfg.Buffer.HistoryBytes != 8<<20 {
		t.Fatalf("defaults not preserved: %+v", cfg.Buffer)
	}
	if cfg.Platform.ID != "tester-01" || cfg.Endpoint.ID != "sv15" {
		t.Fatalf("platform/endpoint = %q/%q", cfg.Platform.ID, cfg.Endpoint.ID)
	}
}

func TestEnvTokenOverridesFile(t *testing.T) {
	t.Setenv(TokenEnv, "from-env")
	cfg, err := Load(writeTemp(t, minimalTOML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Relay.Token != "from-env" {
		t.Fatalf("token = %q", cfg.Relay.Token)
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*Config)
		want string
	}{
		{"missing platform", func(c *Config) { c.Platform.ID = "" }, "platform.id"},
		{"invalid platform", func(c *Config) { c.Platform.ID = "a/b" }, "platform.id"},
		{"missing endpoint", func(c *Config) { c.Endpoint.ID = "" }, "endpoint.id"},
		{"invalid endpoint", func(c *Config) { c.Endpoint.ID = "a/b" }, "endpoint.id"},
		{"missing token", func(c *Config) { c.Relay.Token = "" }, "token"},
		{"bad scheme", func(c *Config) { c.Relay.URL = "tcp://relay:7443" }, "tls://"},
		{"bad baud", func(c *Config) { c.Serial.Baud = 0 }, "baud"},
		{"bad data bits", func(c *Config) { c.Serial.DataBits = 9 }, "data_bits"},
		{"negative history", func(c *Config) { c.Buffer.HistoryBytes = -1 }, "history_bytes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Platform = Platform{ID: "lab-pc"}
			cfg.Endpoint = Endpoint{ID: "sv15"}
			cfg.Relay = Relay{URL: "tls://relay.example:7443", Token: "t"}
			tc.mod(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestValidateFillsZeroLimits(t *testing.T) {
	cfg := Default()
	cfg.Platform = Platform{ID: "lab-pc"}
	cfg.Endpoint = Endpoint{ID: "sv15"}
	cfg.Relay = Relay{URL: "tls://relay.example:7443", Token: "t"}
	cfg.Buffer.MaxDataBytes = 0
	cfg.Buffer.MaxReplayBytes = 0
	cfg.Reconnect.MinDelayMS = 0
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Buffer.MaxDataBytes != 16<<10 || cfg.Buffer.MaxReplayBytes != 4<<20 || cfg.Reconnect.MinDelayMS != 500 {
		t.Fatalf("limits not filled: %+v %+v", cfg.Buffer, cfg.Reconnect)
	}
}

func TestExplicitMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.toml")); err == nil {
		t.Fatal("want error for explicit missing config")
	}
}

func TestExpandWindowsStyleEnv(t *testing.T) {
	t.Setenv("TTYPAL_TEST_DIR", `C:\logs`)
	if got := expandPath(`%TTYPAL_TEST_DIR%\ttypal`); got != `C:\logs\ttypal` {
		t.Fatalf("expandPath = %q", got)
	}
	if got := expandPath(`no-vars-here`); got != `no-vars-here` {
		t.Fatalf("expandPath = %q", got)
	}
}

func TestValidationRejectsSilentMisconfiguration(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*Config)
		want string
	}{
		{"url without port", func(c *Config) { c.Relay.URL = "tls://relay.example" }, "port"},
		{"typo parity", func(c *Config) { c.Serial.Parity = "evn" }, "parity"},
		{"bad stop bits", func(c *Config) { c.Serial.StopBits = 3 }, "stop_bits"},
		{"zero history", func(c *Config) { c.Buffer.HistoryBytes = 0 }, "history_bytes"},
		{"huge history", func(c *Config) { c.Buffer.HistoryBytes = 8 << 30 }, "history_bytes"},
		{"timeout below interval", func(c *Config) { c.Reconnect.HeartbeatTimeoutS = 5 }, "heartbeat_timeout_s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Platform = Platform{ID: "lab-pc"}
			cfg.Endpoint = Endpoint{ID: "sv15"}
			cfg.Relay = Relay{URL: "tls://relay.example:7443", Token: "t"}
			tc.mod(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestUnknownKeysAndReservedValuesWarn(t *testing.T) {
	body := minimalTOML + `
[buffer]
history_byte = 4096
send_queue_bytes = 262144
`
	cfg, err := Load(writeTemp(t, body))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cfg.Warnings, "\n")
	if !strings.Contains(joined, "history_byte") {
		t.Fatalf("unknown key not reported: %v", cfg.Warnings)
	}
	if !strings.Contains(joined, "send_queue_bytes") {
		t.Fatalf("reserved key not reported: %v", cfg.Warnings)
	}
}

func TestCAFilePathIsExpanded(t *testing.T) {
	t.Setenv("TTYPAL_TEST_CA", "/etc/ssl/corp.pem")
	body := `
[platform]
id = "tester-01"

[endpoint]
id = "sv15"

[relay]
url = "tls://relay.example:7443"
token = "secret"
ca_file = "%TTYPAL_TEST_CA%"

[serial]
port = "COM7"
baud = 1500000
`
	cfg, err := Load(writeTemp(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Relay.CAFile != "/etc/ssl/corp.pem" {
		t.Fatalf("ca_file = %q, want the expanded path", cfg.Relay.CAFile)
	}
}
