package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A paired profile carries the platform from its invite, so `ttypal bridge
// <profile>` must not fall back to the connection name when the profile has one.
func TestBridgePlatformPrecedence(t *testing.T) {
	dir := t.TempDir()
	connPath := filepath.Join(dir, "connections.toml")
	if err := os.WriteFile(connPath, []byte(`
default = "tester-abc"

[relays]
  [relays.tester-abc]
    url = "tls://relay.example:7443"

  [relays.bench-02]
    url = "tls://relay.example:7443"

[connections]
  [connections.tester-abc]
    relay = "tester-abc"
    token = "tester-token"
    platform = "huang-laptop"
  [connections.bench-02]
    relay = "bench-02"
    token = "bench-token"
    platform = "profile-platform"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "profile platform beats the connection name",
			args: []string{"tester-abc", "--endpoint", "sv15"},
			want: "(platform=huang-laptop endpoint=sv15",
		},
		{
			name: "explicit --platform wins",
			args: []string{"tester-abc", "--endpoint", "sv15", "--platform", "bench-01"},
			want: "(platform=bench-01 endpoint=sv15",
		},
		{
			name: "platform/endpoint argument wins",
			args: []string{"bench-02/sv16"},
			want: "(platform=bench-02 endpoint=sv16",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			args := append([]string{"--diagnose", "--connections", connPath}, tc.args...)
			if code := RunBridge(args, &out, &errOut); code != 0 {
				t.Fatalf("bridge exit = %d, stderr=%s", code, errOut.String())
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("diagnose output missing %q:\n%s", tc.want, out.String())
			}
		})
	}
}

// Invites minted before the platform field existed still bridge by connection
// name, so the legacy path has to keep working.
func TestBridgePlatformFallsBackToConnectionName(t *testing.T) {
	dir := t.TempDir()
	connPath := filepath.Join(dir, "connections.toml")
	if err := os.WriteFile(connPath, []byte(`
default = "lab-pc"

[relays]
  [relays.lab-pc]
    url = "tls://relay.example:7443"

[connections]
  [connections.lab-pc]
    relay = "lab-pc"
    token = "lab-token"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := RunBridge([]string{"--diagnose", "--connections", connPath, "lab-pc", "--endpoint", "sv15"}, &out, &errOut); code != 0 {
		t.Fatalf("bridge exit = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "(platform=lab-pc endpoint=sv15") {
		t.Fatalf("legacy profile should use the connection name:\n%s", out.String())
	}
}
