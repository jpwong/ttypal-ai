package app

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/go/internal/serial"
	"github.com/jpwong/ttypal-ai/go/internal/session"
)

type tuiDevice struct {
	mu  sync.Mutex
	buf []byte
}

func (d *tuiDevice) Write(p []byte) error {
	d.mu.Lock()
	d.buf = append(d.buf, p...)
	d.mu.Unlock()
	return nil
}
func (d *tuiDevice) PortName() string         { return "COM5" }
func (d *tuiDevice) Updates() <-chan struct{} { return nil }
func (d *tuiDevice) written() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.buf...)
}

func newTestTUI() (*tuiModel, *tuiDevice) {
	dev := &tuiDevice{}
	ring := ringbuf.New(64, "boot")
	sess := session.New(ring, dev, session.Options{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pub := newPublisher(context.Background(), nil, serial.DefaultConfig(), ring, sess, nil, "boot", "test", logger, false)
	return newTUIModel(sess, pub, nil, "COM5", 115200), dev
}

func typeRunes(m *tuiModel, s string) {
	for _, r := range s {
		m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestLogFocusSendsKeysDirectly(t *testing.T) {
	m, dev := newTestTUI()
	m.focusLog = true

	typeRunes(m, "ls")
	m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.handleKey(tea.KeyMsg{Type: tea.KeyBackspace})
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})

	want := "ls\t\r\x7f\x03"
	if got := string(dev.written()); got != want {
		t.Fatalf("written = %q, want %q", got, want)
	}
}

func TestClickInputLineSwitchesToEdit(t *testing.T) {
	m, dev := newTestTUI()
	m.width, m.height = 100, 20
	m.focusLog = true

	m.handleMouse(tea.MouseMsg{
		X:      1,
		Y:      m.height - 1,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
	})
	if m.focusLog {
		t.Fatal("clicking the input line should focus edit")
	}

	typeRunes(m, "echo hi")
	m.handleKey(tea.KeyMsg{Type: tea.KeyBackspace})
	typeRunes(m, "!")
	if len(dev.written()) != 0 {
		t.Fatalf("edit mode sent bytes early: %q", dev.written())
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if got := string(dev.written()); got != "echo h!\r" {
		t.Fatalf("written = %q", got)
	}
}

func TestClickLogAreaFocusesLog(t *testing.T) {
	m, _ := newTestTUI()
	m.width, m.height = 100, 20
	m.focusLog = false

	m.handleMouse(tea.MouseMsg{
		X:      1,
		Y:      1,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
	})
	if !m.focusLog {
		t.Fatal("clicking the log area should focus log")
	}
}

func TestCtrlGTogglesFocus(t *testing.T) {
	m, _ := newTestTUI()
	if m.focusLog {
		t.Fatal("edit should be the default focus")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	if !m.focusLog {
		t.Fatal("Ctrl-G should switch to log")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.focusLog {
		t.Fatal("Ctrl-G should switch back to edit")
	}
}

func TestMouseFocusButton(t *testing.T) {
	m, _ := newTestTUI()
	m.width, m.height = 120, 20
	m.focusLog = false

	_, buttons := m.toolbar()
	var target toolbarButton
	for _, b := range buttons {
		if b.action == "focus" {
			target = b
		}
	}
	if target.label == "" {
		t.Fatal("focus button not found")
	}
	m.handleMouse(tea.MouseMsg{
		X:      target.x + 1,
		Y:      m.logHeight() + 1,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
	})
	if !m.focusLog {
		t.Fatal("clicking [Focus edit] should switch to log")
	}
}

func TestEditTabDoesNotSend(t *testing.T) {
	m, dev := newTestTUI()
	m.focusLog = false
	typeRunes(m, "ls")
	m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	if len(dev.written()) != 0 {
		t.Fatalf("Tab in edit mode must not send: %q", dev.written())
	}
}

func TestLogFocusShowsCursorInLog(t *testing.T) {
	m, _ := newTestTUI()
	m.width, m.height = 80, 20
	m.focusLog = true
	m.current = "root@debian:/# "
	if got := m.View(); !strings.Contains(got, "root@debian:/# ▌") {
		t.Fatalf("log cursor missing:\n%s", got)
	}
}

func TestEditFocusShowsInputCursor(t *testing.T) {
	m, _ := newTestTUI()
	m.width, m.height = 80, 20
	m.focusLog = false
	m.input = []rune("ls")
	if got := m.View(); !strings.Contains(got, "编辑框 > ls▌") {
		t.Fatalf("input cursor missing:\n%s", got)
	}
}

func TestFeedHandlesCRLFAndANSI(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("a\r\n\x1b[31mb\x1b[0m\n"))
	if len(m.lines) != 2 || m.lines[0] != "a" || m.lines[1] != "b" {
		t.Fatalf("lines = %#v", m.lines)
	}
	if m.current != "" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHandlesBackspaceAndCR(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("abc\bX\rY"))
	if m.current != "Y" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHandlesTab(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("a\tb"))
	if m.current != "a    b" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHoldsIncompleteUTF8(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte{0xe4, 0xbd})
	if m.current != "" {
		t.Fatalf("current = %q", m.current)
	}
	m.feed([]byte{0xa0})
	if m.current != "你" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestTruncateLine(t *testing.T) {
	if got := truncateLine("abcdef", 3); got != "abc" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncateLine("ab", 3); got != "ab" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncateLine("abc", 0); got != "" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncateLine("中文abc", 4); got != "中文" {
		t.Fatalf("wide truncate = %q", got)
	}
}

func TestScrollClamped(t *testing.T) {
	m := &tuiModel{height: 10}
	m.lines = []string{"1", "2", "3"}
	m.scrollBy(100)
	if m.scroll < 0 {
		t.Fatalf("scroll = %d", m.scroll)
	}
	m.scrollBy(-100)
	if m.scroll != 0 {
		t.Fatalf("scroll = %d", m.scroll)
	}
}

func TestEditLineAcceptsSpace(t *testing.T) {
	m, dev := newTestTUI()

	// bubbletea reports a typed space as KeySpace, not KeyRunes.
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("uname")})
	m.handleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("-a")})
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})

	if got := string(dev.written()); got != "uname -a\r" {
		t.Fatalf("written = %q, want %q", got, "uname -a\r")
	}
}

