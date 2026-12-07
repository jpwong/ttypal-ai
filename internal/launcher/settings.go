package launcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Settings is the launcher form, persisted between runs.
type Settings struct {
	Port          string `json:"port"`
	Baud          int    `json:"baud"`
	Mode          string `json:"mode"` // tui | raw | follow
	Session       string `json:"session,omitempty"`
	Bridge        bool   `json:"bridge"`
	BridgeOnStart bool   `json:"bridge_on_start"`
	Relay         string `json:"relay"`
	Device        string `json:"device"`
	Token         string `json:"token"`
	CAFile        string `json:"ca_file,omitempty"`
	Insecure      bool   `json:"insecure"`
	Share         string `json:"share"` // rw | ro
	LastN         uint64 `json:"last_n,omitempty"`
}

// DefaultSettings returns the form defaults.
func DefaultSettings() Settings {
	return Settings{
		Port:          "auto",
		Baud:          1500000,
		Mode:          "tui",
		Share:         "rw",
		BridgeOnStart: true,
	}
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
	if s.Port == "" {
		s.Port = "auto"
	}
	if s.Baud <= 0 {
		s.Baud = 1500000
	}
	if s.Mode == "" {
		s.Mode = "tui"
	}
	if s.Share == "" {
		s.Share = "rw"
	}
	return s, nil
}

// SaveSettings persists the form with owner-only permissions. POSIX modes do
// not apply on Windows, where the file inherits %APPDATA% ACLs, so the token
// stored here is only as protected as the user profile.
func SaveSettings(s Settings) error {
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

// Validate checks the fields needed to start a session.
func (s Settings) Validate() error {
	if strings.TrimSpace(s.Port) == "" {
		return fmt.Errorf("串口不能为空")
	}
	if s.Baud <= 0 {
		return fmt.Errorf("波特率必须大于 0")
	}
	switch s.Mode {
	case "tui", "raw", "follow":
	default:
		return fmt.Errorf("未知模式 %q", s.Mode)
	}
	if s.Bridge {
		if strings.TrimSpace(s.Relay) == "" || strings.TrimSpace(s.Device) == "" || strings.TrimSpace(s.Token) == "" {
			return fmt.Errorf("开启 bridge 需要 relay、device 和 token")
		}
		if !strings.HasPrefix(s.Relay, "tls://") {
			return fmt.Errorf("relay 必须以 tls:// 开头")
		}
		if s.Share != "rw" && s.Share != "ro" {
			return fmt.Errorf("share 必须是 rw 或 ro")
		}
	}
	return nil
}
