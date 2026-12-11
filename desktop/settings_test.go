package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func isolateConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
}

func TestSettingsRoundTrip(t *testing.T) {
	isolateConfig(t)
	svc := &SettingsService{}
	if got := svc.Load(); len(got) != 0 {
		t.Fatalf("Load on empty dir = %v", got)
	}

	want := map[string]any{
		"port":  "/dev/ttyUSB0",
		"baud":  float64(115200),
		"write": true,
	}
	if err := svc.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got := svc.Load()
	if got["port"] != "/dev/ttyUSB0" || got["write"] != true {
		t.Fatalf("Load = %v", got)
	}
	if baud, _ := got["baud"].(float64); baud != 115200 {
		t.Fatalf("baud = %v", got["baud"])
	}

	path := desktopSettingsFile()
	if path == "" {
		t.Fatal("desktopSettingsFile is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestSettingsIgnoresCorruptFile(t *testing.T) {
	isolateConfig(t)
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "ttypal", "desktop.json")
	if runtime.GOOS == "windows" {
		path = filepath.Join(os.Getenv("APPDATA"), "ttypal", "desktop.json")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &SettingsService{}
	if got := svc.Load(); len(got) != 0 {
		t.Fatalf("Load on corrupt file = %v", got)
	}
}
