package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
)

func TestRunPortsJSON(t *testing.T) {
	list := func() ([]serial.Info, error) {
		return []serial.Info{
			{Name: "/dev/ttyUSB3", IsUSB: true, VID: "1a86", PID: "7523", SerialNumber: "SN1", Product: "USB Serial"},
			{Name: "/dev/ttyS0"},
		}, nil
	}
	var out, errOut bytes.Buffer
	if code := runPorts([]string{"--json"}, &out, &errOut, list); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var rows []portRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(rows) != 2 || rows[0].Name != "/dev/ttyUSB3" || !rows[0].USB || rows[0].VID != "1a86" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[1].Name != "/dev/ttyS0" || rows[1].USB {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestRunPortsText(t *testing.T) {
	list := func() ([]serial.Info, error) {
		return []serial.Info{{Name: "COM5"}, {Name: "COM7"}}, nil
	}
	var out, errOut bytes.Buffer
	if code := runPorts(nil, &out, &errOut, list); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := strings.Fields(out.String()); len(got) != 2 || got[0] != "COM5" || got[1] != "COM7" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRunPortsEmptyListIsArray(t *testing.T) {
	var out, errOut bytes.Buffer
	list := func() ([]serial.Info, error) { return nil, nil }
	if code := runPorts([]string{"--json"}, &out, &errOut, list); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("output = %q, want []", out.String())
	}
}

func TestRunPortsError(t *testing.T) {
	var out, errOut bytes.Buffer
	list := func() ([]serial.Info, error) { return nil, errors.New("boom") }
	if code := runPorts([]string{"--json"}, &out, &errOut, list); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "boom") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}
