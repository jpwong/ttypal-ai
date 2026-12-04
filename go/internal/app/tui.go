package app

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
	"golang.org/x/term"

	"github.com/jpwong/ttypal-ai/go/internal/session"
)

var ansiRE = regexp.MustCompile(`\x1b(?:\[[0-9;:?]*[ -/]*[@-~]|\][^\x07\x1b]*?(?:\x07|\x1b\\))`)

func decideTUI(force, disable, raw bool) bool {
	if raw || disable {
		return false
	}
	if force {
		return true
	}
	return term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stdin.Fd()))
}

func runTUI(m *tuiModel) error {
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

type eventMsg session.Event
type doneMsg struct{}
type tickMsg time.Time

type toolbarButton struct {
	label  string
	x      int
	width  int
	action string
}

type tuiModel struct {
	sess *session.Session
	pub  *publisher
	sub  *session.Subscriber
	port string
	baud int

	width  int
	height int

	lines     []string
	current   string
	pending   []byte
	pendingCR bool

	input   []rune
	history []string
	histIdx int

	// focusLog=true: keys go straight to the device (Tab/readline works).
	// focusLog=false: keys edit the bottom line; Enter sends it.
	focusLog bool

	scroll   int
	lost     uint64
	status   string
	statusAt time.Time
}

func newTUIModel(sess *session.Session, pub *publisher, sub *session.Subscriber, port string, baud int) *tuiModel {
	return &tuiModel{
		sess:     sess,
		pub:      pub,
		sub:      sub,
		port:     port,
		baud:     baud,
		focusLog: false,
	}
}

func (m *tuiModel) Init() tea.Cmd {
	return tea.Batch(waitEvent(m.sub), tickCmd())
}

func waitEvent(sub *session.Subscriber) tea.Cmd {
	return func() tea.Msg {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				return doneMsg{}
			}
			return eventMsg(ev)
		case <-sub.Done():
			return doneMsg{}
		}
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case eventMsg:
		m.feed(msg.Data)
		m.lost += msg.Gap
		return m, waitEvent(m.sub)
	case doneMsg:
		return m, tea.Quit
	case tickMsg:
		return m, tickCmd()
	case tea.MouseMsg:
		return m.handleMouse(msg)
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *tuiModel) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "f10", "ctrl+]", "alt+q":
		return m, tea.Quit
	case "f2", "alt+b":
		m.toggleBridge()
		return m, nil
	case "f3", "alt+s":
		m.toggleShare()
		return m, nil
	case "ctrl+g":
		m.toggleFocus()
		return m, nil
	case "pgup":
		m.scrollBy(m.logHeight() / 2)
		return m, nil
	case "pgdown":
		m.scrollBy(-m.logHeight() / 2)
		return m, nil
	case "end":
		m.scroll = 0
		return m, nil
	}

	if m.focusLog {
		if b := keyBytes(k); len(b) > 0 {
			m.sendBytes(b)
		}
		return m, nil
	}
	return m.handleEditKey(k)
}

func (m *tuiModel) handleEditKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "enter":
		line := string(m.input)
		m.input = nil
		m.scroll = 0
		if strings.TrimSpace(line) != "" {
			m.history = append(m.history, line)
			m.histIdx = len(m.history)
			m.appendLocal("> " + line)
		}
		m.sendBytes([]byte(line + "\r"))
		return m, nil
	case "backspace":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
		return m, nil
	case "ctrl+c":
		m.input = nil
		m.sendBytes([]byte{0x03})
		return m, nil
	case "ctrl+u", "esc":
		m.input = nil
		return m, nil
	case "tab":
		m.setStatus("Tab 只在日志直通时发给设备：点日志区或按 Ctrl-G 切换")
		return m, nil
	case "up":
		if len(m.history) > 0 && m.histIdx > 0 {
			m.histIdx--
			m.input = []rune(m.history[m.histIdx])
		}
		return m, nil
	case "down":
		if m.histIdx < len(m.history)-1 {
			m.histIdx++
			m.input = []rune(m.history[m.histIdx])
		} else {
			m.histIdx = len(m.history)
			m.input = nil
		}
		return m, nil
	}
	if k.Type == tea.KeyRunes && !k.Alt {
		for _, r := range k.Runes {
			if r >= 0x20 {
				m.input = append(m.input, r)
			}
		}
	}
	return m, nil
}

func (m *tuiModel) toggleFocus() {
	m.focusLog = !m.focusLog
	if m.focusLog {
		m.scroll = 0
		m.setStatus("输入: 日志直通（Tab/readline 发给设备）")
	} else {
		m.setStatus("输入: 编辑框（Enter 发送）")
	}
}

