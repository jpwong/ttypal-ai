package launcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/logging"
)

// Settings is the launcher form, persisted between runs. It covers every flag
// the client and attach subcommands accept.
type Settings struct {
	// Mode selects the subcommand: "client" (local serial) or "attach"
	// (remote endpoint through a relay).
	Mode string `json:"mode"`

	// Local serial port.
	Port         string `json:"port"`
	Baud         int    `json:"baud"`
	VID          string `json:"vid,omitempty"`
	PID          string `json:"pid,omitempty"`
	SerialNumber string `json:"serial_number,omitempty"`

	// Per-mode session names. Empty means the default for that mode.
	LocalSession  string `json:"local_session,omitempty"`
	AttachSession string `json:"attach_session,omitempty"`
	BridgeSession string `json:"bridge_session,omitempty"`

	// Logging and API.
	LogDir        string `json:"log_dir,omitempty"`
	LogRotateMB   int    `json:"log_rotate_mb"`
	LogKeep       int    `json:"log_keep"`
	LogTimestamps bool   `json:"log_timestamps"`
	LogTimeFormat string `json:"log_time_format,omitempty"`
	LastN         uint64 `json:"last_n,omitempty"`
	NoAPI         bool   `json:"no_api,omitempty"`

	// Console.
	Headless bool   `json:"headless,omitempty"`
	Duration string `json:"duration,omitempty"`

	// Bridge publishing (client only).
	Bridge           bool   `json:"bridge"`
	BridgeConnection string `json:"bridge_connection,omitempty"`
	BridgePlatform   string `json:"bridge_platform,omitempty"`
	BridgeEndpoint   string `json:"bridge_endpoint,omitempty"`
	Share            string `json:"share"`

	// Remote attach.
	AttachConnection string `json:"attach_connection,omitempty"`
	AttachPlatform   string `json:"attach_platform,omitempty"`
	AttachEndpoint   string `json:"attach_endpoint,omitempty"`
	AttachMode       string `json:"attach_mode,omitempty"`
}

// SessionName returns the discovery name the client or attach process will use.
func (s Settings) SessionName() string {
	if s.Mode == "attach" {
		if name := strings.TrimSpace(s.AttachSession); name != "" {
			return name
		}
		return SanitizeName(s.AttachPlatform + "_" + s.AttachEndpoint)
	}
	if s.Bridge {
		if name := strings.TrimSpace(s.BridgeSession); name != "" {
			return name
		}
		return SanitizeName(s.Port)
	}
	if name := strings.TrimSpace(s.LocalSession); name != "" {
		return name
	}
	return SanitizeName(s.Port)
}

// SanitizeName maps a port or remote address to a session name.
func SanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "serial"
	}
	return b.String()
}

// DefaultSettings returns the form defaults.
func DefaultSettings() Settings {
	return Settings{
		Mode:          "client",
		Port:          "auto",
		Baud:          1500000,
		LogRotateMB:   10,
		LogKeep:       logging.DefaultMaxFiles,
		LogTimestamps: true,
		LogTimeFormat: logging.DefaultTimeFormat,
		Share:         "rw",
		AttachMode:    "rw",
	}
}

// cleanPath trims whitespace and the quotes Explorer's "Copy as path" adds, so
// a pasted "C:\dir\ca.pem" is not passed to the child as a literal quote.
func cleanPath(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// normalizePaths cleans the path fields so the form, the saved file and the
// command line all agree on one spelling.
func (s *Settings) normalizePaths() {
	s.LogDir = cleanPath(s.LogDir)
}

// SettingsPath returns the per-user launcher settings file.
func SettingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ttypal", "launcher.json"), nil
}

// LoadSettings reads the saved settings or returns defaults. A corrupt file is
// reported so the user knows their settings were not applied.
func LoadSettings() (Settings, error) {
	s := DefaultSettings()
	path, err := SettingsPath()
	if err != nil {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, nil
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return DefaultSettings(), fmt.Errorf("launcher: %s is corrupt: %w", path, err)
	}
	if s.Mode != "attach" {
		s.Mode = "client"
	}
	if s.Port == "" {
		s.Port = "auto"
	}
	if s.Baud <= 0 {
		s.Baud = 1500000
	}
	if s.Share != "ro" {
		s.Share = "rw"
	}
	if s.AttachMode != "ro" {
		s.AttachMode = "rw"
	}
	s.normalizePaths()
	return s, nil
}

