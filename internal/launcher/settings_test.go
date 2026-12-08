package launcher

import (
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
	s.BridgeSession = "board"
	s.Headless = true
	s.LastN = 4096
	s.Bridge = true
	s.BridgeConnection = "tester"
	s.BridgePlatform = "tester-01"
	s.BridgeEndpoint = "ps25"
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
		{"--bridge-connection", "tester"},
		{"--bridge-platform", "tester-01"},
		{"--bridge-endpoint", "ps25"},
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
	if strings.Contains(strings.Join(args, " "), "secret") {
		t.Fatal("tokens must not appear on the command line")
	}
	if len(env) != 0 {
		t.Fatalf("connection profiles must not export token env: %v", env)
	}
}

func TestArgsAttach(t *testing.T) {
	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachConnection = "client"
	s.AttachPlatform = "tester-01"
	s.AttachEndpoint = "ps25"
	s.AttachMode = "ro"
	s.AttachSession = "board"
	s.Headless = true

	args, env, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "attach" {
		t.Fatalf("first arg = %q, want attach", args[0])
	}
	if !containsPair(args, "--session", "board") ||
		!containsPair(args, "--connection", "client") ||
		!containsPair(args, "--platform", "tester-01") ||
		!containsPair(args, "--endpoint", "ps25") ||
		!containsPair(args, "--mode", "ro") {
		t.Fatalf("unexpected args: %v", args)
	}
	if len(env) != 0 {
		t.Fatalf("connection profiles must not export token env: %v", env)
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
		{"bridge without connection", func(s *Settings) {
			s.Bridge = true
			s.BridgePlatform = "tester-01"
			s.BridgeEndpoint = "ps25"
		}},
		{"attach without connection", func(s *Settings) {
			s.Mode = "attach"
			s.AttachPlatform = "tester-01"
			s.AttachEndpoint = "ps25"
		}},
		{"attach without endpoint", func(s *Settings) {
			s.Mode = "attach"
			s.AttachConnection = "client"
			s.AttachPlatform = "tester-01"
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

func TestConnectionProfilesDoNotExportTokens(t *testing.T) {
	s := DefaultSettings()
	s.Mode = "attach"
	s.AttachConnection = "client"
	s.AttachPlatform = "tester-01"
	s.AttachEndpoint = "ps25"
	_, env, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		if strings.HasPrefix(e, "TTYPAL_") {
			t.Fatalf("connection profile must not inject %q", e)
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
// the child made the command line contain literal quotes.
func TestCopyAsPathQuotesAreTrimmed(t *testing.T) {
	dir := t.TempDir()
	s := DefaultSettings()
	s.Port = "/dev/ttyUSB1"
	s.LogDir = `  "` + dir + `"  `

	args, _, err := s.Args()
	if err != nil {
		t.Fatal(err)
	}
	if !containsPair(args, "--log-dir", dir) {
		t.Fatalf("args = %v, want --log-dir %s", args, dir)
	}
}

func TestSessionNamePerMode(t *testing.T) {
	s := DefaultSettings()
	s.Port = "/dev/ttyUSB1"
	if got := s.SessionName(); got != "_dev_ttyUSB1" {
		t.Fatalf("local default = %q", got)
	}
	s.LocalSession = "bench"
	if got := s.SessionName(); got != "bench" {
		t.Fatalf("local explicit = %q", got)
	}
	s.Mode = "attach"
	s.AttachPlatform = "tester-01"
	s.AttachEndpoint = "ps25"
	if got := s.SessionName(); got != "tester-01_ps25" {
		t.Fatalf("attach default = %q", got)
	}
	s.AttachSession = "remote"
	if got := s.SessionName(); got != "remote" {
		t.Fatalf("attach explicit = %q", got)
	}
	s.Mode = "client"
	s.Bridge = true
	s.BridgeSession = "publish"
	if got := s.SessionName(); got != "publish" {
		t.Fatalf("bridge explicit = %q", got)
	}
}
