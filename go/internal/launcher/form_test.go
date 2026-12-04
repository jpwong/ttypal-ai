package launcher

import (
	"strings"
	"testing"
)

func setField(f *Form, key, value string) {
	for _, fl := range f.fields {
		if fl.key == key {
			fl.value = value
		}
	}
}

func fieldVisible(f *Form, key string) bool {
	for _, fl := range f.fields {
		if fl.key == key {
			return fl.visible
		}
	}
	return false
}

func TestBridgeFieldsVisibility(t *testing.T) {
	f := NewForm()
	f.setBool("bridge", false)
	f.refresh()
	if fieldVisible(f, "relay") {
		t.Fatal("relay must be hidden when bridge is off")
	}
	f.setBool("bridge", true)
	f.refresh()
	if !fieldVisible(f, "relay") || !fieldVisible(f, "token") {
		t.Fatal("bridge fields must be visible when bridge is on")
	}
}

func TestCurrentSettings(t *testing.T) {
	f := NewForm()
	setField(f, "port", "COM5")
	setField(f, "baud", "115200")
	f.setBool("bridge", true)
	f.refresh()
	setField(f, "relay", "tls://relay:7443")
	setField(f, "device", "tester-01/sv15")
	setField(f, "token", "secret")
	setField(f, "share", "ro")
	f.setBool("insecure", true)

	st := f.currentSettings()
	if st.Port != "COM5" || st.Baud != 115200 || !st.Bridge || st.Share != "ro" {
		t.Fatalf("settings = %+v", st)
	}
	if st.Relay != "tls://relay:7443" || st.Device != "tester-01/sv15" || st.Token != "secret" {
		t.Fatalf("bridge settings = %+v", st)
	}
	if err := st.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

func TestMoveFocusSkipsHiddenBridgeFields(t *testing.T) {
	f := NewForm()
	f.setBool("bridge", false)
	f.refresh()
	for i, fl := range f.visibleFields() {
		if fl.key == "bridge" {
			f.focus = i
		}
	}
	f.moveFocus(1)
	if got := f.focused(); got == nil || got.key != "start" {
		t.Fatalf("focus = %+v, want start", got)
	}
}

func TestFormLayoutMatchesView(t *testing.T) {
	f := NewForm()
	f.width = 100
	f.height = 30
	lines := strings.Split(f.View(), "\n")
	for _, fl := range f.visibleFields() {
		idx := -1
		for i := 3; i < len(lines); i++ {
			line := lines[i]
			if strings.Contains(line, fl.label) {
				idx = i
				break
			}
		}
		if idx != fl.y {
			t.Fatalf("field %s: layout y=%d rendered=%d", fl.key, fl.y, idx)
		}
	}
}
