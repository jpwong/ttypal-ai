package launcher

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/jpwong/ttypal-ai/go/internal/serial"
)

// StartMsg asks the root model to start a session with these settings.
type StartMsg struct {
	Settings Settings
}

type fieldKind int

const (
	kindSelect fieldKind = iota
	kindText
	kindBool
	kindButton
)

type field struct {
	key     string
	label   string
	kind    fieldKind
	options []string
	value   string
	boolVal bool
	action  string
	visible bool
	y       int
}

// Form is the settings screen shown before the TUI starts.
type Form struct {
	fields   []*field
	focus    int
	settings Settings
	ports    []serial.Info
	err      string
	width    int
	height   int
}

// NewForm loads saved settings and detected serial ports.
func NewForm() *Form {
	s, loadErr := LoadSettings()
	ports, _ := serial.List()
	options := []string{"auto"}
	for _, p := range ports {
		options = append(options, p.Name)
	}
	// Only replace the saved port when it is gone; a deliberate "auto" must be
	// honoured, otherwise a renumbered COM can silently bind another board.
	if s.Port == "" || (!hasOption(options, s.Port) && s.Port != "auto") {
		if len(ports) > 0 {
			s.Port = ports[0].Name
		} else {
			s.Port = "auto"
		}
	}
	f := &Form{settings: s, ports: ports}
	if loadErr != nil {
		f.err = loadErr.Error()
	}
	f.fields = []*field{
		{key: "port", label: "串口", kind: kindSelect, options: options, value: s.Port},
		{key: "baud", label: "波特率", kind: kindText, value: strconv.Itoa(s.Baud)},
		{key: "session", label: "会话名", kind: kindText, value: s.Session},
		{key: "bridge", label: "Bridge", kind: kindBool, boolVal: s.Bridge},
		{key: "relay", label: "Relay", kind: kindText, value: s.Relay},
		{key: "device", label: "设备 ID", kind: kindText, value: s.Device},
		{key: "token", label: "设备 token", kind: kindText, value: s.Token},
		{key: "ca", label: "CA 文件", kind: kindText, value: s.CAFile},
		{key: "share", label: "分享模式", kind: kindSelect, options: []string{"rw", "ro"}, value: s.Share},
		{key: "insecure", label: "跳过证书校验", kind: kindBool, boolVal: s.Insecure},
		{key: "start", label: "启动 TUI", kind: kindButton, action: "start"},
		{key: "quit", label: "退出", kind: kindButton, action: "quit"},
	}
	f.refresh()
	return f
}

// Init implements tea.Model.
func (f *Form) Init() tea.Cmd { return nil }

// SetError shows a startup error under the form.
func (f *Form) SetError(msg string) { f.err = msg }

// Size returns the last known terminal size.
func (f *Form) Size() (int, int) { return f.width, f.height }

func (f *Form) refresh() {
	for _, fl := range f.fields {
		switch fl.key {
		case "relay", "device", "token", "ca", "share", "insecure":
			fl.visible = f.boolValue("bridge")
		default:
			fl.visible = true
		}
	}
	if f.focus >= len(f.visibleFields()) {
		f.focus = len(f.visibleFields()) - 1
	}
	if f.focus < 0 {
		f.focus = 0
	}
}

func (f *Form) visibleFields() []*field {
	out := make([]*field, 0, len(f.fields))
	for _, fl := range f.fields {
		if fl.visible {
			out = append(out, fl)
		}
	}
	return out
}

func (f *Form) focused() *field {
	vis := f.visibleFields()
	if f.focus < 0 || f.focus >= len(vis) {
		return nil
	}
	return vis[f.focus]
}

func (f *Form) moveFocus(delta int) {
	vis := f.visibleFields()
	if len(vis) == 0 {
		return
	}
	f.focus = (f.focus + delta + len(vis)) % len(vis)
	f.err = ""
}

func (f *Form) value(key string) string {
	for _, fl := range f.fields {
		if fl.key == key {
			return fl.value
		}
	}
	return ""
}

func (f *Form) boolValue(key string) bool {
	for _, fl := range f.fields {
		if fl.key == key {
			return fl.boolVal
		}
	}
	return false
}

