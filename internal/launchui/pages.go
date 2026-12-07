package launchui

import (
	"fmt"
	"strings"
	"time"

	"github.com/rivo/tview"
)

func inputField(label, value string, width int) *tview.InputField {
	return tview.NewInputField().SetLabel(label).SetText(value).SetFieldWidth(width)
}

func passwordField(label, value string, width int) *tview.InputField {
	return inputField(label, value, width).SetMaskCharacter('*')
}

func checkBox(label string, checked bool) *tview.Checkbox {
	return tview.NewCheckbox().SetLabel(label).SetChecked(checked).
		SetUncheckedString(tview.Escape("[ ]")).SetCheckedString(tview.Escape("[X]"))
}

func (u *UI) buildStartPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 启动方式 ")

	modeIdx := 0
	if u.settings.Mode == "attach" {
		modeIdx = 1
	}
	u.w.mode = tview.NewDropDown().
		SetLabel("连接类型").
		SetOptions([]string{"本地串口 (client)", "远程设备 (attach)"}, func(string, int) { u.syncEnabled() })
	u.w.mode.SetCurrentOption(modeIdx)

	u.w.runMode = tview.NewDropDown().SetLabel("启动方式").
		SetOptions([]string{"前台直通 (raw console)", "后台会话 (headless)"}, nil)
	if u.settings.Headless {
		u.w.runMode.SetCurrentOption(1)
	} else {
		u.w.runMode.SetCurrentOption(0)
	}
	u.w.duration = inputField("运行时长", u.settings.Duration, 20)
	u.w.duration.SetPlaceholder("30s / 10m / 2h，留空表示一直运行")
	u.w.noAPI = checkBox("禁用控制 API", u.settings.NoAPI)

	f.AddFormItem(u.w.mode)
	f.AddFormItem(u.w.runMode)
	f.AddFormItem(u.w.duration)
	f.AddFormItem(u.w.noAPI)
	return f
}

func (u *UI) buildLocalPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 本地串口 ")

	u.w.port = tview.NewDropDown().SetLabel("串口")
	u.w.portManual = inputField("手动串口", "", 28)
	u.w.portManual.SetPlaceholder("留空用上面的选择，或填 COM7")
	u.w.baud = inputField("波特率", fmt.Sprintf("%d", u.settings.Baud), 12)
	u.w.vid = inputField("VID", u.settings.VID, 8)
	u.w.pid = inputField("PID", u.settings.PID, 8)
	u.w.serialNum = inputField("序列号", u.settings.SerialNumber, 20)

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

	u.w.attachRelay = inputField("Relay", u.settings.AttachRelay, 36)
	u.w.attachRelay.SetPlaceholder("tls://relay.example:7443")
	u.w.attachDevice = inputField("设备 ID", u.settings.AttachDevice, 24)
	u.w.attachDevice.SetPlaceholder("tester-01/sv15")
	u.w.attachToken = passwordField("Token", u.settings.AttachToken, 24)
	u.w.attachCA = inputField("CA 文件", u.settings.AttachCA, 30)
	u.w.attachMode = tview.NewDropDown().SetLabel("读写模式").
		SetOptions([]string{"rw", "ro"}, nil)
	if u.settings.AttachMode == "ro" {
		u.w.attachMode.SetCurrentOption(1)
	} else {
		u.w.attachMode.SetCurrentOption(0)
	}
	u.w.attachInsecure = checkBox("跳过证书校验（仅测试）", u.settings.AttachInsecure)

	f.AddFormItem(u.w.attachRelay)
	f.AddFormItem(u.w.attachDevice)
	f.AddFormItem(u.w.attachToken)
	f.AddFormItem(u.w.attachCA)
	f.AddFormItem(u.w.attachMode)
	f.AddFormItem(u.w.attachInsecure)
	return f
}

