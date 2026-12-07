package launchui

import "testing"

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":                 "''",
		"/dev/ttyUSB1":     "/dev/ttyUSB1",
		"tester-01/sv15":   "tester-01/sv15",
		"ui demo":          "'ui demo'",
		"tok'en":           `'tok'\''en'`,
		"tls://relay:7443": "tls://relay:7443",
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWindowsQuote(t *testing.T) {
	cases := map[string]string{
		"":                `""`,
		"/dev/ttyUSB1":    "/dev/ttyUSB1",
		"ui demo":         `"ui demo"`,
		`C:\a b\port.txt`: `"C:\a b\port.txt"`,
	}
	for in, want := range cases {
		if got := windowsQuote(in); got != want {
			t.Errorf("windowsQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
