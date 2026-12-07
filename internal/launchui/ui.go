package launchui

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/launcher"
	"github.com/jpwong/ttypal-ai/internal/protocol"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/sessions"
	"github.com/jpwong/ttypal-ai/internal/version"
)

const (
	pageStart   = "start"
	pageLocal   = "local"
	pageRemote  = "remote"
	pageLogging = "logging"
	pageBridge  = "bridge"
)

var pageOrder = []string{pageStart, pageLocal, pageRemote, pageLogging, pageBridge}

type widgets struct {
	mode     *tview.DropDown
	runMode  *tview.DropDown
	duration *tview.InputField
	noAPI    *tview.Checkbox

	port       *tview.DropDown
	portManual *tview.InputField
	baud       *tview.InputField
	vid        *tview.InputField
	pid        *tview.InputField
	serialNum  *tview.InputField

	attachRelay    *tview.InputField
	attachDevice   *tview.InputField
	attachToken    *tview.InputField
	attachCA       *tview.InputField
	attachMode     *tview.DropDown
	attachInsecure *tview.Checkbox

	session    *tview.InputField
	profile    *tview.InputField
	logDir     *tview.InputField
	logRotate  *tview.InputField
	logKeep    *tview.InputField
	logStamps  *tview.Checkbox
	logTimeFmt *tview.InputField
	lastN      *tview.InputField

	bridge         *tview.Checkbox
	bridgeRelay    *tview.InputField
	bridgeDevice   *tview.InputField
	bridgeToken    *tview.InputField
	bridgeCA       *tview.InputField
	bridgeInsecure *tview.Checkbox
	share          *tview.DropDown
}

// UI is the launcher screen. It only builds a command line: the raw console is
// the client binary, so the launcher never opens a serial port itself.
type UI struct {
	app      *tview.Application
	settings launcher.Settings
	ports    []serial.Info

	rootPages *tview.Pages
	nav       *tview.List
	pages     *tview.Pages
	forms     map[string]*tview.Form
	table     *tview.Table
	status    *tview.TextView
	help      *tview.TextView
	cmdView   *tview.TextView
	cmdRaw    string

	w widgets

	selectedName string
	selectedPID  int
	refreshing   bool

	argv    []string
	env     []string
	saveErr string
	done    chan struct{}
}

func newUI(st launcher.Settings, ports []serial.Info) *UI {
	u := &UI{
		app:      tview.NewApplication(),
		settings: st,
		ports:    ports,
		forms:    map[string]*tview.Form{},
		done:     make(chan struct{}),
	}
	u.build()
	return u
}