func (u *UI) buildLoggingPage() *tview.Form {
	f := tview.NewForm()
	f.SetBorder(true)
	f.SetItemPadding(0)
	f.SetTitle(" 会话与日志 ")

	u.w.session = inputField("会话名", u.settings.Session, 24)
	u.w.session.SetPlaceholder("留空则使用端口名")
	u.w.profile = inputField("板卡 profile", u.settings.Profile, 20)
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

	f.AddFormItem(u.w.session)
	f.AddFormItem(u.w.profile)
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

	u.w.bridge = checkBox("启动时启用 Bridge", u.settings.Bridge).
		SetChangedFunc(func(bool) { u.syncEnabled() })
	u.w.bridgeRelay = inputField("Relay", u.settings.BridgeRelay, 36)
	u.w.bridgeRelay.SetPlaceholder("tls://relay.example:7443")
	u.w.bridgeDevice = inputField("设备 ID", u.settings.BridgeDevice, 24)
	u.w.bridgeToken = passwordField("设备 token", u.settings.BridgeToken, 24)
	u.w.bridgeCA = inputField("CA 文件", u.settings.BridgeCA, 30)
	u.w.bridgeInsecure = checkBox("跳过证书校验（仅测试）", u.settings.BridgeInsecure)
	u.w.share = tview.NewDropDown().SetLabel("分享模式").SetOptions([]string{"rw", "ro"}, nil)
	if u.settings.Share == "ro" {
		u.w.share.SetCurrentOption(1)
	} else {
		u.w.share.SetCurrentOption(0)
	}

	f.AddFormItem(u.w.bridge)
	f.AddFormItem(u.w.bridgeRelay)
	f.AddFormItem(u.w.bridgeDevice)
	f.AddFormItem(u.w.bridgeToken)
	f.AddFormItem(u.w.bridgeCA)
	f.AddFormItem(u.w.bridgeInsecure)
	f.AddFormItem(u.w.share)
	return f
}

func (u *UI) fillPorts() {
	options := []string{"auto"}
	seen := map[string]bool{"auto": true}
	for _, p := range u.ports {
		if !seen[p.Name] {
			options = append(options, p.Name)
			seen[p.Name] = true
		}
	}
	saved := strings.TrimSpace(u.settings.Port)
	if saved != "" && !seen[saved] {
		options = append(options, saved)
	}
	u.w.port.SetOptions(options, nil)
	idx := 0
	for i, o := range options {
		if o == saved {
			idx = i
			break
		}
	}
	u.w.port.SetCurrentOption(idx)
	u.w.portManual.SetText("")
}

func (u *UI) setHelpFor(page string) {
	switch page {
	case pageStart:
		u.help.SetText("[yellow]前台直通：[-] 终端交给板子，按键直达，Ctrl-] 退出。\n" +
			"[yellow]后台运行：[-] 立即返回，用 ttypal ls/send/tail/stop 操作。\n" +
			"[yellow]连接类型：[-] 本地串口直连；远程设备经 relay 连接桥接端。")
	case pageLocal:
		u.help.SetText("[yellow]串口：[-] 选择检测到的设备；选 auto 时按 VID/PID/序列号自动挑选唯一设备。\n" +
			"[yellow]波特率：[-] 必须和板子一致（常见 115200、1500000）。\n" +
			"[yellow]手动串口：[-] 优先于下拉框，可填未检测到的路径，例如 COM7 或 /dev/ttyUSB9。")
	case pageRemote:
		u.help.SetText("[yellow]远程设备：[-] 通过 relay 连接另一台机器上的 bridge，不需要入站端口。\n" +
			"[yellow]Relay：[-] 必须是 tls:// 地址；[yellow]Token：[-] 留空则读取 TTYPAL_REMOTE_TOKEN。\n" +
			"[yellow]读写模式：[-] rw 允许发送，ro 只读；写权限被收回时会降级并显示提示。")
	case pageLogging:
		u.help.SetText("[yellow]日志：[-] 每个会话一份带时间戳的文件，按大小轮转；ttypal tail 会跟随当前文件。\n" +
			"[yellow]会话名：[-] send/tail/stop 用它定位，必须唯一；留空时由端口名生成。\n" +
			"[yellow]回放字节：[-] 启动时补发多少历史；留空用默认（attach 默认 1 MiB）。")
	case pageBridge:
		u.help.SetText("[yellow]Bridge：[-] 把本地串口发布到 relay，供远端 attach 使用，测试机不需要入站端口。\n" +
			"[yellow]必填：[-] relay 和设备 ID；token 留空则读取 TTYPAL_BRIDGE_TOKEN，且不会出现在命令行。\n" +
			"[yellow]分享模式：[-] rw 允许远端写入，ro 只读；本机仍可正常读写。")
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