// SaveSettings persists the form with owner-only permissions. POSIX modes do
// not apply on Windows, where the file inherits %APPDATA% ACLs, so the token
// stored here is only as protected as the user profile.
func SaveSettings(s Settings) error {
	s.normalizePaths()
	path, err := SettingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("launcher: create config dir: %w", err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// Validate checks the fields needed to start the selected mode.
func (s Settings) Validate() error {
	s.normalizePaths()
	if s.LogRotateMB < 0 {
		return fmt.Errorf("日志轮转大小不能为负数")
	}
	if s.LogKeep < 0 {
		return fmt.Errorf("日志保留份数不能为负数")
	}
	if s.Duration != "" {
		d, err := time.ParseDuration(s.Duration)
		if err != nil || d <= 0 {
			return fmt.Errorf("运行时长格式无效（示例 30s、10m、2h）")
		}
	}
	switch s.Mode {
	case "attach":
		if strings.TrimSpace(s.AttachConnection) == "" {
			return fmt.Errorf("先到“配对”页导入邀请码，并选择连接档案")
		}
		if strings.TrimSpace(s.AttachPlatform) == "" {
			return fmt.Errorf("远程平台 ID 不能为空")
		}
		if strings.TrimSpace(s.AttachEndpoint) == "" {
			return fmt.Errorf("远程 endpoint 不能为空")
		}
		if s.AttachMode != "rw" && s.AttachMode != "ro" {
			return fmt.Errorf("远程模式必须是 rw 或 ro")
		}
	case "client":
		if s.Baud <= 0 {
			return fmt.Errorf("波特率必须大于 0")
		}
		if strings.TrimSpace(s.Port) == "" {
			return fmt.Errorf("串口不能为空")
		}
	default:
		return fmt.Errorf("未知启动模式 %q", s.Mode)
	}
	if s.Bridge {
		if strings.TrimSpace(s.BridgeConnection) == "" {
			return fmt.Errorf("bridge 需要选择连接档案（先到“配对”页导入邀请码）")
		}
		if strings.TrimSpace(s.BridgePlatform) == "" {
			return fmt.Errorf("bridge 需要平台 ID")
		}
		if strings.TrimSpace(s.BridgeEndpoint) == "" {
			return fmt.Errorf("bridge 需要 endpoint ID")
		}
		if s.Share != "rw" && s.Share != "ro" {
			return fmt.Errorf("分享模式必须是 rw 或 ro")
		}
	}
	return nil
}

// Args builds the argv for the client binary (after the binary name). Tokens
// live in connections.toml and are never placed on the command line.
func (s Settings) Args() ([]string, []string, error) {
	if err := s.Validate(); err != nil {
		return nil, nil, err
	}
	args, env := s.Command()
	return args, env, nil
}

// Command is Args without validation, used by the launcher's command preview
// while the form is still incomplete.
func (s Settings) Command() ([]string, []string) {
	var args []string
	if s.Mode == "attach" {
		args = append(args,
			"attach",
			"--connection", strings.TrimSpace(s.AttachConnection),
			"--platform", strings.TrimSpace(s.AttachPlatform),
			"--endpoint", strings.TrimSpace(s.AttachEndpoint),
			"--mode", s.AttachMode,
		)
	} else {
		args = append(args,
			"client",
			"--port", strings.TrimSpace(s.Port),
			"--baud", strconv.Itoa(s.Baud),
		)
		if s.VID != "" {
			args = append(args, "--vid", s.VID)
		}
		if s.PID != "" {
			args = append(args, "--pid", s.PID)
		}
		if s.SerialNumber != "" {
			args = append(args, "--serial", s.SerialNumber)
		}
		if s.Bridge {
			args = append(args,
				"--bridge",
				"--bridge-connection", strings.TrimSpace(s.BridgeConnection),
				"--bridge-platform", strings.TrimSpace(s.BridgePlatform),
				"--bridge-endpoint", strings.TrimSpace(s.BridgeEndpoint),
				"--share", s.Share,
			)
		}
	}

	session := s.LocalSession
	if s.Mode == "attach" {
		session = s.AttachSession
	} else if s.Bridge {
		session = s.BridgeSession
	}
	if strings.TrimSpace(session) != "" {
		args = append(args, "--session", strings.TrimSpace(session))
	}
	if s.LogDir != "" {
		args = append(args, "--log-dir", cleanPath(s.LogDir))
	}
	args = append(args, "--log-rotate-mb", strconv.Itoa(s.LogRotateMB))
	args = append(args, "--log-keep", strconv.Itoa(s.LogKeep))
	if !s.LogTimestamps {
		args = append(args, "--log-timestamps=false")
	}
	if s.LogTimeFormat != "" && s.LogTimeFormat != logging.DefaultTimeFormat {
		args = append(args, "--log-time-format", s.LogTimeFormat)
	}
	if s.LastN > 0 {
		args = append(args, "--last-n", strconv.FormatUint(s.LastN, 10))
	}
	if s.Headless {
		args = append(args, "--headless")
	}
	if s.Duration != "" {
		args = append(args, "--duration", s.Duration)
	}
	if s.NoAPI {
		args = append(args, "--no-api")
	}
	return args, nil
}