var ctrlBytes = map[string]byte{
	"ctrl+a": 0x01, "ctrl+b": 0x02, "ctrl+c": 0x03, "ctrl+d": 0x04,
	"ctrl+e": 0x05, "ctrl+f": 0x06, "ctrl+g": 0x07, "ctrl+h": 0x08,
	"ctrl+i": 0x09, "ctrl+j": 0x0a, "ctrl+k": 0x0b, "ctrl+l": 0x0c,
	"ctrl+m": 0x0d, "ctrl+n": 0x0e, "ctrl+o": 0x0f, "ctrl+p": 0x10,
	"ctrl+q": 0x11, "ctrl+r": 0x12, "ctrl+s": 0x13, "ctrl+t": 0x14,
	"ctrl+u": 0x15, "ctrl+v": 0x16, "ctrl+w": 0x17, "ctrl+x": 0x18,
	"ctrl+y": 0x19, "ctrl+z": 0x1a, "ctrl+\\": 0x1c, "ctrl+]": 0x1d,
	"ctrl+^": 0x1e, "ctrl+_": 0x1f,
}

func keyBytes(k tea.KeyMsg) []byte {
	switch k.Type {
	case tea.KeyRunes:
		b := []byte(string(k.Runes))
		if k.Alt {
			b = append([]byte{0x1b}, b...)
		}
		return b
	case tea.KeySpace:
		return []byte(" ")
	case tea.KeyEnter:
		return []byte("\r")
	case tea.KeyTab:
		return []byte("\t")
	case tea.KeyShiftTab:
		return []byte("\x1b[Z")
	case tea.KeyBackspace:
		return []byte{0x7f}
	case tea.KeyEsc:
		return []byte{0x1b}
	case tea.KeyUp:
		return []byte("\x1b[A")
	case tea.KeyDown:
		return []byte("\x1b[B")
	case tea.KeyRight:
		return []byte("\x1b[C")
	case tea.KeyLeft:
		return []byte("\x1b[D")
	case tea.KeyHome:
		return []byte("\x1b[H")
	case tea.KeyEnd:
		return []byte("\x1b[F")
	case tea.KeyDelete:
		return []byte("\x1b[3~")
	case tea.KeyInsert:
		return []byte("\x1b[2~")
	}
	if b, ok := ctrlBytes[k.String()]; ok {
		return []byte{b}
	}
	return nil
}

func (m *tuiModel) sendBytes(b []byte) {
	if len(b) == 0 {
		return
	}
	m.scroll = 0
	if err := m.sess.Write(b); err != nil {
		m.setStatus("write: " + err.Error())
	}
}

func (m *tuiModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollBy(3)
		return m, nil
	case tea.MouseButtonWheelDown:
		m.scrollBy(-3)
		return m, nil
	}
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return m, nil
	}

	h := m.height
	if h <= 0 {
		h = 24
	}
	// Click the bottom line to edit; click the log area to talk to the device.
	if msg.Y == h-1 {
		m.focusLog = false
		m.setStatus("输入: 编辑框（Enter 发送）")
		return m, nil
	}
	if msg.Y < m.logHeight() {
		m.focusLog = true
		m.scroll = 0
		m.setStatus("输入: 日志直通（Tab/readline 发给设备）")
		return m, nil
	}
	if msg.Y != m.logHeight()+1 {
		return m, nil
	}
	_, buttons := m.toolbar()
	for _, b := range buttons {
		if msg.X < b.x || msg.X >= b.x+b.width {
			continue
		}
		switch b.action {
		case "bridge":
			m.toggleBridge()
		case "share":
			m.toggleShare()
		case "focus":
			m.toggleFocus()
		case "clear":
			m.lines = nil
			m.current = ""
			m.scroll = 0
		case "quit":
			return m, tea.Quit
		}
		return m, nil
	}
	return m, nil
}

func (m *tuiModel) toolbar() (string, []toolbarButton) {
	bridge := "OFF"
	st := m.pub.Status()
	if st.Enabled {
		bridge = "ON"
	} else if st.Relay == "" && st.DeviceID == "" {
		bridge = "N/C"
	}
	focus := "编辑"
	if m.focusLog {
		focus = "日志"
	}
	defs := []struct {
		label  string
		action string
	}{
		{"[Bridge " + bridge + "]", "bridge"},
		{"[Share " + m.pub.ShareMode() + "]", "share"},
		{"[焦点 " + focus + "]", "focus"},
		{"[Clear]", "clear"},
		{"[Quit]", "quit"},
	}

	var b strings.Builder
	buttons := make([]toolbarButton, 0, len(defs))
	x := 0
	for i, d := range defs {
		if i > 0 {
			b.WriteString("  ")
			x += 2
		}
		buttons = append(buttons, toolbarButton{label: d.label, x: x, width: len(d.label), action: d.action})
		b.WriteString(d.label)
		x += len(d.label)
	}
	return b.String(), buttons
}

func (m *tuiModel) toggleBridge() {
	st := m.pub.Status()
	if st.Relay == "" && st.DeviceID == "" {
		m.setStatus("bridge N/C: ttypal ctl bridge on --relay ... --device ... --token ...")
		return
	}
	if err := m.pub.SetEnabled(!st.Enabled); err != nil {
		m.setStatus("bridge: " + err.Error())
		return
	}
	if st.Enabled {
		m.setStatus("bridge OFF")
	} else {
		m.setStatus("bridge ON")
	}
}

