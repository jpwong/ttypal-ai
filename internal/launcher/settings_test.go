package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func containsPair(args []string, key, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == key && args[i+1] == value {
			return true
		}
	}
	return false
}

func hasArg(args []string, arg string) bool {
	for _, a := range args {
		if a == arg {
			return true
		}
	}
	return false
}

func TestArgsClient(t *testing.T) {
	s := DefaultSettings()
	s.Port = "/dev/ttyUSB1"
	s.Session = "board"
	s.Headless = true
	s.LastN = 4096
	s.Bridge = true
	s.BridgeRelay = "tls://relay:7443"
	s.BridgeDevice = "tester-01/sv15"
	s.BridgeToken = "secret-bridge"
	s.Share = "ro"

	args, env, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "client" {
		t.Fatalf("first arg = %q, want client", args[0])
	}
	for _, pair := range [][2]string{
		{"--port", "/dev/ttyUSB1"},
		{"--baud", "1500000"},
		{"--session", "board"},
		{"--last-n", "4096"},
		{"--bridge-relay", "tls://relay:7443"},
		{"--bridge-device", "tester-01/sv15"},
		{"--share", "ro"},
	} {
		if !containsPair(args, pair[0], pair[1]) {
			t.Errorf("missing %s %s in %v", pair[0], pair[1], args)
		}
	}
	for _, flag := range []string{"--headless", "--bridge"} {
		if !hasArg(args, flag) {
			t.Errorf("missing %s in %v", flag, args)
		}
	}
	if strings.Contains(strings.Join(args, " "), "secret-bridge") {
		t.Fatal("bridge token must not appear on the command line")
	}
	found := false
	for _, e := range env {
		if e == "TTYPAL_BRIDGE_TOKEN=secret-bridge" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bridge token not in env: %v", env)
	}
}

func TestArgsAttach(t *testing.T) {
	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachRelay = "tls://relay:7443"
	s.AttachDevice = "tester-01/sv15"
	s.AttachToken = "secret-remote"
	s.AttachMode = "ro"
	s.Headless = true

	args, env, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "attach" {
		t.Fatalf("first arg = %q, want attach", args[0])
	}
	if !containsPair(args, "--relay", "tls://relay:7443") ||
		!containsPair(args, "--device", "tester-01/sv15") ||
		!containsPair(args, "--mode", "ro") {
		t.Fatalf("unexpected args: %v", args)
	}
	if strings.Contains(strings.Join(args, " "), "secret-remote") {
		t.Fatal("attach token must not appear on the command line")
	}
	found := false
	for _, e := range env {
		if e == "TTYPAL_REMOTE_TOKEN=secret-remote" {
			found = true
		}
	}
	if !found {
		t.Fatalf("attach token not in env: %v", env)
	}
}

func TestValidateRejectsIncompleteConfig(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Settings)
	}{
		{"empty port", func(s *Settings) { s.Port = "" }},
		{"zero baud", func(s *Settings) { s.Baud = 0 }},
		{"bad duration", func(s *Settings) { s.Duration = "soon" }},
		{"bridge without relay", func(s *Settings) { s.Bridge = true }},
		{"attach without device", func(s *Settings) {
			s.Mode = "attach"
			s.AttachRelay = "tls://relay:7443"
		}},
		{"attach plain tcp", func(s *Settings) {
			s.Mode = "attach"
			s.AttachRelay = "relay:7443"
			s.AttachDevice = "dev"
			s.AttachToken = "t"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultSettings()
			tc.mut(&s)
			if err := s.Validate(); err == nil {
				t.Fatalf("Validate() = nil, want error for %s", tc.name)
			}
		})
	}
}

func TestEmptyTokensDoNotOverrideEnvironment(t *testing.T) {
	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachRelay = "tls://relay:7443"
	s.AttachDevice = "dev"
	_, env, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		if strings.HasPrefix(e, "TTYPAL_REMOTE_TOKEN=") {
			t.Fatalf("empty token must not inject %q", e)
		}
	}
}

func TestCommandWorksForIncompleteForm(t *testing.T) {
	s := DefaultSettings()
	s.Port = "" // Validate would reject this
	args, _ := s.Command()
	if len(args) == 0 || args[0] != "client" {
		t.Fatalf("Command() = %v, want a client command", args)
	}
}

// Explorer's "Copy as path" hands over a quoted path; passing the quotes on to
// the child made attach fail with a file-not-found error right after the UI
// closed.
func TestCopyAsPathQuotesAreTrimmed(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "relay-ca.pem")
	if err := os.WriteFile(ca, []byte("-----BEGIN CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachRelay = "tls://relay:7443"
	s.AttachDevice = "tester-01/ps25"
	s.AttachCA = `"` + ca + `"`
	s.LogDir = `  "` + dir + `"  `

	args, _, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPair(args, "--ca", ca) {
		t.Fatalf("args = %v, want --ca %s", args, ca)
	}
	if !containsPair(args, "--log-dir", dir) {
		t.Fatalf("args = %v, want --log-dir %s", args, dir)
	}
}

func TestValidateRejectsUnreadableCA(t *testing.T) {
	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachRelay = "tls://relay:7443"
	s.AttachDevice = "tester-01/ps25"

	s.AttachCA = filepath.Join(t.TempDir(), "missing.pem")
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() = nil, want an error for a missing CA file")
	}

	s.AttachCA = t.TempDir()
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() = nil, want an error for a CA directory")
	}
}
