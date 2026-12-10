package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRunDefaultsJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunDefaults([]string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var got defaultsResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	if got.LogDir == "" || got.LogDir != defaultLogDir() {
		t.Fatalf("log_dir = %q, want %q", got.LogDir, defaultLogDir())
	}
}

func TestRunDefaultsText(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunDefaults(nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != defaultLogDir() {
		t.Fatalf("output = %q, want %q", out.String(), defaultLogDir())
	}
}
