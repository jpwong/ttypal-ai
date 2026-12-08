package launchui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/tview"
)

func inputField(label, value string, width int) *tview.InputField {
	return tview.NewInputField().SetLabel(label).SetText(value).SetFieldWidth(width)
}

func (u *UI) runModeDropDown() *tview.DropDown {
	dd := tview.NewDropDown().SetLabel("启动方式").
		SetOptions([]string{"前台直通 (raw console)", "后台会话 (headless)"}, func(_ string, idx int) {
			u.setRunMode(idx)
		})
	if u.headless {
		dd.SetCurrentOption(1)
	} else {
		dd.SetCurrentOption(0)
	}
	return dd
}

func (u *UI) setRunMode(index int) {
	if u.syncingRunMode {
		return
	}
	u.headless = index == 1
	u.syncingRunMode = true
	defer func() { u.syncingRunMode = false }()
	for _, dd := range []*tview.DropDown{u.w.localRunMode, u.w.attachRunMode, u.w.bridgeRunMode} {
		if dd == nil {
			continue
		}
		_, current := dd.GetCurrentOption()
		want := "前台直通 (raw console)"
		if index == 1 {
			want = "后台会话 (headless)"
		}
		if current != want {
			dd.SetCurrentOption(index)
		}
	}
}

func checkBox(label string, checked bool) *tview.Checkbox {
	return tview.NewCheckbox().SetLabel(label).SetChecked(checked).
		SetUncheckedString(tview.Escape("[ ]")).SetCheckedString(tview.Escape("[X]"))
}

func (u *UI) connectionOptions() []string {
	names := u.connections.Names()
	if len(names) == 0 {
		return []string{"(未配对)"}
	}
	return names
}

func optionIndex(options []string, value string) int {
	if value == "" {
		return 0
	}
	for i, opt := range options {
		if opt == value {
			return i
		}
	}
	return 0
}

func optionIndexOrFirst(options []string, value string) int {
	if value != "" {
		for i, opt := range options {
			if opt == value {
				return i
			}
		}
	}
	if len(options) > 1 {
		return 1
	}
	return 0
}

func (u *UI) setConnectionSelection(dd *tview.DropDown, value string) {
	options := u.connectionOptions()
	dd.SetOptions(options, nil)
	dd.SetCurrentOption(optionIndex(options, value))
}

func (u *UI) setAttachConnectionSelection(value string) {
	options := u.connectionOptions()
	dd := u.w.attachConnection
	dd.SetOptions(options, func(string, int) { u.refreshRemoteTargets() })
	dd.SetCurrentOption(optionIndex(options, value))
}

func (u *UI) setBridgeConnectionSelection(value string) {
	options := u.connectionOptions()
	dd := u.w.bridgeConnection
	dd.SetOptions(options, func(string, int) { u.refreshBridgeTargets() })
	dd.SetCurrentOption(optionIndex(options, value))
}

func (u *UI) setBridgePlatformOptions(value string) {
	options := append([]string{"(请选择)"}, u.bridgePlatforms...)
	if len(u.bridgePlatforms) == 0 {
		options = []string{"(没有 publish 权限)"}
	}
	dd := u.w.bridgePlatform
	dd.SetOptions(options, nil)
	dd.SetCurrentOption(optionIndexOrFirst(options, value))
}

func (u *UI) setPlatformOptions(value string) {
	options := append([]string{"(请选择)"}, u.remotePlatforms...)
	if len(u.remotePlatforms) == 0 {
		options = []string{"(没有在线 endpoint)"}
	}
	dd := u.w.attachPlatform
	dd.SetOptions(options, func(platform string, _ int) {
		u.setEndpointOptions(platform, "")
	})
	dd.SetCurrentOption(optionIndexOrFirst(options, value))
}

func (u *UI) setEndpointOptions(platform, value string) {
	options := append([]string{"(请选择)"}, u.remoteEndpoints[platform]...)
	if len(u.remoteEndpoints[platform]) == 0 {
		options = []string{"(没有在线 endpoint)"}
	}
	dd := u.w.attachEndpoint
	dd.SetOptions(options, nil)
	dd.SetCurrentOption(optionIndexOrFirst(options, value))
}

func dropDownValue(dd *tview.DropDown) string {
	_, opt := dd.GetCurrentOption()
	switch strings.TrimSpace(opt) {
	case "", "(未配对)", "(请选择)", "(没有在线 endpoint)":
		return ""
	}
	return strings.TrimSpace(opt)
}