func (u *UI) build() {
	u.table = tview.NewTable().SetSelectable(true, false).SetFixed(1, 0)
	u.table.SetSelectionChangedFunc(func(row, _ int) { u.rememberSelection(row) })
	u.table.SetSelectedFunc(func(row, _ int) { u.rememberSelection(row) })

	u.status = tview.NewTextView().SetDynamicColors(true)
	u.help = tview.NewTextView().SetDynamicColors(true).SetWrap(true)
	u.help.SetBorder(true).SetTitle(" 说明 ")

	u.nav = tview.NewList().ShowSecondaryText(false).SetHighlightFullLine(true)
	u.nav.SetBorder(true).SetTitle(" 配置 ")
	u.nav.AddItem("启动方式", "前台/后台、运行时长", '1', nil)
	u.nav.AddItem("本地串口", "端口、波特率、自动识别", '2', nil)
	u.nav.AddItem("远程连接", "relay / 设备 token", '3', nil)
	u.nav.AddItem("会话与日志", "会话名、日志轮转", '4', nil)
	u.nav.AddItem("Bridge 发布", "把串口共享给远端", '5', nil)
	u.nav.SetChangedFunc(func(index int, _, _ string, _ rune) {
		name := pageOrder[index]
		u.pages.SwitchToPage(name)
		u.setHelpFor(name)
		u.refreshCommandPreview()
	})
	u.nav.SetSelectedFunc(func(index int, _, _ string, _ rune) {
		if f := u.forms[pageOrder[index]]; f != nil {
			u.app.SetFocus(f)
		}
	})

	u.pages = tview.NewPages()
	u.forms[pageStart] = u.buildStartPage()
	u.forms[pageLocal] = u.buildLocalPage()
	u.forms[pageRemote] = u.buildRemotePage()
	u.forms[pageLogging] = u.buildLoggingPage()
	u.forms[pageBridge] = u.buildBridgePage()
	u.cmdView = u.buildCommandView()
	for _, name := range pageOrder {
		u.pages.AddPage(name, u.page(name), true, name == pageStart)
	}

	header := tview.NewTextView().SetDynamicColors(true)
	header.SetText("[::b]ttypal 启动器[-:-:-]  [gray]组装启动参数，然后交给 ttypal 客户端\n" +
		"↑↓ 选页   Enter 进入表单   Esc 返回   F5 启动   F6 会话列表   F9 停止   F10 退出[-]")

	buttons := tview.NewFlex().SetDirection(tview.FlexColumn)
	addButton := func(label string, width int, fn func()) {
		buttons.AddItem(tview.NewButton(label).SetSelectedFunc(fn), width, 0, false)
	}
	addButton("启动 (F5)", 13, func() { u.start(false) })
	addButton("后台启动", 12, func() { u.start(true) })
	addButton("刷新 (Ctrl-R)", 18, func() { u.refreshSessions() })
	addButton("停止选中 (F9)", 18, func() { u.stopSelected() })
	addButton("退出 (F10)", 13, func() { u.quit() })

	body := tview.NewFlex().SetDirection(tview.FlexColumn)
	body.AddItem(u.nav, 20, 0, true)
	body.AddItem(u.pages, 0, 1, false)

	sessionsBox := tview.NewFlex().SetDirection(tview.FlexRow)
	sessionsBox.SetBorder(true).SetTitle(" 运行中的会话 ")
	sessionsBox.AddItem(u.table, 0, 1, true)

	main := tview.NewFlex().SetDirection(tview.FlexRow)
	main.AddItem(header, 2, 0, false)
	main.AddItem(body, 0, 6, true)
	main.AddItem(sessionsBox, 0, 2, false)
	main.AddItem(u.cmdView, 0, 2, false)
	main.AddItem(u.status, 1, 0, false)
	main.AddItem(buttons, 1, 0, false)

	u.rootPages = tview.NewPages()
	u.rootPages.AddPage("main", main, true, true)

	u.app.SetInputCapture(u.capture)
	u.app.SetRoot(u.rootPages, true)
	u.app.EnableMouse(true)
	u.app.SetFocus(u.nav)
	u.refreshSessions()
	u.setHelpFor(pageStart)
	u.setStatus("[gray]提示：先用左侧配置好参数，再按 F5（或点击“启动”）。[-]")
}

func (u *UI) page(name string) tview.Primitive {
	form := u.forms[name]
	form.SetCancelFunc(func() {
		u.app.SetFocus(u.nav)
		u.refreshCommandPreview()
	})
	box := tview.NewFlex().SetDirection(tview.FlexRow)
	box.AddItem(form, 0, 3, true)
	box.AddItem(u.help, 0, 2, false)
	return box
}

func (u *UI) showPage(name string) {
	u.pages.SwitchToPage(name)
	u.setHelpFor(name)
}

func (u *UI) capture(ev *tcell.EventKey) *tcell.EventKey {
	switch ev.Key() {
	case tcell.KeyF5:
		u.start(false)
		return nil
	case tcell.KeyF6:
		u.app.SetFocus(u.table)
		return nil
	case tcell.KeyF9:
		u.stopSelected()
		return nil
	case tcell.KeyF10:
		u.quit()
		return nil
	case tcell.KeyCtrlR:
		u.refreshSessions()
		return nil
	case tcell.KeyF7:
		u.copyCommand()
		return nil
	case tcell.KeyEscape:
		if u.app.GetFocus() == u.table {
			u.app.SetFocus(u.nav)
			return nil
		}
	}
	return ev
}

