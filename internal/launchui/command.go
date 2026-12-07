package launchui

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/rivo/tview"
)

var safeShellWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote quotes one argument for a POSIX shell. Values that need no quoting
// stay readable; everything else is single-quoted.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if safeShellWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// windowsQuote quotes an argument for cmd.exe / PowerShell.
func windowsQuote(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"&|<>^%") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func (u *UI) buildCommandView() *tview.TextView {
	view := tview.NewTextView().SetWrap(true).SetScrollable(true)
	view.SetBorder(true).SetTitle(" 当前命令（F7 复制） ")
	return view
}

// refreshCommandPreview rebuilds the command from the current widgets. It does
// not validate: an incomplete form still shows the line that would be run.
func (u *UI) refreshCommandPreview() {
	if u.cmdView == nil {
		return
	}
	s, verr := u.collect()
	argv, env := s.Command()

	quote := shellQuote
	exportPrefix := "export "
	if runtime.GOOS == "windows" {
		quote = windowsQuote
		exportPrefix = "set "
	}
	var b strings.Builder
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		fmt.Fprintf(&b, "%s%s=%s\n", exportPrefix, k, quote(v))
	}
	b.WriteString("ttypal")
	for _, a := range argv {
		b.WriteString(" ")
		b.WriteString(quote(a))
	}
	b.WriteString("\n")
	if verr != nil {
		fmt.Fprintf(&b, "\n# 配置尚不完整：%s\n", verr)
	}
	text := b.String()
	if text == u.cmdRaw {
		return
	}
	u.cmdRaw = text
	u.cmdView.SetText(text)
	u.cmdView.ScrollToBeginning()
}

func (u *UI) copyCommand() {
	u.refreshCommandPreview()
	tool, ok := copyText(u.cmdRaw)
	if !ok {
		u.setStatus("[red]复制失败：没有剪贴板工具，终端也不支持 OSC 52[-]")
		return
	}
	u.setStatus("[green]命令已复制（" + tool + "）；含 token 的行会进入 shell 历史[-]")
}

// copyText uses a native clipboard tool when one is available, then falls back
// to OSC 52 (understood by most modern terminal emulators).
func copyText(text string) (string, bool) {
	tools := [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
		{"pbcopy"},
		{"clip"},
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool[0]); err != nil {
			continue
		}
		cmd := exec.Command(tool[0], tool[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return tool[0], true
		}
	}
	fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
	return "OSC 52", true
}
