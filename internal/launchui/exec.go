package launchui

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// findClientBinary locates the ttypal CLI next to the launcher, then in PATH.
func findClientBinary() (string, error) {
	name := "ttypal"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), name)
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand, nil
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s not found next to the launcher or in PATH", name)
	}
	return path, nil
}

// execClient replaces the launcher with the client on POSIX and waits for it on
// Windows. It returns the process exit code.
func (u *UI) exec(stdout, stderr io.Writer) int {
	path, err := findClientBinary()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal-launcher: %v\n", err)
		return 1
	}
	env := append(os.Environ(), u.env...)
	code, err := execClient(path, u.argv, env)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal-launcher: %v\n", err)
		return 1
	}
	return code
}
