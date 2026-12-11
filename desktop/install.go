package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// installReport is what `ensureTools` did on this launch. Warnings are shown in
// the window only when they exist; a clean install stays silent.
type installReport struct {
	Dir      string
	Files    []string
	Links    []string
	Notes    []string
	Warnings []string
}

// pathResult is what exposeOnPath did on this launch. Notes describe a
// successful change the user does not need to act on; warnings need attention.
type pathResult struct {
	Links    []string
	Warnings []string
	Notes    []string
}

// ensureTools installs the embedded core and launcher into a per-user
// directory and exposes them on PATH. It is a no-op for development builds,
// which have no embedded payloads and keep using the binary next to the shell.
func ensureTools() *installReport {
	report := &installReport{Dir: managedBinDir()}
	if len(embeddedPayloads) == 0 || report.Dir == "" {
		return report
	}
	files, warnings, err := installPayloads(report.Dir, embeddedPayloads, readEmbeddedPayload)
	report.Files = files
	report.Warnings = append(report.Warnings, warnings...)
	if err != nil {
		report.Warnings = append(report.Warnings, fmt.Sprintf("could not install ttypal into %s: %v", report.Dir, err))
		return report
	}
	path := exposeOnPath(report.Dir, payloadNames(embeddedPayloads))
	report.Links = path.Links
	report.Notes = append(report.Notes, path.Notes...)
	report.Warnings = append(report.Warnings, path.Warnings...)
	return report
}

// installSkillSync installs the AI skill through the core, so the CLI and the
// shell share one implementation and the skill always matches the binary that
// is actually running.
func installSkillSync(core *Core) (string, []string) {
	if core == nil || !core.Has("skill-install") {
		return "", nil
	}
	out, errOut, err := core.run(30*time.Second, "skill", "install", "--json")
	if err != nil {
		msg := firstNonEmpty(errOut, out, err.Error())
		return "", []string{fmt.Sprintf("AI skill install failed: %s", msg)}
	}
	var res struct {
		Path     string   `json:"path"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return "", []string{fmt.Sprintf("AI skill install returned invalid JSON: %v", err)}
	}
	return res.Path, res.Warnings
}

// setupNotice turns install warnings into one line for the window banner. A
// clean install stays quiet.
func setupNotice(report *installReport, skillWarnings []string) string {
	var warnings []string
	if report != nil {
		warnings = append(warnings, report.Warnings...)
	}
	warnings = append(warnings, skillWarnings...)
	if len(warnings) == 0 {
		return ""
	}
	return "ttypal setup: " + strings.Join(warnings, "; ")
}

// installPayloads writes each payload when its content differs from what is on
// disk. A file that cannot be replaced because it is running (Windows) is kept
// and reported instead of failing the launch.
func installPayloads(dir string, payloads []corePayload, read func(corePayload) ([]byte, error)) ([]string, []string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	var files, warnings []string
	for _, payload := range payloads {
		target := filepath.Join(dir, payload.name)
		data, err := read(payload)
		if err != nil {
			return files, warnings, fmt.Errorf("%s: %w", payload.name, err)
		}
		want := hashBytes(data)
		if current, err := hashFile(target); err == nil && current == want {
			files = append(files, target)
			continue
		}
		if err := replaceFile(target, data, 0o755); err != nil {
			if _, statErr := os.Stat(target); statErr == nil {
				warnings = append(warnings, fmt.Sprintf("%s is running, keeping the previous copy until the next launch: %v", target, err))
				files = append(files, target)
				continue
			}
			return files, warnings, err
		}
		files = append(files, target)
	}
	return files, warnings, nil
}

func payloadNames(payloads []corePayload) []string {
	names := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		names = append(names, payload.name)
	}
	return names
}

// managedDataDir is the per-user data directory the release bundle owns.
func managedDataDir() string {
	switch runtime.GOOS {
	case "windows":
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "ttypal")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "ttypal")
		}
	default:
		if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
			return filepath.Join(dir, "ttypal")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "share", "ttypal")
		}
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "ttypal")
	}
	return ""
}

// managedBinDir holds the extracted core; the shell calls it by absolute path
// and never depends on PATH to find it.
func managedBinDir() string {
	dir := managedDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "bin")
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return hashBytes(data), nil
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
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
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func samePath(a, b string) bool {
	aa, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return filepath.Clean(strings.ToLower(aa)) == filepath.Clean(strings.ToLower(bb))
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return "unknown error"
}
