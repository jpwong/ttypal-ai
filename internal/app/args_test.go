package app

import (
	"flag"
	"reflect"
	"testing"
)

func TestReorderArgsMovesPositionalAfterFlags(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("endpoint", "", "")
	fs.String("connection", "", "")
	got := reorderArgs([]string{
		"lab-pc", "--endpoint", "sv15", "--connection", "lab-pc",
	}, fs)
	want := []string{"--endpoint", "sv15", "--connection", "lab-pc", "lab-pc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestReorderArgsKeepsEqualsForm(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("connection", "", "")
	got := reorderArgs([]string{"lab-pc/sv15", "--connection=lab-pc"}, fs)
	want := []string{"--connection=lab-pc", "lab-pc/sv15"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

// TestReorderArgsBoolFlagDoesNotSwallowNextFlag guards the desktop attach path:
// `--web-write --log-dir /path --log-timestamps=true` must keep /path as the
// log directory instead of leaving --log-timestamps=true as its value.
func TestReorderArgsBoolFlagDoesNotSwallowNextFlag(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.Bool("headless", false, "")
	fs.String("web", "", "")
	webWrite := fs.Bool("web-write", false, "")
	logDir := fs.String("log-dir", "", "")
	logStamps := fs.Bool("log-timestamps", true, "")

	args := reorderArgs([]string{
		"--headless", "--web", "127.0.0.1:0", "--web-write",
		"--log-dir", "/home/hjp/.local/state/ttypal/logs",
		"--log-timestamps=true",
	}, fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !*webWrite {
		t.Fatal("--web-write was not set")
	}
	if *logDir != "/home/hjp/.local/state/ttypal/logs" {
		t.Fatalf("log-dir = %q, want the path after --log-dir", *logDir)
	}
	if !*logStamps {
		t.Fatal("--log-timestamps=true was not parsed")
	}
	if rest := fs.Args(); len(rest) != 0 {
		t.Fatalf("unexpected positional args: %v", rest)
	}
}