func (m *tuiModel) toggleShare() {
	next := "ro"
	if m.pub.ShareMode() == "ro" {
		next = "rw"
	}
	if err := m.pub.SetShareMode(next); err != nil {
		m.setStatus("share: " + err.Error())
		return
	}
	m.setStatus("share " + next)
}

func (m *tuiModel) setStatus(s string) {
	m.status = s
	m.statusAt = time.Now()
}

func (m *tuiModel) statusText() string {
	if m.status == "" || time.Since(m.statusAt) > 4*time.Second {
		return ""
	}
	return m.status
}

func (m *tuiModel) feed(data []byte) {
	raw := append(m.pending, data...)
	m.pending = nil
	text := ansiRE.ReplaceAllString(string(raw), "")

	for len(text) > 0 && !utf8.ValidString(text) {
		idx := len(text) - 1
		for idx > 0 && !utf8.ValidString(text[:idx]) {
			idx--
		}
		m.pending = []byte(text[idx:])
		text = text[:idx]
	}
	for _, r := range text {
		m.handleRune(r)
	}
}

func (m *tuiModel) handleRune(r rune) {
	if m.pendingCR {
		m.pendingCR = false
		if r == '\n' {
			m.newline()
			return
		}
		m.current = ""
	}
	switch r {
	case '\n':
		m.newline()
	case '\r':
		m.pendingCR = true
	case '\b':
		runes := []rune(m.current)
		if len(runes) > 0 {
			m.current = string(runes[:len(runes)-1])
		}
	case '\t':
		m.current += "    "
	default:
		if r >= 0x20 && r != 0x7f {
			m.current += string(r)
			if len(m.current) > 8192 {
				m.current = m.current[len(m.current)-8192:]
			}
		}
	}
}

func (m *tuiModel) newline() {
	m.lines = append(m.lines, m.current)
	m.current = ""
	if m.scroll > 0 {
		m.scroll++
	}
	m.trimLines()
}

func (m *tuiModel) trimLines() {
	const maxLines = 5000
	if len(m.lines) > maxLines {
		m.lines = append([]string(nil), m.lines[len(m.lines)-maxLines:]...)
	}
}

func (m *tuiModel) appendLocal(s string) {
	m.lines = append(m.lines, s)
	if m.scroll > 0 {
		m.scroll++
	}
	m.trimLines()
}

func (m *tuiModel) logHeight() int {
	h := m.height
	if h <= 0 {
		h = 24
	}
	h -= 3 // status + toolbar + input
	if h < 1 {
		h = 1
	}
	return h
}

func (m *tuiModel) scrollBy(lines int) {
	m.scroll += lines
	if m.scroll < 0 {
		m.scroll = 0
	}
	max := len(m.lines) + 1 - m.logHeight()
	if max < 0 {
		max = 0
	}
	if m.scroll > max {
		m.scroll = max
	}
}

func (m *tuiModel) View() string {
	w := m.width
	if w <= 0 {
		w = 80
	}
	h := m.logHeight()

	all := make([]string, 0, len(m.lines)+1)
	all = append(all, m.lines...)
	if m.current != "" {
		all = append(all, m.current)
	}
	cursor := -1
	if m.focusLog && m.scroll == 0 {
		if len(all) == 0 || m.current == "" {
			all = append(all, "")
		}
		cursor = len(all) - 1
	}
	maxScroll := len(all) - h
	if maxScroll < 0 {
		maxScroll = 0
	}
	scroll := m.scroll
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	end := len(all) - scroll
	start := end - h
	if start < 0 {
		start = 0
	}

	var b strings.Builder
	for i := start; i < end; i++ {
		line := all[i]
		if i == cursor {
			line = truncateLine(line, w-1) + "▌"
		} else {
			line = truncateLine(line, w)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	for i := end - start; i < h; i++ {
		b.WriteByte('\n')
	}

	stats := m.sess.Stats()
	head := m.port
	if m.baud > 0 {
		head += fmt.Sprintf(" %d 8N1", m.baud)
	}
	focus := "编辑框"
	if m.focusLog {
		focus = "日志直通"
	}
	status := fmt.Sprintf("%s | rx %d | 输入: %s", head, stats.NextSeq, focus)
	if m.lost > 0 {
		status += fmt.Sprintf(" | gap %d", m.lost)
	}
	if scroll > 0 {
		status += fmt.Sprintf(" | scroll %d", scroll)
	}
	if msg := m.statusText(); msg != "" {
		status += "  | " + msg
	}
	b.WriteString(truncateLine(status, w))
	b.WriteByte('\n')

	toolbar, _ := m.toolbar()
	b.WriteString(truncateLine(toolbar, w))
	b.WriteByte('\n')

	line := ""
	if m.focusLog {
		line = "直通输入 ▶ 按键直接发送到设备（Tab/回车有效） | 点击这里或 Ctrl-G 切到编辑框"
	} else {
		line = "编辑框 > " + string(m.input) + "▌"
	}
	b.WriteString(truncateLine(line, w))
	return b.String()
}

func truncateLine(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return runewidth.Truncate(s, w, "")
}
