package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	ttypalRoot "gitlab.gz.cvte.cn/lubo/system/ttypal"
)

// skillFixture creates an isolated canonical directory plus two harness
// roots: one that looks installed and one that does not exist.
func skillFixture(t *testing.T) (canonical string, existing, missing string) {
	t.Helper()
	root := t.TempDir()
	canonical = filepath.Join(root, "agents", "skills", SkillName)
	existing = filepath.Join(root, "codex", "skills")
	missing = filepath.Join(root, "claude", "skills")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	return canonical, existing, missing
}

func runSkillJSON(t *testing.T, args ...string) map[string]any {
	t.Helper()
	var out, errOut bytes.Buffer
	code := RunSkill(append(args, "--json"), &out, &errOut)
	if code != 0 {
		t.Fatalf("RunSkill(%v) = %d: %s", args, code, errOut.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("RunSkill(%v) output is not JSON: %v: %s", args, err, out.String())
	}
	return doc
}

func TestSkillInstallCreatesCanonicalAndLinks(t *testing.T) {
	canonical, existing, missing := skillFixture(t)

	doc := runSkillJSON(t, "install", "--dir", canonical, "--harness", existing, "--harness", missing)
	if changed, _ := doc["changed"].(bool); !changed {
		t.Fatalf("first install reported unchanged: %v", doc)
	}
	data, err := os.ReadFile(filepath.Join(canonical, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "" {
		t.Fatal("SKILL.md is empty")
	}
	if _, err := os.Stat(filepath.Join(canonical, skillManifestName)); err != nil {
		t.Fatalf("manifest: %v", err)
	}

	link := filepath.Join(existing, SkillName)
	if !resolvesTo(link, canonical) {
		t.Fatalf("%s does not point at %s", link, canonical)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing harness directory was created: %v", err)
	}

	status := runSkillJSON(t, "status", "--dir", canonical, "--harness", existing, "--harness", missing)
	if ok, _ := status["up_to_date"].(bool); !ok {
		t.Fatalf("status = %v, want up_to_date", status)
	}
	if got, _ := status["managed_by"].(string); got != "ttypal" {
		t.Fatalf("managed_by = %q, want ttypal", got)
	}

	again := runSkillJSON(t, "install", "--dir", canonical, "--harness", existing, "--harness", missing)
	if changed, _ := again["changed"].(bool); changed {
		t.Fatalf("second install rewrote the file: %v", again)
	}
}

func TestSkillInstallOverwritesCSkillsCopy(t *testing.T) {
	canonical, existing, _ := skillFixture(t)
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	old := []byte("old skill text\n")
	if err := os.WriteFile(filepath.Join(canonical, "SKILL.md"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{
		"name":    SkillName,
		"version": "0.0.15",
		"fileHashes": map[string]any{
			"SKILL.md": skillHash(old),
		},
		"agents": []string{"codex"},
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(canonical, cskillsMetaName), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	status := runSkillJSON(t, "status", "--dir", canonical, "--harness", existing)
	if got, _ := status["managed_by"].(string); got != "cskills" {
		t.Fatalf("managed_by = %q, want cskills", got)
	}
	if ok, _ := status["up_to_date"].(bool); ok {
		t.Fatal("stale cskills copy reported up to date")
	}

	runSkillJSON(t, "install", "--dir", canonical, "--harness", existing)
	local, err := fileHash(filepath.Join(canonical, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if local != skillHash([]byte(ttypalRoot.SkillMarkdown)) {
		t.Fatalf("SKILL.md was not replaced: %s", local)
	}
	backup, err := os.ReadFile(filepath.Join(canonical, skillBackupName))
	if err != nil || string(backup) != string(old) {
		t.Fatalf("backup = %q, %v", backup, err)
	}

	raw, err = os.ReadFile(filepath.Join(canonical, cskillsMetaName))
	if err != nil {
		t.Fatal(err)
	}
	var updated map[string]any
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	if got, _ := updated["version"].(string); got != "0.0.15" {
		t.Fatalf("cskills version changed to %q", got)
	}
	hashes, _ := updated["fileHashes"].(map[string]any)
	if hashes["SKILL.md"] != local {
		t.Fatalf("fileHashes = %v, want %s", hashes, local)
	}
}

func TestSkillUninstallRemovesOnlyManagedFiles(t *testing.T) {
	canonical, existing, _ := skillFixture(t)
	runSkillJSON(t, "install", "--dir", canonical, "--harness", existing)

	doc := runSkillJSON(t, "uninstall", "--dir", canonical, "--harness", existing)
	if _, err := os.Stat(filepath.Join(canonical, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("SKILL.md survived uninstall: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(existing, SkillName)); !os.IsNotExist(err) {
		t.Fatalf("harness link survived uninstall: %v", err)
	}
	if links, _ := doc["links"].([]any); len(links) != 0 {
		t.Fatalf("uninstall links = %v", links)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("uninstall removed the harness directory: %v", err)
	}
}

func TestSkillInstallAdoptsForeignLink(t *testing.T) {
	canonical, existing, _ := skillFixture(t)
	other := filepath.Join(t.TempDir(), "other-skill")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(existing, SkillName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	runSkillJSON(t, "install", "--dir", canonical, "--harness", existing)
	if !resolvesTo(filepath.Join(existing, SkillName), canonical) {
		t.Fatal("install did not repoint the harness link")
	}
}

func TestSkillInstallSkipsUnchangedState(t *testing.T) {
	canonical, existing, _ := skillFixture(t)
	runSkillJSON(t, "install", "--dir", canonical, "--harness", existing)

	// Simulate a skills-registry sync that already recorded our hash.
	local, err := fileHash(filepath.Join(canonical, skillFileName))
	if err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{"version": "0.0.15", "fileHashes": map[string]any{"SKILL.md": local}}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	metaPath := filepath.Join(canonical, cskillsMetaName)
	if err := os.WriteFile(metaPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	stamp := time.Unix(1700000000, 0)
	for _, path := range []string{filepath.Join(canonical, skillManifestName), metaPath} {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}

	runSkillJSON(t, "install", "--dir", canonical, "--harness", existing)
	for _, path := range []string{filepath.Join(canonical, skillManifestName), metaPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(stamp) {
			t.Fatalf("%s was rewritten on an unchanged install", path)
		}
	}
}
