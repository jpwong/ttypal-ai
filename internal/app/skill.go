package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	ttypalRoot "gitlab.gz.cvte.cn/lubo/system/ttypal"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// SkillName is the directory name every agent harness uses for the ttypal
// skill. `ttypal skill install` writes it into the harness-agnostic
// ~/.agents/skills tree and links it into the harnesses that are already
// installed.
const SkillName = "ttypal"

const (
	skillFileName     = "SKILL.md"
	skillBackupName   = "SKILL.md.bak"
	skillManifestName = ".ttypal-skill.json"
	cskillsMetaName   = ".cskills-meta.json"
)

// skillManifest records what a previous install created, so `ttypal skill
// uninstall` and the desktop update check only touch files this tool owns.
type skillManifest struct {
	Version     string   `json:"version"`
	SHA256      string   `json:"sha256"`
	InstalledAt string   `json:"installed_at"`
	Links       []string `json:"links,omitempty"`
	Copies      []string `json:"copies,omitempty"`
}

// skillStatusResponse is the `ttypal skill status --json` document.
type skillStatusResponse struct {
	Installed   bool     `json:"installed"`
	Path        string   `json:"path"`
	Version     string   `json:"version"`
	SHA256      string   `json:"sha256"`
	LocalSHA256 string   `json:"local_sha256,omitempty"`
	UpToDate    bool     `json:"up_to_date"`
	ManagedBy   string   `json:"managed_by"` // ttypal, cskills, foreign or none
	Links       []string `json:"links,omitempty"`
	Copies      []string `json:"copies,omitempty"`
}

