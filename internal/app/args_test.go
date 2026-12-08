package app

import (
	"reflect"
	"testing"
)

func TestReorderArgsMovesPositionalAfterFlags(t *testing.T) {
	got := reorderArgs([]string{
		"lab-pc", "--endpoint", "sv15", "--connection", "lab-pc",
	}, map[string]bool{
		"-endpoint": true, "-connection": true,
	})
	want := []string{"--endpoint", "sv15", "--connection", "lab-pc", "lab-pc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestReorderArgsKeepsEqualsForm(t *testing.T) {
	got := reorderArgs([]string{"lab-pc/sv15", "--connection=lab-pc"}, map[string]bool{"-connection": true})
	want := []string{"--connection=lab-pc", "lab-pc/sv15"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}
