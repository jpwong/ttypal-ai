//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExposeOnPathLinksIntoWritableDirectory(t *testing.T) {
	managed := t.TempDir()
	for _, name := range []string{"ttypal", "ttypal-launcher"} {
		if err := os.WriteFile(filepath.Join(managed, name), []byte(name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pathDir := t.TempDir()
	t.Setenv("PATH", pathDir)

	res := exposeOnPath(managed, []string{"ttypal", "ttypal-launcher"})
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	if len(res.Links) != 2 {
		t.Fatalf("links = %v", res.Links)
	}
	for _, name := range []string{"ttypal", "ttypal-launcher"} {
		link := filepath.Join(pathDir, name)
		resolved, err := filepath.EvalSymlinks(link)
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		if !samePath(resolved, filepath.Join(managed, name)) {
			t.Fatalf("%s -> %s", link, resolved)
		}
	}
	found, err := exec.LookPath("ttypal")
	if err != nil || !sameFile(found, filepath.Join(managed, "ttypal")) {
		t.Fatalf("LookPath = %q, %v", found, err)
	}

	// A second launch must be a no-op, not a pile of warnings.
	res = exposeOnPath(managed, []string{"ttypal", "ttypal-launcher"})
	if len(res.Warnings) != 0 || len(res.Notes) != 0 || len(res.Links) != 0 {
		t.Fatalf("second launch: links %v, warnings %v, notes %v", res.Links, res.Warnings, res.Notes)
	}
}

func TestExposeOnPathReportsReadOnlyPATH(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	managed := t.TempDir()
	pathDir := t.TempDir()
	if err := os.Chmod(pathDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(pathDir, 0o755) })
	t.Setenv("PATH", pathDir)

	res := exposeOnPath(managed, []string{"ttypal"})
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "PATH") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestExposeOnPathReplacesUnmanagedFile(t *testing.T) {
	managed := t.TempDir()
	if err := os.WriteFile(filepath.Join(managed, "ttypal"), []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	pathDir := t.TempDir()
	manual := filepath.Join(pathDir, "ttypal")
	if err := os.WriteFile(manual, []byte("old manual install"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir)

	res := exposeOnPath(managed, []string{"ttypal"})
	if len(res.Links) != 1 {
		t.Fatalf("links = %v", res.Links)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none: replacing an old copy needs no action", res.Warnings)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], ".bak") {
		t.Fatalf("notes = %v, want a backup note", res.Notes)
	}
	backup, err := os.ReadFile(manual + ".bak")
	if err != nil || string(backup) != "old manual install" {
		t.Fatalf("backup = %q, %v", backup, err)
	}
	if !sameFile(manual, filepath.Join(managed, "ttypal")) {
		t.Fatal("PATH entry does not point at the managed copy")
	}
}
