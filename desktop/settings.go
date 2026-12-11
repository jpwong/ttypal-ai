package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// SettingsService persists the launcher form, so a new tab (and the next
// launch) starts from the values the user last picked instead of template
// defaults. It is deliberately separate from the terminal launcher's
// launcher.json: the two forms do not share every field.
type SettingsService struct {
	mu sync.Mutex
}

// desktopSettingsFile is the per-user config file; empty when the platform
// gives us no config directory, in which case the shell simply forgets.
func desktopSettingsFile() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "ttypal", "desktop.json")
}

// Load returns the saved fields. A missing or unreadable file is not an error:
// the launcher just opens with its defaults.
func (s *SettingsService) Load() map[string]any {
	path := desktopSettingsFile()
	if path == "" {
		return map[string]any{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return map[string]any{}
	}
	return fields
}

// Save replaces the file atomically. The frontend debounces edits, so this is
// called at human speed, not per keystroke.
func (s *SettingsService) Save(fields map[string]any) error {
	if len(fields) > 128 {
		return errors.New("too many fields")
	}
	path := desktopSettingsFile()
	if path == "" {
		return errors.New("no user config directory")
	}
	data, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".desktop.json.tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}