func (f *Form) setBool(key string, v bool) {
	for _, fl := range f.fields {
		if fl.key == key {
			fl.boolVal = v
			return
		}
	}
}

// Update implements tea.Model.
func (f *Form) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		f.width, f.height = msg.Width, msg.Height
		return f, nil
	case tea.MouseMsg:
		return f.handleMouse(msg)
	case tea.KeyMsg:
		return f.handleKey(msg)
	}
	return f, nil
}

func (f *Form) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "ctrl+c", "esc", "alt+q":
		return f, tea.Quit
	case "up", "shift+tab":
		f.moveFocus(-1)
		return f, nil
	case "down", "tab":
		f.moveFocus(1)
		return f, nil
	}

	fl := f.focused()
	if fl == nil {
		return f, nil
	}

	switch fl.kind {
	case kindButton:
		switch k.String() {
		case "enter", " ":
			return f.activate(fl)
		}
	case kindBool:
		switch k.String() {
		case "enter", " ":
			fl.boolVal = !fl.boolVal
			f.refresh()
			return f, nil
		}
	case kindSelect:
		switch k.String() {
		case "left":
			f.cycle(fl, -1)
			return f, nil
		case "right", " ":
			f.cycle(fl, 1)
			return f, nil
		case "enter":
			f.moveFocus(1)
			return f, nil
		}
	case kindText:
		switch k.String() {
		case "backspace":
			// Remove one rune, not one byte: slicing bytes would split a
			// multi-byte character and corrupt the saved JSON.
			if r := []rune(fl.value); len(r) > 0 {
				fl.value = string(r[:len(r)-1])
			}
			return f, nil
		case "ctrl+u":
			fl.value = ""
			return f, nil
		case "enter":
			f.moveFocus(1)
			return f, nil
		}
		// bubbletea reports a typed space as KeySpace, not KeyRunes.
		if k.Type == tea.KeyRunes || k.Type == tea.KeySpace {
			if !k.Alt {
				for _, r := range k.Runes {
					if r >= 0x20 {
						fl.value += string(r)
					}
				}
			}
		}
	}
	return f, nil
}

func (f *Form) cycle(fl *field, delta int) {
	if len(fl.options) == 0 {
		return
	}
	idx := 0
	for i, o := range fl.options {
		if o == fl.value {
			idx = i
			break
		}
	}
	// Go's % keeps the sign of the dividend, so -1 % n is -1: normalise or the
	// index panics on the first option.
	n := len(fl.options)
	idx = ((idx+delta)%n + n) % n
	fl.value = fl.options[idx]
	if fl.key == "port" {
		f.err = ""
	}
}

func (f *Form) activate(fl *field) (tea.Model, tea.Cmd) {
	switch fl.action {
	case "quit":
		return f, tea.Quit
	case "start":
		st, err := f.currentSettings()
		if err != nil {
			f.err = err.Error()
			return f, nil
		}
		if err := st.Validate(); err != nil {
			f.err = err.Error()
			return f, nil
		}
		f.err = ""
		if err := SaveSettings(st); err != nil {
			// Silently losing the settings is worse than a visible warning.
			f.err = "保存设置失败: " + err.Error()
		}
		return f, func() tea.Msg { return StartMsg{Settings: st} }
	}
	return f, nil
}

func (f *Form) currentSettings() (Settings, error) {
	raw := strings.TrimSpace(f.value("baud"))
	baud, err := strconv.Atoi(raw)
	if err != nil {
		return Settings{}, fmt.Errorf("波特率 %q 不是数字", raw)
	}
	if baud <= 0 {
		return Settings{}, fmt.Errorf("波特率必须大于 0")
	}
	st := Settings{
		Port:          f.value("port"),
		Baud:          baud,
		Mode:          "tui",
		Session:       f.value("session"),
		Bridge:        f.boolValue("bridge"),
		BridgeOnStart: true,
		Relay:         f.value("relay"),
		Device:        f.value("device"),
		Token:         f.value("token"),
		CAFile:        f.value("ca"),
		Insecure:      f.boolValue("insecure"),
		Share:         f.value("share"),
	}
	if st.Port == "" {
		st.Port = "auto"
	}
	return st, nil
}