func (u *UI) buildLocalPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 本地串口 ")

	u.w.localRunMode = u.runModeDropDown()
	u.w.localSession = inputField("会话名", u.settings.LocalSession, 24)
	u.w.localSession.SetPlaceholder("留空 = 端口名")
	u.w.port = tview.NewDropDown().SetLabel("串口")
	u.w.portManual = inputField("手动串口", "", 28)
	u.w.portManual.SetPlaceholder("留空用上面的选择，或填 COM7")
	u.w.baud = inputField("波特率", fmt.Sprintf("%d", u.settings.Baud), 12)
	u.w.vid = inputField("VID", u.settings.VID, 8)
	u.w.pid = inputField("PID", u.settings.PID, 8)
	u.w.serialNum = inputField("序列号", u.settings.SerialNumber, 20)

	f.AddFormItem(u.w.localRunMode)
	f.AddFormItem(u.w.localSession)
	f.AddFormItem(u.w.port)
	f.AddFormItem(u.w.portManual)
	f.AddFormItem(u.w.baud)
	f.AddFormItem(u.w.vid)
	f.AddFormItem(u.w.pid)
	f.AddFormItem(u.w.serialNum)
	return f
}

func (u *UI) buildRemotePage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 远程设备 (attach) ")

	u.w.attachRunMode = u.runModeDropDown()
	u.w.attachSession = inputField("会话名", u.settings.AttachSession, 24)
	u.w.attachSession.SetPlaceholder("留空 = platform_endpoint")
	u.w.attachConnection = tview.NewDropDown().SetLabel("连接档案")
	u.setAttachConnectionSelection(u.settings.AttachConnection)
	u.w.attachPlatform = tview.NewDropDown().SetLabel("平台")
	u.w.attachPlatform.SetOptions([]string{"(请选择)"}, nil)
	u.w.attachEndpoint = tview.NewDropDown().SetLabel("Endpoint")
	u.w.attachEndpoint.SetOptions([]string{"(请选择)"}, nil)
	u.w.attachMode = tview.NewDropDown().SetLabel("读写模式").
		SetOptions([]string{"rw", "ro"}, nil)
	if u.settings.AttachMode == "ro" {
		u.w.attachMode.SetCurrentOption(1)
	} else {
		u.w.attachMode.SetCurrentOption(0)
	}

	f.AddFormItem(u.w.attachRunMode)
	f.AddFormItem(u.w.attachSession)
	f.AddFormItem(u.w.attachConnection)
	f.AddFormItem(u.w.attachPlatform)
	f.AddFormItem(u.w.attachEndpoint)
	f.AddFormItem(u.w.attachMode)
	f.AddButton("刷新可选设备", func() { u.refreshRemoteTargets() })
	return f
}

func (u *UI) buildPairPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 配对 ")

	u.w.pairInvite = inputField("邀请码", "", 72)
	u.w.pairInvite.SetPlaceholder("粘贴 ttypal://pair/... 后按“导入配对码”")

	f.AddFormItem(u.w.pairInvite)
	f.AddButton("导入配对码", func() { u.importInvite() })
	f.AddButton("刷新连接档案", func() { u.reloadConnections(); u.setStatus("[green]连接档案已刷新") })
	return f
}

func (u *UI) buildAdvancedPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 高级 ")

	u.w.duration = inputField("运行时长", u.settings.Duration, 20)
	u.w.duration.SetPlaceholder("30s / 10m / 2h，留空表示一直运行")
	u.w.noAPI = checkBox("禁用控制 API", u.settings.NoAPI)
	u.w.logDir = inputField("日志目录", u.settings.LogDir, 36)
	u.w.logDir.SetPlaceholder("留空 = 平台默认目录")
	u.w.logRotate = inputField("轮转 MiB", fmt.Sprintf("%d", u.settings.LogRotateMB), 8)
	u.w.logKeep = inputField("保留份数", fmt.Sprintf("%d", u.settings.LogKeep), 8)
	u.w.logStamps = checkBox("日志加时间戳", u.settings.LogTimestamps)
	u.w.logTimeFmt = inputField("时间格式", u.settings.LogTimeFormat, 26)
	lastN := ""
	if u.settings.LastN > 0 {
		lastN = fmt.Sprintf("%d", u.settings.LastN)
	}
	u.w.lastN = inputField("回放字节", lastN, 12)
	u.w.lastN.SetPlaceholder("留空 = 只看实时")

	f.AddFormItem(u.w.duration)
	f.AddFormItem(u.w.noAPI)
	f.AddFormItem(u.w.logDir)
	f.AddFormItem(u.w.logRotate)
	f.AddFormItem(u.w.logKeep)
	f.AddFormItem(u.w.logStamps)
	f.AddFormItem(u.w.logTimeFmt)
	f.AddFormItem(u.w.lastN)
	return f
}

