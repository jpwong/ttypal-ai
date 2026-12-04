package app

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"github.com/jpwong/ttypal-ai/go/internal/session"
)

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
	_, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}

var ansiRE = regexp.MustCompile(`\x1b(?:\[[0-9;:?]*[ -/]*[@-~]|\][^\x07\x1b]*?(?:\x07|\x1b\\))`)

type eventMsg session.Event
type doneMsg struct{}
type tickMsg time.Time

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

	scroll   int
	lost     uint64
	status   string
	statusAt time.Time
}

func newTUIModel(sess *session.Session, pub *publisher, sub *session.Subscriber, port string, baud int) *tuiModel {
	return &tuiModel{
		sess:    sess,
		pub:     pub,
		sub:     sub,
		port:    port,
		baud:    baud,
		histIdx: 0,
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
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *tuiModel) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "ctrl+c", "ctrl+q":
		return m, tea.Quit
	case "enter":
		cmd := strings.TrimSpace(string(m.input))
		if cmd != "" {
			m.history = append(m.history, cmd)
			m.histIdx = len(m.history)
			m.appendLocal("> " + cmd)
			_ = m.sess.Write([]byte(string(m.input) + "\r"))
		}
		m.input = nil
		m.scroll = 0
	case "backspace":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	case "ctrl+u":
		m.input = nil
	case "f2", "ctrl+b", "alt+b":
		m.toggleBridge()
	case "f3", "ctrl+t", "alt+s":
		m.toggleShare()
	case "pgup":
		m.scrollBy(m.logHeight() / 2)
	case "pgdown":
		m.scrollBy(-m.logHeight() / 2)
	case "home":
		m.scroll = len(m.lines) + 1
	case "end":
		m.scroll = 0
	case "up":
		if len(m.history) > 0 && m.histIdx > 0 {
			m.histIdx--
			m.input = []rune(m.history[m.histIdx])
		}
	case "down":
		if m.histIdx < len(m.history)-1 {
			m.histIdx++
			m.input = []rune(m.history[m.histIdx])
		} else {
			m.histIdx = len(m.history)
			m.input = nil
		}
	case "ctrl+l":
		m.lines = nil
		m.current = ""
		m.scroll = 0
	default:
		if k.Type == tea.KeyRunes {
			for _, r := range k.Runes {
				if r >= 0x20 {
					m.input = append(m.input, r)
				}
			}
		}
	}
	return m, nil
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

	// Hold back an incomplete UTF-8 sequence at the end of the chunk.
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
	h -= 2 // status + input
	if h < 1 {
		h = 1
	}
	return h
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
		b.WriteString(truncateLine(all[i], w))
		b.WriteByte('\n')
	}
	for i := end - start; i < h; i++ {
		b.WriteByte('\n')
	}

	st := m.pub.Status()
	bridge := "OFF"
	if st.Enabled {
		bridge = "ON"
	} else if st.Relay == "" && st.DeviceID == "" {
		bridge = "N/C"
	}
	stats := m.sess.Stats()
	head := m.port
	if m.baud > 0 {
		head += fmt.Sprintf(" %d 8N1", m.baud)
	}
	status := fmt.Sprintf("%s | bridge %s | share %s | rx %d",
		head, bridge, m.pub.ShareMode(), stats.NextSeq)
	if m.lost > 0 {
		status += fmt.Sprintf(" | gap %d", m.lost)
	}
	if scroll > 0 {
		status += fmt.Sprintf(" | scroll %d", scroll)
	}
	hint := "  ^B bridge  ^T share  ^C quit"
	if w > len(status)+len(hint) {
		status += hint
	}
	if msg := m.statusText(); msg != "" {
		status += "  | " + msg
	}
	b.WriteString(truncateLine(status, w))
	b.WriteByte('\n')
	b.WriteString(truncateLine("> "+string(m.input)+"▌", w))
	return b.String()
}

func truncateLine(s string, w int) string {
	if w <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= w {
		return s
	}
	return string(runes[:w])
}
