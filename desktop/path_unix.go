//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// exposeOnPath links the extracted binaries into the first writable directory
// on PATH, preferring ~/.local/bin. The shell itself always calls the managed
// copy by absolute path, so a failure here only costs the terminal shortcut.
func exposeOnPath(dir string, names []string) pathResult {
	var res pathResult
	target := pickPathDir(filepath.SplitList(os.Getenv("PATH")), dir)
	linked := false
	for _, name := range names {
		want := filepath.Join(dir, name)
		if found, err := exec.LookPath(name); err == nil && sameFile(found, want) {
			continue
		}
		if target == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s is not on PATH and no writable PATH directory was found", want))
			continue
		}
		link := filepath.Join(target, name)
		backup, err := replaceSymlink(want, link)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("could not add %s to PATH: %v", link, err))
			continue
		}
		if backup != "" {
			res.Notes = append(res.Notes, fmt.Sprintf("replaced an unmanaged %s; the old file is %s", link, backup))
		}
		linked = true
		res.Links = append(res.Links, link)
	}
	// A system ttypal earlier in PATH still wins in the user's terminal; say so
	// instead of leaving a silently shadowed link.
	if linked {
		if found, err := exec.LookPath(names[0]); err == nil && !sameFile(found, filepath.Join(dir, names[0])) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("PATH resolves %s to %s instead of %s; the desktop still uses its own copy", names[0], found, filepath.Join(dir, names[0])))
		}
	}
	return res
}

// pickPathDir returns the directory that will receive the links. Only
// directories already on PATH are considered; creating one would not help.
func pickPathDir(pathDirs []string, managed string) string {
	seen := map[string]bool{}
	var candidates []string
	for _, dir := range pathDirs {
		if dir == "" {
			continue
		}
		abs, err := filepath.Abs(dir)
		if err != nil || seen[abs] {
			continue
		}
		if managed != "" && samePath(abs, managed) {
			continue
		}
		seen[abs] = true
		candidates = append(candidates, abs)
	}
	if home, err := os.UserHomeDir(); err == nil {
		preferred := filepath.Join(home, ".local", "bin")
		if seen[preferred] && writableDir(preferred) {
			return preferred
		}
	}
	for _, dir := range candidates {
		if writableDir(dir) {
			return dir
		}
	}
	return ""
}

// sameFile reports whether two paths name the same file, following symlinks.
// LookPath returns the link in PATH, not the extracted binary it points at.
func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

func writableDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".ttypal-write*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// replaceSymlink points link at target. A symlink is replaced; an unmanaged
// regular file (an older manual install) is moved aside as <name>.bak so the
// user keeps a copy, and the backup path is returned.
func replaceSymlink(target, link string) (string, error) {
	info, err := os.Lstat(link)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", os.Symlink(target, link)
	case err != nil:
		return "", err
	case info.Mode()&os.ModeSymlink != 0:
		if resolved, err := filepath.EvalSymlinks(link); err == nil && samePath(resolved, target) {
			return "", nil
		}
		if err := os.Remove(link); err != nil {
			return "", err
		}
		return "", os.Symlink(target, link)
	case info.IsDir():
		return "", fmt.Errorf("%s is a directory", link)
	default:
		backup := link + ".bak"
		if err := os.Rename(link, backup); err != nil {
			return "", err
		}
		if err := os.Symlink(target, link); err != nil {
			return backup, err
		}
		return backup, nil
	}
}