func (u *UI) quit() {
	u.argv = nil
	u.stopTicker()
	u.app.Stop()
}

func (u *UI) stopTicker() {
	select {
	case <-u.done:
	default:
		close(u.done)
	}
}

func (u *UI) setStatus(s string) {
	u.status.SetText(s)
}

// rememberSelection tracks the row the user clicked or moved to with the arrow
// keys; Table only fires the "selected" callback on Enter.
func (u *UI) rememberSelection(row int) {
	if u.refreshing || row <= 0 {
		return
	}
	cell := u.table.GetCell(row, 0)
	if cell == nil {
		return
	}
	name, _ := cell.GetReference().(string)
	if name == "" {
		return
	}
	u.selectedName = name
	u.selectedPID = 0
	if pid, ok := u.table.GetCell(row, 3).GetReference().(int); ok {
		u.selectedPID = pid
	}
}

func (u *UI) refreshSessions() {
	rows, err := sessions.List(350 * time.Millisecond)
	if err != nil {
		u.setStatus("[red]读取会话失败: " + err.Error())
		return
	}
	u.refreshing = true
	defer func() { u.refreshing = false }()
	u.table.Clear()
	headers := []string{"会话", "端口", "波特率", "PID", "启动时间", "状态"}
	for c, h := range headers {
		cell := tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).SetAttributes(tcell.AttrBold).SetSelectable(false)
		switch c {
		case 0:
			cell.SetExpansion(2).SetMaxWidth(12)
		case 1:
			cell.SetExpansion(2).SetMaxWidth(14)
		}
		u.table.SetCell(0, c, cell)
	}
	row := 1
	for _, r := range rows {
		if !r.Live {
			continue
		}
		u.table.SetCell(row, 0, tview.NewTableCell(r.Name).SetReference(r.Name).SetExpansion(2).SetMaxWidth(12))
		u.table.SetCell(row, 1, tview.NewTableCell(r.Port).SetExpansion(2).SetMaxWidth(14))
		u.table.SetCell(row, 2, tview.NewTableCell(strconv.Itoa(r.Baud)).SetMaxWidth(8))
		u.table.SetCell(row, 3, tview.NewTableCell(strconv.Itoa(r.PID)).SetReference(r.PID).SetMaxWidth(7))
		u.table.SetCell(row, 4, tview.NewTableCell(displayStarted(r.Started)).SetMaxWidth(12))
		u.table.SetCell(row, 5, tview.NewTableCell("live").SetTextColor(tcell.ColorGreen).SetMaxWidth(6))
		row++
	}
	if row == 1 {
		u.table.SetCell(1, 0, tview.NewTableCell("(没有运行中的会话)").SetTextColor(tcell.ColorGray).SetSelectable(false))
	}
	u.table.ScrollToBeginning()

	// Keep the selection while the list is refreshed, but never auto-select a
	// row: "停止选中" must require an explicit click or arrow key.
	if u.selectedName != "" {
		for r := 1; r < row; r++ {
			if c := u.table.GetCell(r, 0); c != nil && c.GetReference() == u.selectedName {
				u.table.Select(r, 0)
				return
			}
		}
		u.selectedName = ""
		u.selectedPID = 0
	}
	u.table.Select(0, 0)
}

func displayStarted(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("01-02 15:04:05")
}