// skillInstallResponse is the `ttypal skill install --json` document.
type skillInstallResponse struct {
	Path     string   `json:"path"`
	Version  string   `json:"version"`
	SHA256   string   `json:"sha256"`
	Changed  bool     `json:"changed"`
	Links    []string `json:"links,omitempty"`
	Copies   []string `json:"copies,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// RunSkill implements `ttypal skill status|install|uninstall`.
//
// The skill ships inside the binary, so a CLI-only install gets the same
// version as `ttypal skill install` does from the desktop shell. A harness
// managed by the team skills registry (cskills) is overwritten on purpose: the
// binary that just ran is the authority for its own skill text.
func RunSkill(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printSkillUsage(stderr)
		return 2
	}
	command := args[0]
	if command == "help" || command == "-h" || command == "--help" {
		printSkillUsage(stdout)
		return 0
	}
	fs := flag.NewFlagSet("ttypal skill "+command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	dir := fs.String("dir", "", "skill directory (default: ~/.agents/skills/ttypal)")
	force := fs.Bool("force", false, "uninstall even when SKILL.md was edited locally")
	var harnesses stringList
	fs.Var(&harnesses, "harness", "replace harness detection with this skills directory (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	canonical := strings.TrimSpace(*dir)
	if canonical == "" {
		canonical = defaultSkillDir()
	}
	targets := []string(harnesses)
	if len(targets) == 0 {
		targets = defaultHarnessDirs()
	}
	doc := []byte(ttypalRoot.SkillMarkdown)

	switch command {
	case "status":
		res := skillStatusAt(canonical, targets, doc)
		if *asJSON {
			return encodeJSON(stdout, stderr, "skill status", res)
		}
		printSkillStatus(stdout, res)
		return 0
	case "install":
		res, err := installSkillAt(canonical, targets, doc)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal skill install: %v\n", err)
			return 1
		}
		if *asJSON {
			return encodeJSON(stdout, stderr, "skill install", res)
		}
		printSkillInstall(stdout, res)
		return 0
	case "uninstall":
		res, err := uninstallSkillAt(canonical, doc, *force)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal skill uninstall: %v\n", err)
			return 1
		}
		if *asJSON {
			return encodeJSON(stdout, stderr, "skill uninstall", res)
		}
		fmt.Fprintf(stdout, "ttypal skill: removed %s\n", res.Path)
		return 0
	default:
		fmt.Fprintf(stderr, "ttypal skill: unknown command %q\n", command)
		printSkillUsage(stderr)
		return 2
	}
}

func printSkillUsage(w io.Writer) {
	fmt.Fprint(w, `usage: ttypal skill status|install|uninstall [flags]

  status      show the installed skill, its manager and whether it is current
  install     write the embedded skill and link the detected agent harnesses
  uninstall   remove the files this tool created

flags:
  --json              print the result as JSON
  --dir DIR           skill directory (default: ~/.agents/skills/ttypal)
  --harness DIR       replace harness detection with this skills directory
                      (repeatable)
  --force             uninstall even when SKILL.md was edited locally
`)
}

func encodeJSON(stdout, stderr io.Writer, what string, value any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		fmt.Fprintf(stderr, "ttypal %s: %v\n", what, err)
		return 1
	}
	return 0
}

// defaultSkillDir is the harness-agnostic location both cskills and this
// command use.
func defaultSkillDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".agents", "skills", SkillName)
}

// defaultHarnessDirs lists the per-harness skill directories. Only the ones
// whose parent directory already exists are touched: installing a skill must
// not create a config tree for a tool the user does not have.
func defaultHarnessDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	dirs := []string{
		filepath.Join(home, ".codex", "skills"),
		filepath.Join(home, ".claude", "skills"),
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "opencode", "skills"))
		}
	} else {
		dirs = append(dirs,
			filepath.Join(home, ".config", "opencode", "skills"),
			filepath.Join(home, ".gemini", "skills"),
			filepath.Join(home, ".cursor", "skills"),
		)
	}
	return dirs
}

func skillHash(doc []byte) string {
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:])
}

func fileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return skillHash(data), nil
}

func skillStatusAt(canonical string, harnesses []string, doc []byte) skillStatusResponse {
	res := skillStatusResponse{
		Version:   version.Version,
		SHA256:    skillHash(doc),
		ManagedBy: "none",
	}
	if canonical == "" {
		return res
	}
	res.Path = filepath.Join(canonical, skillFileName)
	local, err := fileHash(res.Path)
	if err == nil {
		res.Installed = true
		res.LocalSHA256 = local
		res.UpToDate = local == res.SHA256
	}
	manifest, manifestErr := readSkillManifest(canonical)
	if manifestErr == nil && manifest != nil && manifest.SHA256 == local {
		res.ManagedBy = "ttypal"
		res.Links = append(res.Links, manifest.Links...)
		res.Copies = append(res.Copies, manifest.Copies...)
	} else if res.Installed {
		if _, err := os.Stat(filepath.Join(canonical, cskillsMetaName)); err == nil {
			res.ManagedBy = "cskills"
		} else {
			res.ManagedBy = "foreign"
		}
	}
	// Report links even when another installer created them.
	for _, harness := range harnesses {
		link := filepath.Join(harness, SkillName)
		if resolvesTo(link, canonical) && !containsString(res.Links, link) {
			res.Links = append(res.Links, link)
		}
	}
	return res
}

func installSkillAt(canonical string, harnesses []string, doc []byte) (skillInstallResponse, error) {
	res := skillInstallResponse{
		Path:    filepath.Join(canonical, skillFileName),
		Version: version.Version,
		SHA256:  skillHash(doc),
	}
	if canonical == "" {
		return res, errors.New("cannot resolve the home directory")
	}
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		return res, err
	}
	changed, err := writeManagedFile(res.Path, doc)
	if err != nil {
		return res, err
	}
	res.Changed = changed
	if err := refreshCSkillsMeta(canonical, res.SHA256); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("could not update %s: %v", cskillsMetaName, err))
	}

	manifest := skillManifest{
		Version:     version.Version,
		SHA256:      res.SHA256,
		InstalledAt: time.Now().Format(time.RFC3339),
	}
	for _, harness := range harnesses {
		info, err := os.Stat(harness)
		if err != nil || !info.IsDir() {
			continue
		}
		link := filepath.Join(harness, SkillName)
		created, copyPath, warning := ensureHarnessLink(link, canonical, doc)
		if created {
			manifest.Links = append(manifest.Links, link)
			res.Links = append(res.Links, link)
		}
		if copyPath != "" {
			manifest.Copies = append(manifest.Copies, copyPath)
			res.Copies = append(res.Copies, copyPath)
		}
		if warning != "" {
			res.Warnings = append(res.Warnings, warning)
		}
	}
	previous, _ := readSkillManifest(canonical)
	if previous != nil {
		// Keep links from an earlier install too, so uninstall stays exact
		// when this run does not recreate them.
		manifest.Links = appendUnique(manifest.Links, previous.Links...)
		manifest.Copies = appendUnique(manifest.Copies, previous.Copies...)
	}
	if previous != nil && manifestUnchanged(*previous, manifest) {
		return res, nil
	}
	if err := writeSkillManifest(canonical, manifest); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("could not write %s: %v", skillManifestName, err))
	}
	return res, nil
}

// manifestUnchanged keeps a launch from rewriting state that is already
// correct; installed_at alone is not a reason to touch the file.
func manifestUnchanged(a, b skillManifest) bool {
	return a.Version == b.Version && a.SHA256 == b.SHA256 &&
		equalStrings(a.Links, b.Links) && equalStrings(a.Copies, b.Copies)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func uninstallSkillAt(canonical string, doc []byte, force bool) (skillInstallResponse, error) {
	res := skillInstallResponse{
		Path:    filepath.Join(canonical, skillFileName),
		Version: version.Version,
		SHA256:  skillHash(doc),
	}
	if canonical == "" {
		return res, errors.New("cannot resolve the home directory")
	}
	manifest, _ := readSkillManifest(canonical)
	if manifest == nil {
		manifest = &skillManifest{}
	}
	for _, link := range manifest.Links {
		if resolvesTo(link, canonical) {
			if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("could not remove %s: %v", link, err))
			}
		}
	}
	for _, copyDir := range manifest.Copies {
		path := filepath.Join(copyDir, skillFileName)
		if local, err := fileHash(path); err == nil && (local == skillHash(doc) || force) {
			if err := os.Remove(path); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("could not remove %s: %v", path, err))
				continue
			}
			// Remove the directory only when it is now empty.
			_ = os.Remove(copyDir)
		}
	}
	local, err := fileHash(res.Path)
	if err == nil && (local == skillHash(doc) || force) {
		if err := os.Remove(res.Path); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("could not remove %s: %v", res.Path, err))
			return res, nil
		}
		res.Changed = true
		// Put back the file this tool replaced on its first install.
		backup := filepath.Join(canonical, skillBackupName)
		if data, err := os.ReadFile(backup); err == nil {
			if err := writeFileAtomic(res.Path, data, 0o644); err == nil {
				_ = os.Remove(backup)
			}
		}
	}
	_ = os.Remove(filepath.Join(canonical, skillManifestName))
	_ = os.Remove(canonical)
	return res, nil
}

// ensureHarnessLink points harness/<name> at the canonical directory. A
// symlink is preferred; when the platform refuses one (Windows without the
// symlink privilege) the file is copied instead.
func ensureHarnessLink(link, canonical string, doc []byte) (created bool, copyDir, warning string) {
	info, err := os.Lstat(link)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.Symlink(canonical, link); err == nil {
			return true, "", ""
		}
		return copyHarness(link, doc)
	case err != nil:
		return false, "", fmt.Sprintf("could not inspect %s: %v", link, err)
	case info.Mode()&os.ModeSymlink != 0:
		if resolvesTo(link, canonical) {
			return false, "", ""
		}
		_ = os.Remove(link)
		if err := os.Symlink(canonical, link); err == nil {
			return true, "", ""
		}
		return copyHarness(link, doc)
	case info.IsDir():
		return copyHarness(link, doc)
	default:
		return false, "", fmt.Sprintf("%s exists and is not a directory or symlink", link)
	}
}

func copyHarness(dir string, doc []byte) (created bool, copyDir, warning string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, "", fmt.Sprintf("could not create %s: %v", dir, err)
	}
	path := filepath.Join(dir, skillFileName)
	if _, err := writeManagedFile(path, doc); err != nil {
		return false, "", fmt.Sprintf("could not write %s: %v", path, err)
	}
	if err := refreshCSkillsMeta(dir, skillHash(doc)); err != nil {
		return true, dir, fmt.Sprintf("could not update %s: %v", cskillsMetaName, err)
	}
	return true, dir, ""
}

// writeManagedFile writes doc when the file is missing or different, keeping
// one backup of the previous content.
func writeManagedFile(path string, doc []byte) (bool, error) {
	existing, err := os.ReadFile(path)
	if err == nil {
		if string(existing) == string(doc) {
			return false, nil
		}
		backup := filepath.Join(filepath.Dir(path), skillBackupName)
		if err := writeFileAtomic(backup, existing, 0o644); err != nil {
			return false, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, writeFileAtomic(path, doc, 0o644)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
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

func readSkillManifest(canonical string) (*skillManifest, error) {
	data, err := os.ReadFile(filepath.Join(canonical, skillManifestName))
	if err != nil {
		return nil, err
	}
	var manifest skillManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func writeSkillManifest(canonical string, manifest skillManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(canonical, skillManifestName), append(data, '\n'), 0o644)
}

// refreshCSkillsMeta keeps a skills-registry manifest consistent with the file
// this binary installed. Everything but fileHashes/updatedAt is preserved: the
// registry still owns versions, agents and link bookkeeping.
func refreshCSkillsMeta(dir, docSHA string) error {
	metaPath := filepath.Join(dir, cskillsMetaName)
	data, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		return err
	}
	hashes, ok := meta["fileHashes"].(map[string]any)
	if !ok {
		hashes = map[string]any{}
		meta["fileHashes"] = hashes
	}
	if current, ok := hashes[skillFileName].(string); ok && current == docSHA {
		return nil
	}
	hashes[skillFileName] = docSHA
	meta["updatedAt"] = time.Now().Format(time.RFC3339)
	out, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(metaPath, append(out, '\n'), 0o644)
}

func resolvesTo(link, canonical string) bool {
	target, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	resolved, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	want, err := filepath.Abs(canonical)
	if err != nil {
		return false
	}
	return filepath.Clean(resolved) == filepath.Clean(want)
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func appendUnique(list []string, values ...string) []string {
	for _, value := range values {
		if !containsString(list, value) {
			list = append(list, value)
		}
	}
	return list
}

func printSkillStatus(w io.Writer, res skillStatusResponse) {
	fmt.Fprintf(w, "ttypal skill %s\n", res.Version)
	if !res.Installed {
		fmt.Fprintf(w, "  state:  not installed (%s)\n", res.Path)
		return
	}
	state := "up to date"
	if !res.UpToDate {
		state = "out of date"
	}
	fmt.Fprintf(w, "  path:   %s\n", res.Path)
	fmt.Fprintf(w, "  state:  %s (managed by %s)\n", state, res.ManagedBy)
	for _, link := range res.Links {
		fmt.Fprintf(w, "  link:   %s\n", link)
	}
	for _, copyDir := range res.Copies {
		fmt.Fprintf(w, "  copy:   %s\n", filepath.Join(copyDir, skillFileName))
	}
}

func printSkillInstall(w io.Writer, res skillInstallResponse) {
	state := "unchanged"
	if res.Changed {
		state = "updated"
	}
	fmt.Fprintf(w, "ttypal skill: %s (%s, %s)\n", res.Path, res.Version, state)
	for _, link := range res.Links {
		fmt.Fprintf(w, "  link:   %s\n", link)
	}
	for _, copyDir := range res.Copies {
		fmt.Fprintf(w, "  copy:   %s\n", filepath.Join(copyDir, skillFileName))
	}
	for _, warning := range res.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", warning)
	}
}
