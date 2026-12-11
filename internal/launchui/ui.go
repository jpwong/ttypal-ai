package launchui

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/launcher"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/remote"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/sessions"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

const (
	pageLocal    = "local"
	pageRemote   = "remote"
	pageBridge   = "bridge"
	pagePair     = "pair"
	pageAdvanced = "advanced"
)

var pageOrder = []string{pageLocal, pageRemote, pageBridge, pagePair, pageAdvanced}

type widgets struct {
	localRunMode  *tview.DropDown
	attachRunMode *tview.DropDown
	bridgeRunMode *tview.DropDown
	duration      *tview.InputField
	noAPI         *tview.Checkbox

	port       *tview.DropDown
	portManual *tview.InputField
	baud       *tview.InputField
	vid        *tview.InputField
	pid        *tview.InputField
	serialNum  *tview.InputField

	attachConnection *tview.DropDown
	attachPlatform   *tview.DropDown
	attachEndpoint   *tview.DropDown
	attachMode       *tview.DropDown

	pairInvite *tview.InputField

	localSession  *tview.InputField
	attachSession *tview.InputField
	bridgeSession *tview.InputField
	logDir        *tview.InputField
	logRotate     *tview.InputField
	logKeep       *tview.InputField
	logStamps     *tview.Checkbox
	logTimeFmt    *tview.InputField
	lastN         *tview.InputField

	bridgeConnection *tview.DropDown
	bridgePlatform   *tview.DropDown
	bridgeEndpoint   *tview.InputField
	bridgePort       *tview.DropDown
	bridgePortManual *tview.InputField
	bridgeBaud       *tview.InputField
	share            *tview.DropDown
}