func (u *UI) stopSelected() {
	if u.selectedName == "" {
		u.setStatus("[yellow]先在下方会话表里选择一个会话[-]")
		return
	}
	name, pid := u.selectedName, u.selectedPID
	modal := tview.NewModal().
		SetText(fmt.Sprintf("停止会话 %s（pid %d）？", name, pid)).
		AddButtons([]string{"停止", "取消"}).
		SetDoneFunc(func(index int, _ string) {
			u.rootPages.RemovePage("confirm")
			u.app.SetFocus(u.nav)
			if index != 0 {
				return
			}
			go func() {
				err := sessions.Stop(name, pid, 10*time.Second)
				u.app.QueueUpdateDraw(func() {
					u.refreshSessions()
					if err != nil {
						u.setStatus("[red]" + err.Error())
					} else {
						u.setStatus("[green]已停止 " + name)
					}
				})
			}()
		})
	u.rootPages.AddPage("confirm", modal, true, true)
	u.app.SetFocus(modal)
}

func (u *UI) start(headless bool) {
	if u.argv != nil {
		return
	}
	if headless {
		u.w.runMode.SetCurrentOption(1)
	}
	s, err := u.collect()
	if err != nil {
		u.setStatus("[red]配置不完整：" + err.Error())
		return
	}
	argv, envAdd, err := s.Args()
	if err != nil {
		u.setStatus("[red]" + err.Error())
		return
	}
	if info, live := api.LiveSession(s.SessionName()); live && info.PID != os.Getpid() {
		u.setStatus("[red]会话名 " + s.SessionName() + " 已被 pid " + strconv.Itoa(info.PID) +
			" 使用（端口 " + info.Port + "），请换一个会话名")
		return
	}
	if err := launcher.SaveSettings(s); err != nil {
		u.saveErr = "配置未保存：" + err.Error()
	}
	u.settings = s
	u.argv = argv
	u.env = envAdd
	u.stopTicker()
	u.app.Stop()
}

// collect reads every widget into a Settings and validates it.
func (u *UI) collect() (launcher.Settings, error) {
	s := u.settings
	modeIdx, _ := u.w.mode.GetCurrentOption()
	if modeIdx == 1 {
		s.Mode = "attach"
	} else {
		s.Mode = "client"
	}
	if idx, _ := u.w.runMode.GetCurrentOption(); idx == 1 {
		s.Headless = true
	} else {
		s.Headless = false
	}
	s.Duration = strings.TrimSpace(u.w.duration.GetText())
	s.NoAPI = u.w.noAPI.IsChecked()

	s.Port = strings.TrimSpace(u.w.portManual.GetText())
	if s.Port == "" {
		_, s.Port = u.w.port.GetCurrentOption()
	}
	var err error
	if s.Mode == "client" {
		if s.Baud, err = parseIntField(u.w.baud, "波特率"); err != nil {
			return s, err
		}
	}
	s.VID = strings.TrimSpace(u.w.vid.GetText())
	s.PID = strings.TrimSpace(u.w.pid.GetText())
	s.SerialNumber = strings.TrimSpace(u.w.serialNum.GetText())

	s.AttachRelay = strings.TrimSpace(u.w.attachRelay.GetText())
	s.AttachDevice = strings.TrimSpace(u.w.attachDevice.GetText())
	s.AttachToken = strings.TrimSpace(u.w.attachToken.GetText())
	s.AttachCA = strings.TrimSpace(u.w.attachCA.GetText())
	s.AttachInsecure = u.w.attachInsecure.IsChecked()
	if mode, _ := u.w.attachMode.GetCurrentOption(); mode == 1 {
		s.AttachMode = "ro"
	} else {
		s.AttachMode = "rw"
	}

	s.Session = strings.TrimSpace(u.w.session.GetText())
	s.Profile = strings.TrimSpace(u.w.profile.GetText())
	s.LogDir = strings.TrimSpace(u.w.logDir.GetText())
	if s.LogRotateMB, err = parseIntField(u.w.logRotate, "日志轮转 MiB"); err != nil {
		return s, err
	}
	if s.LogKeep, err = parseIntField(u.w.logKeep, "日志保留份数"); err != nil {
		return s, err
	}
	s.LogTimestamps = u.w.logStamps.IsChecked()
	s.LogTimeFormat = strings.TrimSpace(u.w.logTimeFmt.GetText())
	if raw := strings.TrimSpace(u.w.lastN.GetText()); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return s, fmt.Errorf("回放字节数必须是整数")
		}
		s.LastN = v
	} else {
		s.LastN = 0
	}

	s.Bridge = s.Mode == "client" && u.w.bridge.IsChecked()
	s.BridgeRelay = strings.TrimSpace(u.w.bridgeRelay.GetText())
	s.BridgeDevice = strings.TrimSpace(u.w.bridgeDevice.GetText())
	s.BridgeToken = strings.TrimSpace(u.w.bridgeToken.GetText())
	s.BridgeCA = strings.TrimSpace(u.w.bridgeCA.GetText())
	s.BridgeInsecure = u.w.bridgeInsecure.IsChecked()
	if mode, _ := u.w.share.GetCurrentOption(); mode == 1 {
		s.Share = "ro"
	} else {
		s.Share = "rw"
	}

	return s, s.Validate()
}

