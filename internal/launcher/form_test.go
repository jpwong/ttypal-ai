package launcher

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

// TestMain keeps the tests away from the developer's real launcher.json (which
// may hold a device token).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ttypal-launcher-test")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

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

	st, err := f.currentSettings()
	if err != nil {
		t.Fatalf("currentSettings: %v", err)
	}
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

func TestCurrentSettingsRejectsBadBaud(t *testing.T) {
	f := NewForm()
	setField(f, "baud", "1152000x")
	if _, err := f.currentSettings(); err == nil {
		t.Fatal("a non-numeric baud must be rejected, not silently turned into 1500000")
	}
	setField(f, "baud", "-5")
	if _, err := f.currentSettings(); err == nil {
		t.Fatal("a negative baud must be rejected")
	}
}

func TestCycleWrapsAtBothEnds(t *testing.T) {
	f := NewForm()
	fl := &field{key: "share", kind: kindSelect, options: []string{"rw", "ro"}, value: "rw"}
	f.cycle(fl, -1) // would be index -1 without normalisation
	if fl.value != "ro" {
		t.Fatalf("cycle(-1) at the first option = %q, want ro", fl.value)
	}
	f.cycle(fl, 1)
	if fl.value != "rw" {
		t.Fatalf("cycle(+1) at the last option = %q, want rw", fl.value)
	}
}

func TestTextFieldAcceptsSpaceAndMultibyteBackspace(t *testing.T) {
	f := NewForm()
	setField(f, "session", "")
	for i, fl := range f.fields {
		if fl.key == "session" {
			f.focus = i
		}
	}
	f.refresh()
	if got := f.focused(); got == nil || got.key != "session" {
		t.Fatalf("focus = %+v, want session", got)
	}

	// bubbletea delivers a typed space as KeySpace, not KeyRunes.
	f.handleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	f.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ab")})
	if got := f.value("session"); got != " ab" {
		t.Fatalf("session = %q, want %q", got, " ab")
	}

	f.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("中")})
	f.handleKey(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := f.value("session"); got != " ab" {
		t.Fatalf("backspace removed a whole rune? session = %q", got)
	}
	if !utf8.ValidString(f.value("session")) {
		t.Fatalf("session is not valid UTF-8: %q", f.value("session"))
	}
}

func TestMouseClickOnShortTerminalHitsTheRightField(t *testing.T) {
	f := NewForm()
	f.setBool("bridge", true)
	f.refresh()
	// A terminal shorter than the view makes bubbletea drop the top lines.
	f.width, f.height = 100, 8
	f.layout()

	total := f.viewLines()
	offset := total - f.height
	if offset <= 0 {
		t.Fatalf("test needs a view taller than the terminal: total=%d height=%d", total, f.height)
	}
	var quit *field
	for _, fl := range f.visibleFields() {
		if fl.key == "quit" {
			quit = fl
		}
	}
	if quit == nil {
		t.Fatal("quit field missing")
	}
	// Clicking the rendered row of "退出" must activate quit, not "启动 TUI".
	_, cmd := f.handleMouse(tea.MouseMsg{
		X: 2, Y: quit.y - offset, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft,
	})
	if cmd == nil {
		t.Fatal("click did not activate a button")
	}
	if f.focused() == nil || f.focused().key != "quit" {
		t.Fatalf("focus = %+v, want quit", f.focused())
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