func (u *UI) buildBridgePage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" Bridge 发布 ")

	u.w.bridgeRunMode = u.runModeDropDown()
	u.w.bridgeSession = inputField("会话名", u.settings.BridgeSession, 24)
	u.w.bridgeSession.SetPlaceholder("留空 = 端口名")
	u.w.bridgePort = tview.NewDropDown().SetLabel("串口")
	u.w.bridgePortManual = inputField("手动串口", "", 24)
	u.w.bridgePortManual.SetPlaceholder("留空用上面的选择")
	u.w.bridgeBaud = inputField("波特率", fmt.Sprintf("%d", u.settings.Baud), 12)
	u.w.bridgeConnection = tview.NewDropDown().SetLabel("连接档案")
	u.setBridgeConnectionSelection(u.settings.BridgeConnection)
	u.w.bridgePlatform = tview.NewDropDown().SetLabel("平台")
	u.w.bridgePlatform.SetOptions([]string{"(请选择)"}, nil)
	u.w.bridgeEndpoint = inputField("Endpoint", u.settings.BridgeEndpoint, 24)
	u.w.bridgeEndpoint.SetPlaceholder("ps25")
	u.w.share = tview.NewDropDown().SetLabel("分享模式").SetOptions([]string{"rw", "ro"}, nil)
	if u.settings.Share == "ro" {
		u.w.share.SetCurrentOption(1)
	} else {
		u.w.share.SetCurrentOption(0)
	}

	f.AddFormItem(u.w.bridgeRunMode)
	f.AddFormItem(u.w.bridgeSession)
	f.AddFormItem(u.w.bridgePort)
	f.AddFormItem(u.w.bridgePortManual)
	f.AddFormItem(u.w.bridgeBaud)
	f.AddFormItem(u.w.bridgeConnection)
	f.AddFormItem(u.w.bridgePlatform)
	f.AddFormItem(u.w.bridgeEndpoint)
	f.AddFormItem(u.w.share)
	f.AddButton("读取可发布平台", func() { u.refreshBridgeTargets() })
	return f
}

