package app

import (
	"reflect"
	"testing"
)

func TestReorderCtlArgs(t *testing.T) {
	got := reorderCtlArgs([]string{
		"-S", "COM5", "bridge", "on",
		"--relay", "tls://x:1",
		"--device", "tester-01/sv15",
		"--token", "dev",
		"--insecure",
	})
	want := []string{
		"-S", "COM5",
		"--relay", "tls://x:1",
		"--device", "tester-01/sv15",
		"--token", "dev",
		"--insecure",
		"bridge", "on",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestReorderCtlEqualsForm(t *testing.T) {
	got := reorderCtlArgs([]string{"bridge", "on", "--relay=tls://x:1", "--device=d"})
	want := []string{"--relay=tls://x:1", "--device=d", "bridge", "on"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}