func TestInvalidUTF8DoesNotFreezeTheView(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("boot ok\n"))
	m.feed([]byte("garbage\xffmore\n"))
	m.feed([]byte("hello world\n"))
	m.feed([]byte("still alive\n"))

	if len(m.lines) < 4 {
		t.Fatalf("view froze after an invalid byte: lines=%q pending=%d", m.lines, len(m.pending))
	}
	if len(m.pending) > 4 {
		t.Fatalf("pending grew to %d bytes", len(m.pending))
	}
	if m.lines[len(m.lines)-1] != "still alive" {
		t.Fatalf("last line = %q", m.lines[len(m.lines)-1])
	}
}

func TestSplitAnsiSequenceIsStripped(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("a\x1b[3"))
	m.feed([]byte("1mb\x1b[0m\n"))

	if len(m.lines) != 1 || m.lines[0] != "ab" {
		t.Fatalf("lines = %#v, want [ab]", m.lines)
	}
}

func TestToolbarHitTestingUsesDisplayWidth(t *testing.T) {
	m, _ := newTestTUI()
	m.width, m.height = 120, 20
	m.lines = []string{"one", "two"}

	toolbar, buttons := m.toolbar()
	visual := func(label string) int {
		idx := strings.Index(toolbar, label)
		if idx < 0 {
			t.Fatalf("label %q not in toolbar %q", label, toolbar)
		}
		return runewidth.StringWidth(toolbar[:idx])
	}
	for _, b := range buttons {
		if want := visual(b.label); b.x != want {
			t.Fatalf("button %q x = %d, rendered at column %d", b.label, b.x, want)
		}
	}

	// Clicking the first cell of [Clear] must clear, not toggle focus.
	clearX := visual("[Clear]")
	m.focusLog = false
	m.handleMouse(tea.MouseMsg{
		X: clearX, Y: m.logHeight() + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft,
	})
	if len(m.lines) != 0 {
		t.Fatalf("click on [Clear] did not clear: %v", m.lines)
	}

	// And the first cell of [Quit] must quit.
	quitX := visual("[Quit]")
	if _, cmd := m.handleMouse(tea.MouseMsg{
		X: quitX, Y: m.logHeight() + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft,
	}); cmd == nil {
		t.Fatal("click on [Quit] did not quit")
	}
}