func (u *UI) portOptions() []string {
	options := []string{"auto"}
	seen := map[string]bool{"auto": true}
	for _, p := range u.ports {
		if !seen[p.Name] {
			options = append(options, p.Name)
			seen[p.Name] = true
		}
	}
	if saved := strings.TrimSpace(u.settings.Port); saved != "" && !seen[saved] {
		options = append(options, saved)
	}
	return options
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (u *UI) setSerialWidgets(port string, baud int, dd *tview.DropDown, manual *tview.InputField, baudField *tview.InputField) {
	options := u.portOptions()
	dd.SetOptions(options, nil)
	manualText := ""
	if port != "" && port != "auto" && !containsString(options, port) {
		manualText = port
		port = "auto"
	}
	idx := 0
	for i, opt := range options {
		if opt == port {
			idx = i
			break
		}
	}
	dd.SetCurrentOption(idx)
	manual.SetText(manualText)
	if baud > 0 {
		baudField.SetText(strconv.Itoa(baud))
	}
}

func (u *UI) fillPorts() {
	u.setSerialWidgets(u.serialPort, u.serialBaud, u.w.port, u.w.portManual, u.w.baud)
	u.setSerialWidgets(u.serialPort, u.serialBaud, u.w.bridgePort, u.w.bridgePortManual, u.w.bridgeBaud)
}

func (u *UI) readSerialPage(page string) (string, int) {
	var port string
	var manual *tview.InputField
	var dd *tview.DropDown
	var baudField *tview.InputField
	switch page {
	case pageLocal:
		dd, manual, baudField = u.w.port, u.w.portManual, u.w.baud
	case pageBridge:
		dd, manual, baudField = u.w.bridgePort, u.w.bridgePortManual, u.w.bridgeBaud
	default:
		return "", 0
	}
	if manual == nil || dd == nil || baudField == nil {
		return "", 0
	}
	port = strings.TrimSpace(manual.GetText())
	if port == "" {
		_, port = dd.GetCurrentOption()
	}
	baud, _ := strconv.Atoi(strings.TrimSpace(baudField.GetText()))
	return port, baud
}

func (u *UI) writeSerialPage(page, port string, baud int) {
	if page == pageLocal && (u.w.port == nil || u.w.portManual == nil || u.w.baud == nil) {
		return
	}
	if page == pageBridge && (u.w.bridgePort == nil || u.w.bridgePortManual == nil || u.w.bridgeBaud == nil) {
		return
	}
	switch page {
	case pageLocal:
		u.setSerialWidgets(port, baud, u.w.port, u.w.portManual, u.w.baud)
	case pageBridge:
		u.setSerialWidgets(port, baud, u.w.bridgePort, u.w.bridgePortManual, u.w.bridgeBaud)
	}
}

func (u *UI) syncSerialPages(oldPage, newPage string) {
	if oldPage == pageLocal || oldPage == pageBridge {
		if port, baud := u.readSerialPage(oldPage); port != "" {
			u.serialPort = port
			if baud > 0 {
				u.serialBaud = baud
			}
		}
	}
	if newPage == pageLocal || newPage == pageBridge {
		u.writeSerialPage(newPage, u.serialPort, u.serialBaud)
	}
}

func (u *UI) setHelpFor(page string) {
	switch page {
	case pageLocal:
		u.help.SetText("[yellow]本地串口：[-] 直接打开本机串口；启动方式在页面顶部选择前台直通或后台会话。\n" +
			"[yellow]会话名：[-] 留空使用端口名；send/tail/status/stop 用 `-S` 找它。\n" +
			"[yellow]串口：[-] 选择检测到的设备；选 auto 时按 VID/PID/序列号自动挑选唯一设备。\n" +
			"[yellow]波特率：[-] 必须和板子一致（常见 115200、1500000）。\n" +
			"[yellow]手动串口：[-] 优先于下拉框，可填未检测到的路径，例如 COM7 或 /dev/ttyUSB9。")
	case pageRemote:
		u.help.SetText("[yellow]远程设备：[-] 通过 relay 连接另一台机器上的 bridge，不需要入站端口。\n" +
			"[yellow]会话名：[-] 留空使用 platform_endpoint；send/tail/status/stop 用 `-S` 找它。\n" +
			"[yellow]连接档案：[-] 在“配对”页导入邀请码后出现在这里；attach 选择有 consume 权限的档案。\n" +
			"[yellow]平台/Endpoint：[-] 自动读取 relay 上在线且空闲的 endpoint；点“刷新可选设备”重新获取。\n" +
			"[yellow]启动方式：[-] 前台直通或后台会话；后台会话用 ttypal ls/send/tail/stop 操作。")
	case pageBridge:
		u.help.SetText("[yellow]Bridge：[-] 把本地串口发布到 relay，供远端 attach 使用，测试机不需要入站端口。\n" +
			"[yellow]会话名：[-] 留空使用端口名；只影响本地控制，不影响 relay endpoint。\n" +
			"[yellow]连接档案：[-] 在“配对”页导入；bridge 选择有 publish 权限的档案，一个 endpoint 一个 bridge 进程。\n" +
			"[yellow]必填：[-] 串口、连接档案、平台 ID 和 endpoint ID；token 和 CA 已存在连接档案里。\n" +
			"[yellow]启动方式：[-] 前台直通会同时保留本地控制台；后台会话只发布。\n" +
			"[yellow]分享模式：[-] rw 允许远端写入，ro 只读；本机仍可正常读写。")
	case pagePair:
		u.help.SetText("[yellow]配对：[-] 从 relay 管理员那里拿到 ttypal://pair/... 邀请码，粘贴后点“导入配对码”。\n" +
			"[yellow]多个邀请码：[-] 可以连续导入，每个邀请码生成一个连接档案；bridge/attach 页再用下拉框选择。\n" +
			"[yellow]当前档案：[-]\n" + u.connectionsSummary())
	case pageAdvanced:
		u.help.SetText("[yellow]运行时长：[-] 留空一直运行；30s / 10m / 2h 到点自动退出。\n" +
			"[yellow]控制 API：[-] 禁用后 send/tail/status 不能控制该会话，只保留日志。\n" +
			"[yellow]日志：[-] 每个会话一份带时间戳的文件，按大小轮转；ttypal tail 会跟随当前文件。\n" +
			"[yellow]回放字节：[-] 启动时补发多少历史；留空用默认（attach 默认 1 MiB）。")
	}
}

// tick refreshes the session list while the UI is open.
func (u *UI) tick() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-u.done:
			return
		case <-t.C:
			u.app.QueueUpdateDraw(func() {
				u.refreshSessions()
				u.refreshCommandPreview()
			})
		}
	}
}
