package relay

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeTomlFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const aliceCredential = `
[credentials.alice]
token = "alice-token"
[[credentials.alice.consume]]
platform = "lab-pc"
endpoints = ["*"]
mode = "ro"
`

const bobCredential = `
[credentials.bob]
token = "bob-token"
[[credentials.bob.publish]]
platform = "lab-pc"
endpoints = ["sv*"]
[[credentials.bob.consume]]
platform = "lab-pc"
endpoints = ["sv*"]
mode = "rw"
`

func TestLoadAuthMergesFileAndDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "tokens.toml")
	writeTomlFile(t, file, aliceCredential)
	credDir := filepath.Join(dir, "credentials.d")
	writeTomlFile(t, filepath.Join(credDir, "bob.toml"), bobCredential)

	tokens, warnings, err := LoadAuth(Auth{TokensFile: file, CredentialsDir: credDir})
	if err != nil {
		t.Fatalf("LoadAuth: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if len(tokens.Credentials) != 2 {
		t.Fatalf("credentials = %d, want 2", len(tokens.Credentials))
	}
	if name, _, ok := tokens.Auth("alice-token"); !ok || name != "alice" {
		t.Fatalf("alice token not resolved: %q %v", name, ok)
	}
	if name, _, ok := tokens.Auth("bob-token"); !ok || name != "bob" {
		t.Fatalf("bob token not resolved: %q %v", name, ok)
	}
}

func TestLoadAuthRequiresASource(t *testing.T) {
	if _, _, err := LoadAuth(Auth{}); err == nil || !strings.Contains(err.Error(), "no credential source") {
		t.Fatalf("err = %v, want no credential source", err)
	}
}

func TestLoadAuthAllowsEmptySources(t *testing.T) {
	dir := t.TempDir()
	tokens, _, err := LoadAuth(Auth{CredentialsDir: dir})
	if err != nil {
		t.Fatalf("LoadAuth: %v", err)
	}
	if len(tokens.Credentials) != 0 {
		t.Fatalf("credentials = %d, want 0", len(tokens.Credentials))
	}
}

func TestLoadAuthRejectsDuplicateName(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "tokens.toml")
	writeTomlFile(t, file, aliceCredential)
	credDir := filepath.Join(dir, "credentials.d")
	writeTomlFile(t, filepath.Join(credDir, "alice.toml"), strings.Replace(aliceCredential, "alice-token", "other-token", 1))

	_, _, err := LoadAuth(Auth{TokensFile: file, CredentialsDir: credDir})
	if err == nil || !strings.Contains(err.Error(), "defined in both") {
		t.Fatalf("err = %v, want duplicate name", err)
	}
}

func TestLoadAuthRejectsDuplicateToken(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "tokens.toml")
	writeTomlFile(t, file, aliceCredential)
	credDir := filepath.Join(dir, "credentials.d")
	writeTomlFile(t, filepath.Join(credDir, "bob.toml"), strings.Replace(bobCredential, "bob-token", "alice-token", 1))

	_, _, err := LoadAuth(Auth{TokensFile: file, CredentialsDir: credDir})
	if err == nil || !strings.Contains(err.Error(), "reuses the token") {
		t.Fatalf("err = %v, want duplicate token", err)
	}
}

func TestLoadCredentialsDirIgnoresTempAndDotfiles(t *testing.T) {
	dir := t.TempDir()
	writeTomlFile(t, filepath.Join(dir, "bob.toml"), bobCredential)
	writeTomlFile(t, filepath.Join(dir, ".bob.toml.tmp"), strings.Replace(bobCredential, "bob-token", "tmp-token", 1))
	writeTomlFile(t, filepath.Join(dir, "notes.txt"), "ignored")

	tokens, _, err := LoadCredentialsDir(dir)
	if err != nil {
		t.Fatalf("LoadCredentialsDir: %v", err)
	}
	if len(tokens.Credentials) != 1 {
		t.Fatalf("credentials = %d, want 1", len(tokens.Credentials))
	}
	if _, ok := tokens.Credentials["bob"]; !ok {
		t.Fatalf("bob missing: %+v", tokens.Credentials)
	}
}

func TestLoadCredentialsDirRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.toml")
	writeTomlFile(t, target, bobCredential)
	link := filepath.Join(dir, "bob.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, err := LoadCredentialsDir(dir); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err = %v, want symlink rejection", err)
	}
}

func TestLoadCredentialsDirWarnsOnMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose Unix permission bits")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "bob.toml")
	writeTomlFile(t, path, bobCredential)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, warnings, err := LoadCredentialsDir(dir)
	if err != nil {
		t.Fatalf("LoadCredentialsDir: %v", err)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "0600") || !strings.Contains(joined, "0700") {
		t.Fatalf("warnings = %v, want file 0600 and dir 0700 warnings", warnings)
	}
}

func TestConsumeWildcardPlatform(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reader.toml")
	writeTomlFile(t, path, `
[credentials.reader]
token = "reader-token"
[[credentials.reader.consume]]
platform = "*"
endpoints = ["*"]
mode = "rw"
`)
	toks, err := LoadTokens(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	reader, ok := toks.CredentialFor("reader")
	if !ok {
		t.Fatal("credential missing")
	}
	for _, platform := range []string{"lab-pc", "lab-mac", "any-platform"} {
		if !reader.CanConsume(platform, "sv15", "rw") {
			t.Fatalf("wildcard consume should allow %q", platform)
		}
		if !reader.CanSee(platform, "sv15") {
			t.Fatalf("wildcard consume should see %q", platform)
		}
	}
	if reader.CanPublish("lab-pc", "sv15") {
		t.Fatal("consume wildcard must not grant publish")
	}
}

func TestPublishRejectsWildcardPlatform(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publisher.toml")
	writeTomlFile(t, path, `
[credentials.publisher]
token = "publisher-token"
[[credentials.publisher.publish]]
platform = "*"
endpoints = ["*"]
`)
	_, err := LoadTokens(path)
	if err == nil {
		t.Fatal("publish with platform \"*\" should be rejected")
	}
	if !strings.Contains(err.Error(), "must not be") {
		t.Fatalf("unexpected error: %v", err)
	}
}