func (f *Form) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return f, nil
	}
	f.layout()
	// bubbletea drops lines from the top when the view is taller than the
	// terminal, so the click row has to be shifted by the same amount.
	offset := 0
	if f.height > 0 {
		if total := f.viewLines(); total > f.height {
			offset = total - f.height
		}
	}
	for i, fl := range f.visibleFields() {
		if msg.Y != fl.y-offset {
			continue
		}
		f.focus = i
		f.err = ""
		if fl.kind == kindButton {
			return f.activate(fl)
		}
		if fl.kind == kindBool {
			fl.boolVal = !fl.boolVal
			f.refresh()
		}
		return f, nil
	}
	return f, nil
}

func (f *Form) layout() {
	y := 3
	for _, fl := range f.visibleFields() {
		fl.y = y
		y++
	}
}

// viewLines is the number of lines View renders.
func (f *Form) viewLines() int {
	return 3 + len(f.visibleFields()) + 2
}

func (f *Form) View() string {
	f.layout()
	w := f.width
	if w <= 0 {
		w = 90
	}
	var b strings.Builder
	b.WriteString("\x1b[1m" + truncateDisplay("ttypal  本地串口会话", w) + "\x1b[0m\n")
	b.WriteString("\x1b[2m" + truncateDisplay("↑/↓ 选择字段   ←/→ 修改   Enter/空格 切换   Ctrl-C 退出", w) + "\x1b[0m\n\n")

	tokenFocused := f.focused() != nil && f.focused().key == "token"
	for _, fl := range f.visibleFields() {
		focused := fl == f.focused()
		line := truncateDisplay(renderField(fl, f.ports, tokenFocused), w)
		if focused {
			line = "\x1b[7m" + padDisplay(line, w) + "\x1b[0m"
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if f.err != "" {
		b.WriteString("\x1b[31m" + truncateDisplay(f.err, w) + "\x1b[0m\n")
	} else {
		b.WriteByte('\n')
	}
	b.WriteString("\x1b[2m" + truncateDisplay("配置会保存；启动后同一窗口进入 TUI。", w) + "\x1b[0m")
	return b.String()
}

func renderField(fl *field, ports []serial.Info, tokenFocused bool) string {
	indent := ""
	label := fl.label
	if fl.key == "relay" || fl.key == "device" || fl.key == "token" || fl.key == "ca" || fl.key == "share" || fl.key == "insecure" {
		indent = "  "
		label = "  " + label
	}
	padLabel := label + strings.Repeat(" ", max(0, 14-runewidth.StringWidth(label)))
	switch fl.kind {
	case kindSelect:
		hint := ""
		if fl.key == "port" {
			hint = portHint(fl.value, ports)
		}
		return indent + padLabel + "‹ " + fl.value + " ›" + hint
	case kindText:
		val := fl.value
		if fl.key == "token" && !tokenFocused && val != "" {
			val = strings.Repeat("•", len([]rune(val)))
		}
		return indent + padLabel + "[ " + val + " ]"
	case kindBool:
		state := "关"
		if fl.boolVal {
			state = "开"
		}
		return indent + padLabel + "[ " + state + " ]"
	case kindButton:
		return "  [ " + fl.label + " ]"
	}
	return ""
}

func portHint(name string, ports []serial.Info) string {
	if name == "auto" {
		return "  自动选择唯一匹配的 USB 串口（多个时请手选）"
	}
	for _, p := range ports {
		if p.Name == name {
			detail := p.Product
			if detail == "" {
				detail = "串口"
			}
			if p.VID != "" {
				detail += fmt.Sprintf(" (%s:%s)", p.VID, p.PID)
			}
			return "  " + detail
		}
	}
	return ""
}

func padDisplay(s string, w int) string {
	n := runewidth.StringWidth(s)
	if n >= w {
		return s
	}
	return s + strings.Repeat(" ", w-n)
}

func truncateDisplay(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return runewidth.Truncate(s, w, "")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func hasOption(options []string, value string) bool {
	for _, o := range options {
		if o == value {
			return true
		}
	}
	return false
}
