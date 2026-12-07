package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// RunLauncher hands `ttypal launch` to the standalone launcher binary, which is
// the only program that links the TUI toolkit. Keeping the UI out of this
// binary avoids its terminal setup and startup cost for every other command.
func RunLauncher(args []string, stdout, stderr io.Writer) int {
	path, err := siblingBinary("ttypal-launcher")
	if err != nil {
		fmt.Fprintf(stderr, "ttypal launch: %v\n", err)
		fmt.Fprintln(stderr, "ttypal launch: run ttypal-launcher directly or install it next to ttypal")
		return 1
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "ttypal launch: %v\n", err)
		return 1
	}
	return 0
}

// siblingBinary looks next to the running executable first, then in PATH.
func siblingBinary(name string) (string, error) {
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
		return "", fmt.Errorf("%s not found", name)
	}
	return path, nil
}
