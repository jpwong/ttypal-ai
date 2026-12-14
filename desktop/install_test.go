package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func payloadReader(data string) func(corePayload) ([]byte, error) {
	return func(corePayload) ([]byte, error) { return []byte(data), nil }
}

func TestInstallPayloadsSkipsUnchangedFile(t *testing.T) {
	dir := t.TempDir()
	payloads := []corePayload{{name: "ttypal"}}
	files, warnings, err := installPayloads(dir, payloads, payloadReader("core"))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("installPayloads: %v, warnings %v", err, warnings)
	}
	target := filepath.Join(dir, installedName("ttypal"))
	if len(files) != 1 || files[0] != target {
		t.Fatalf("files = %v", files)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no executable permission bit; Chmod only toggles read-only.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("mode = %v, want executable", info.Mode())
	}

	// Pin the timestamp: a second install must not rewrite the file.
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(target, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := installPayloads(dir, payloads, payloadReader("core")); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(stamp) {
		t.Fatalf("unchanged payload was rewritten (mtime %v)", info.ModTime())
	}
}

func TestInstallPayloadsKeepsFileThatCannotBeReplaced(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, installedName("ttypal"))
	// A non-empty directory cannot be replaced by a rename, which is how a
	// running Windows executable behaves.
	if err := os.MkdirAll(filepath.Join(target, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	files, warnings, err := installPayloads(dir, []corePayload{{name: "ttypal"}}, payloadReader("core"))
	if err != nil {
		t.Fatalf("installPayloads: %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one", warnings)
	}
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
}

func TestInstalledNameUsesExeSuffixOnWindows(t *testing.T) {
	want := "ttypal"
	if runtime.GOOS == "windows" {
		want = "ttypal.exe"
	}
	if got := installedName("ttypal"); got != want {
		t.Fatalf("installedName = %q, want %q", got, want)
	}
}

func TestRemoveLegacyName(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "ttypal")
	if err := os.WriteFile(legacy, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	removeLegacyName(dir, "ttypal")
	_, err := os.Stat(legacy)
	if runtime.GOOS == "windows" {
		if !os.IsNotExist(err) {
			t.Fatalf("legacy extensionless copy was not removed: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("non-Windows installs must keep %s: %v", legacy, err)
	}
}

func TestSetupNotice(t *testing.T) {
	if got := setupNotice(&installReport{}, nil); got != "" {
		t.Fatalf("clean install notice = %q", got)
	}
	got := setupNotice(&installReport{Warnings: []string{"no PATH"}}, []string{"no skill"})
	if !strings.Contains(got, "no PATH") || !strings.Contains(got, "no skill") {
		t.Fatalf("notice = %q", got)
	}
	if got := setupNotice(nil, nil); got != "" {
		t.Fatalf("nil report notice = %q", got)
	}
}