// UI is the launcher screen. It only builds a command line: the raw console is
// the client binary, so the launcher never opens a serial port itself.
type UI struct {
	app      *tview.Application
	settings launcher.Settings
	ports    []serial.Info

	connections     connections.File
	connectionsPath string
	activePage      string
	headless        bool
	syncingRunMode  bool
	serialPort      string
	serialBaud      int
	remotePlatforms []string
	remoteEndpoints map[string][]string
	remoteGen       int
	bridgePlatforms []string
	bridgeEndpoints map[string][]string
	bridgeGen       int
	remoteReady     bool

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

func newUI(st launcher.Settings, ports []serial.Info, conns connections.File, connPath string) *UI {
	active := pageLocal
	if st.Mode == "attach" {
		active = pageRemote
	} else if st.Bridge {
		active = pageBridge
	}
	u := &UI{
		app:             tview.NewApplication(),
		settings:        st,
		ports:           ports,
		connections:     conns,
		connectionsPath: connPath,
		activePage:      active,
		headless:        st.Headless,
		serialPort:      st.Port,
		serialBaud:      st.Baud,
		forms:           map[string]*tview.Form{},
		done:            make(chan struct{}),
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
	u.nav.AddItem("本地串口", "端口、波特率、启动方式", '1', nil)
	u.nav.AddItem("远程连接", "连接档案、平台、endpoint", '2', nil)
	u.nav.AddItem("Bridge 发布", "把串口共享给远端", '3', nil)
	u.nav.AddItem("配对", "导入 ttypal://pair 邀请码", '4', nil)
	u.nav.AddItem("高级", "运行时长、日志、控制 API", '5', nil)
	u.nav.SetChangedFunc(func(index int, _, _ string, _ rune) {
		name := pageOrder[index]
		u.syncSerialPages(u.activePage, name)
		u.activePage = name
		u.pages.SwitchToPage(name)
		u.setHelpFor(name)
		u.refreshCommandPreview()
		if name == pageRemote {
			u.refreshRemoteTargets()
		}
		if name == pageBridge {
			u.refreshBridgeTargets()
		}
	})
	u.nav.SetSelectedFunc(func(index int, _, _ string, _ rune) {
		if f := u.forms[pageOrder[index]]; f != nil {
			u.app.SetFocus(f)
		}
	})

	u.pages = tview.NewPages()
	u.forms[pageLocal] = u.buildLocalPage()
	u.forms[pageRemote] = u.buildRemotePage()
	u.forms[pageBridge] = u.buildBridgePage()
	u.forms[pagePair] = u.buildPairPage()
	u.forms[pageAdvanced] = u.buildAdvancedPage()
	u.cmdView = u.buildCommandView()
	for _, name := range pageOrder {
		u.pages.AddPage(name, u.page(name), true, name == u.activePage)
	}
	for i, name := range pageOrder {
		if name == u.activePage {
			u.nav.SetCurrentItem(i)
			break
		}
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
	u.setHelpFor(u.activePage)
	u.setStatus("[gray]提示：在本地/远程/Bridge 页配置好后按 F5；高级选项在“高级”页。[-]")
}

func (u *UI) page(name string) tview.Primitive {
	form := u.forms[name]
	form.SetCancelFunc(func() {
		u.app.SetFocus(u.nav)
		u.refreshCommandPreview()
	})
	formBox := tview.NewFlex().SetDirection(tview.FlexColumn)
	formBox.AddItem(form, 0, 1, true)
	formBox.AddItem(newFormScrollBar(form), 1, 0, false)
	box := tview.NewFlex().SetDirection(tview.FlexRow)
	box.AddItem(formBox, 0, 3, true)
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
		u.setRunMode(1)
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
	switch u.activePage {
	case pageLocal:
		s.Mode = "client"
		s.Bridge = false
	case pageRemote:
		s.Mode = "attach"
		s.Bridge = false
	case pageBridge:
		s.Mode = "client"
		s.Bridge = true
	default:
		return s, fmt.Errorf("请先进入 本地串口 / 远程连接 / Bridge 发布 页再启动")
	}
	s.Headless = u.headless
	s.Duration = strings.TrimSpace(u.w.duration.GetText())
	s.NoAPI = u.w.noAPI.IsChecked()

	serialPage := pageLocal
	if u.activePage == pageBridge {
		serialPage = pageBridge
	}
	s.Port, s.Baud = u.readSerialPage(serialPage)
	if s.Mode == "client" && s.Baud <= 0 {
		return s, fmt.Errorf("波特率必须是大于 0 的整数")
	}
	var err error
	s.VID = strings.TrimSpace(u.w.vid.GetText())
	s.PID = strings.TrimSpace(u.w.pid.GetText())
	s.SerialNumber = strings.TrimSpace(u.w.serialNum.GetText())

	s.AttachConnection = dropDownValue(u.w.attachConnection)
	s.AttachPlatform = dropDownValue(u.w.attachPlatform)
	s.AttachEndpoint = dropDownValue(u.w.attachEndpoint)
	if mode, _ := u.w.attachMode.GetCurrentOption(); mode == 1 {
		s.AttachMode = "ro"
	} else {
		s.AttachMode = "rw"
	}

	s.LocalSession = strings.TrimSpace(u.w.localSession.GetText())
	s.AttachSession = strings.TrimSpace(u.w.attachSession.GetText())
	s.BridgeSession = strings.TrimSpace(u.w.bridgeSession.GetText())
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

	s.BridgeConnection = dropDownValue(u.w.bridgeConnection)
	s.BridgePlatform = dropDownValue(u.w.bridgePlatform)
	s.BridgeEndpoint = strings.TrimSpace(u.w.bridgeEndpoint.GetText())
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

// reloadConnections re-reads connections.toml and refreshes the profile
// dropdowns without losing a valid current selection.
func (u *UI) reloadConnections() {
	doc, err := connections.Load(u.connectionsPath)
	if err != nil {
		u.setStatus("[red]读取连接档案失败：" + err.Error())
		return
	}
	u.connections = doc
	u.refreshConnectionWidgets()
}

func (u *UI) refreshConnectionWidgets() {
	if u.w.attachConnection != nil {
		value := dropDownValue(u.w.attachConnection)
		if value == "" {
			value = u.settings.AttachConnection
		}
		u.setAttachConnectionSelection(value)
	}
	if u.w.bridgeConnection != nil {
		value := dropDownValue(u.w.bridgeConnection)
		if value == "" {
			value = u.settings.BridgeConnection
		}
		u.setBridgeConnectionSelection(value)
	}
}

// importInvite reads one pasted invite, writes it to connections.toml and
// refreshes the profile dropdowns. Importing several invites is supported:
// each one creates or replaces its own named profile.
// refreshRemoteTargets asks the selected relay profile which endpoints the
// credential may consume. Only online, idle endpoints are offered, so attach
// does not need a typed platform or endpoint.
func (u *UI) refreshRemoteTargets() {
	if !u.remoteReady || u.w.attachConnection == nil {
		return
	}
	name := dropDownValue(u.w.attachConnection)
	if name == "" {
		u.remotePlatforms = nil
		u.remoteEndpoints = nil
		u.setPlatformOptions("")
		u.setStatus("[yellow]先到“配对”页导入连接档案[-]")
		return
	}
	res, err := u.connections.Resolve(name, "", "", "", "", false)
	if err != nil {
		u.setStatus("[red]读取连接档案失败：" + err.Error())
		return
	}
	u.remoteGen++
	gen := u.remoteGen
	u.setStatus("[gray]正在读取 relay 上可 attach 的 endpoint…[-]")
	go func() {
		resp, err := remote.List(context.Background(), remote.ListOptions{
			URL:        res.URL,
			CAFile:     res.CAFile,
			CAPEM:      res.CAPEM,
			ServerName: res.ServerName,
			Insecure:   res.Insecure,
			Token:      res.Token,
		})
		u.app.QueueUpdateDraw(func() {
			if gen != u.remoteGen {
				return
			}
			if err != nil {
				u.remotePlatforms = nil
				u.remoteEndpoints = nil
				u.setPlatformOptions("")
				u.setStatus("[red]读取设备列表失败：" + err.Error())
				return
			}
			if len(resp.Consume) == 0 {
				u.remotePlatforms = nil
				u.remoteEndpoints = nil
				u.setPlatformOptions("")
				u.setStatus("[yellow]该连接档案没有 consume 权限，请选择 client 档案[-]")
				return
			}
			u.applyRemoteTargets(resp)
		})
	}()
}

func (u *UI) applyRemoteTargets(resp protocol.ListResponse) {
	currentPlatform := dropDownValue(u.w.attachPlatform)
	currentEndpoint := dropDownValue(u.w.attachEndpoint)

	platforms := make([]string, 0, len(resp.Platforms))
	endpoints := make(map[string][]string)
	for _, p := range resp.Platforms {
		for _, e := range p.Endpoints {
			if !e.Online || e.Busy {
				continue
			}
			if _, seen := endpoints[p.PlatformID]; !seen {
				platforms = append(platforms, p.PlatformID)
			}
			endpoints[p.PlatformID] = append(endpoints[p.PlatformID], e.EndpointID)
		}
	}
	sort.Strings(platforms)
	for platform := range endpoints {
		sort.Strings(endpoints[platform])
	}
	u.remotePlatforms = platforms
	u.remoteEndpoints = endpoints
	u.setPlatformOptions(currentPlatform)
	selectedPlatform := dropDownValue(u.w.attachPlatform)
	u.setEndpointOptions(selectedPlatform, currentEndpoint)

	total := 0
	for _, list := range endpoints {
		total += len(list)
	}
	switch total {
	case 0:
		u.setStatus("[yellow]relay 上当前没有在线且空闲的 endpoint[-]")
	default:
		u.setStatus(fmt.Sprintf("[green]可选 endpoint：%d 个（平台 %d 个）[-]", total, len(platforms)))
	}
}

// refreshBridgeTargets asks the selected relay profile which platforms it may
// publish to. Endpoint names remain free-form inside those platforms.
func (u *UI) refreshBridgeTargets() {
	if !u.remoteReady || u.w.bridgeConnection == nil {
		return
	}
	name := dropDownValue(u.w.bridgeConnection)
	if name == "" {
		u.bridgePlatforms = nil
		u.bridgeEndpoints = nil
		u.setBridgePlatformOptions("")
		u.setStatus("[yellow]先到“配对”页导入连接档案[-]")
		return
	}
	res, err := u.connections.Resolve(name, "", "", "", "", false)
	if err != nil {
		u.setStatus("[red]读取连接档案失败：" + err.Error())
		return
	}
	u.bridgeGen++
	gen := u.bridgeGen
	u.setStatus("[gray]正在读取可发布平台…[-]")
	go func() {
		resp, err := remote.List(context.Background(), remote.ListOptions{
			URL:        res.URL,
			CAFile:     res.CAFile,
			CAPEM:      res.CAPEM,
			ServerName: res.ServerName,
			Insecure:   res.Insecure,
			Token:      res.Token,
		})
		u.app.QueueUpdateDraw(func() {
			if gen != u.bridgeGen {
				return
			}
			if err != nil {
				u.bridgePlatforms = nil
				u.bridgeEndpoints = nil
				u.setBridgePlatformOptions("")
				u.setStatus("[red]读取可发布平台失败：" + err.Error())
				return
			}
			if len(resp.Publish) == 0 {
				u.bridgePlatforms = nil
				u.bridgeEndpoints = nil
				u.setBridgePlatformOptions("")
				u.setStatus("[yellow]该连接档案没有 publish 权限，请选择 tester 档案[-]")
				return
			}
			u.applyBridgeTargets(resp)
		})
	}()
}

func (u *UI) applyBridgeTargets(resp protocol.ListResponse) {
	currentPlatform := dropDownValue(u.w.bridgePlatform)
	endpoint := strings.TrimSpace(u.w.bridgeEndpoint.GetText())

	platforms := make([]string, 0, len(resp.Publish))
	endpoints := make(map[string][]string)
	for _, scope := range resp.Publish {
		if _, seen := endpoints[scope.Platform]; !seen {
			platforms = append(platforms, scope.Platform)
		}
		endpoints[scope.Platform] = append(endpoints[scope.Platform], scope.Endpoints...)
	}
	sort.Strings(platforms)
	for platform := range endpoints {
		sort.Strings(endpoints[platform])
	}
	u.bridgePlatforms = platforms
	u.bridgeEndpoints = endpoints
	u.setBridgePlatformOptions(currentPlatform)

	selected := dropDownValue(u.w.bridgePlatform)
	patterns := endpoints[selected]
	if len(patterns) > 0 {
		u.w.bridgeEndpoint.SetPlaceholder("允许: " + strings.Join(patterns, ", "))
		if endpoint == "" && len(patterns) == 1 && !strings.ContainsAny(patterns[0], "*?[") {
			u.w.bridgeEndpoint.SetText(patterns[0])
		}
	} else {
		u.w.bridgeEndpoint.SetPlaceholder("endpoint 名称")
	}
	u.setStatus("[green]可发布平台：" + strings.Join(platforms, ", ") + "[-]")
}

func (u *UI) importInvite() {
	raw := strings.TrimSpace(u.w.pairInvite.GetText())
	if raw == "" {
		u.setStatus("[yellow]先在“邀请码”里粘贴 ttypal://pair/...[-]")
		return
	}
	profile, caFile, err := connections.Import(u.connectionsPath, raw, "", true)
	if err != nil {
		u.setStatus("[red]配对失败：" + err.Error())
		return
	}
	u.w.pairInvite.SetText("")
	u.reloadConnections()
	u.applyPairSelection(profile)
	u.setHelpFor(pagePair)
	msg := "已导入连接档案 " + profile
	if caFile != "" {
		msg += "（CA 已保存）"
	}
	u.setStatus("[green]" + msg)
	u.refreshCommandPreview()
}

func (u *UI) applyPairSelection(profile string) {
	lower := strings.ToLower(profile)
	switch {
	case strings.Contains(lower, "client"), strings.Contains(lower, "attach"):
		u.setAttachConnectionSelection(profile)
	case strings.Contains(lower, "tester"), strings.Contains(lower, "bridge"), strings.Contains(lower, "device"):
		u.setBridgeConnectionSelection(profile)
	}
}

func (u *UI) connectionsSummary() string {
	names := u.connections.Names()
	if len(names) == 0 {
		return "  [gray](暂无连接档案，请粘贴邀请码后导入)[-]\n"
	}
	var b strings.Builder
	for _, name := range names {
		relay := ""
		if r, ok := u.connections.Relays[u.connections.Connections[name].Relay]; ok {
			relay = r.URL
		}
		fmt.Fprintf(&b, "  %s  [gray]%s[-]\n", tview.Escape(name), tview.Escape(relay))
	}
	return b.String()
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
	connPath, _ := connections.Path()
	conns, connErr := connections.Load(connPath)
	u := newUI(st, ports, conns, connPath)
	if loadErr != nil {
		u.setStatus("[red]" + loadErr.Error())
	}
	if connErr != nil {
		u.setStatus("[red]读取连接档案失败：" + connErr.Error())
	}
	u.fillPorts()
	u.refreshCommandPreview()
	u.remoteReady = true
	if u.activePage == pageRemote || u.activePage == pageBridge {
		page := u.activePage
		go func() {
			// Wait for Application.Run to enter its event loop, then populate the
			// dropdowns for the page that was restored from settings.
			u.app.QueueUpdateDraw(func() {
				if u.activePage != page {
					return
				}
				if page == pageRemote {
					u.refreshRemoteTargets()
				} else {
					u.refreshBridgeTargets()
				}
			})
		}()
	}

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
