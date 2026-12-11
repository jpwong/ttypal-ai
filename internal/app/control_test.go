package app

import (
	"bytes"
	"flag"
	"reflect"
	"strings"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
)

// ctlTestFlags mirrors the flags RunCtl registers, including the boolean
// --insecure, so the reorder tests see the real value/bool split.
func ctlTestFlags() *flag.FlagSet {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, name := range []string{"session", "S", "socket", "api-token", "relay", "platform", "endpoint", "token", "ca"} {
		fs.String(name, "", "")
	}
	fs.Duration("timeout", 0, "")
	fs.Bool("insecure", false, "")
	return fs
}

func TestReorderCtlArgs(t *testing.T) {
	got := reorderCtlArgs([]string{
		"-S", "COM5", "bridge", "on",
		"--relay", "tls://x:1",
		"--platform", "lab-pc",
		"--endpoint", "sv15",
		"--token", "dev",
		"--insecure",
	}, ctlTestFlags())
	want := []string{
		"-S", "COM5",
		"--relay", "tls://x:1",
		"--platform", "lab-pc",
		"--endpoint", "sv15",
		"--token", "dev",
		"--insecure",
		"bridge", "on",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestReorderCtlEqualsForm(t *testing.T) {
	got := reorderCtlArgs([]string{"bridge", "on", "--relay=tls://x:1", "--platform=lab-pc", "--endpoint=sv15"}, ctlTestFlags())
	want := []string{"--relay=tls://x:1", "--platform=lab-pc", "--endpoint=sv15", "bridge", "on"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestRunSendRejectsOversizedCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunSend([]string{strings.Repeat("a", api.MaxSendBytes+1)}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	for _, want := range []string{"4097", "4096", "split"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr = %q, want it to mention %q", stderr.String(), want)
		}
	}

	// The check runs before any session lookup, so a command at the limit
	// proceeds to the (missing) session instead of failing on size. The
	// explicit name keeps the test away from live sessions on this machine.
	stdout.Reset()
	stderr.Reset()
	code = RunSend([]string{"-S", "__ttypal_test_missing__", strings.Repeat("a", api.MaxSendBytes)}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (missing session), stderr = %q", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "over the") {
		t.Fatalf("at-limit command was rejected: %q", stderr.String())
	}
}