func parseIntField(f *tview.InputField, name string) (int, error) {
	raw := strings.TrimSpace(f.GetText())
	if raw == "" {
		return 0, fmt.Errorf("%s不能为空", name)
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s必须是整数", name)
	}
	return v, nil
}

func (u *UI) syncEnabled() {
	if u.w.port == nil || u.w.bridgeRelay == nil {
		// Called from a DropDown callback while the other pages are still being
		// built; Run calls it again once everything exists.
		return
	}
	attach := false
	if idx, _ := u.w.mode.GetCurrentOption(); idx == 1 {
		attach = true
	}

	// Never disable every item of a form: tview's Form.Focus recurses forever
	// through disabled items and overflows the stack. The inactive page stays
	// editable and the title says that it is not used in the current mode.
	if f := u.forms[pageLocal]; f != nil {
		if attach {
			f.SetTitle(" 本地串口（当前为远程模式，此页不生效） ")
		} else {
			f.SetTitle(" 本地串口 ")
		}
	}
	if f := u.forms[pageRemote]; f != nil {
		if attach {
			f.SetTitle(" 远程设备 (attach) ")
		} else {
			f.SetTitle(" 远程设备 (attach)（当前为本地模式，此页不生效） ")
		}
	}

	bridgeOn := u.w.bridge.IsChecked()
	u.w.bridgeRelay.SetDisabled(!bridgeOn)
	u.w.bridgeDevice.SetDisabled(!bridgeOn)
	u.w.bridgeToken.SetDisabled(!bridgeOn)
	u.w.bridgeCA.SetDisabled(!bridgeOn)
	u.w.bridgeInsecure.SetDisabled(!bridgeOn)
	u.w.share.SetDisabled(!bridgeOn)
}

// Run starts the launcher. It returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal-launcher", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "ttypal launcher %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}

	st, loadErr := launcher.LoadSettings()
	ports, _ := serial.List()
	u := newUI(st, ports)
	if loadErr != nil {
		u.setStatus("[red]" + loadErr.Error())
	}
	u.fillPorts()
	u.syncEnabled()
	u.refreshCommandPreview()

	go u.tick()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, stopSignals()...)
	defer signal.Stop(stop)
	go func() {
		if _, ok := <-stop; ok {
			u.stopTicker()
			u.app.Stop()
		}
	}()

	if err := u.app.Run(); err != nil {
		fmt.Fprintf(stderr, "ttypal-launcher: %v\n", err)
		return 1
	}
	if u.argv == nil {
		// The user quit without starting.
		return 0
	}
	if u.saveErr != "" {
		fmt.Fprintf(stderr, "ttypal-launcher: %s\n", u.saveErr)
	}
	return u.exec(stdout, stderr)
}
