# 实机测试用例

实机（非模拟）端到端用例，用于功能验证和回归。每次修 bug 或加功能后，按受影响范围跑一遍。

## 前置条件

1. 板子已连接，串口可用。
2. `ttypal version` 能正常输出版本。
3. 已启动一个会话，记下 session 名：

```bash
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board
```

4. 板子已登录 shell，prompt 为 `# ` 或 `$ `。

---

## send 基础

| # | 测试点 | 命令 | 预期 |
|---|---|---|---|
| S01 | fire-and-forget | `ttypal send -S board "echo hello"` | exit 0，板子执行 |
| S02 | 空命令 | `ttypal send -S board` | exit 0，发送回车 |
| S03 | 等待输出 | `ttypal send -S board --wait --prompt '# ' "uname -a"` | exit 0，返回 uname |
| S04 | 多行输出 | `ttypal send -S board --wait --prompt '# ' "ls /"` | exit 0，返回多行 |
| S05 | 长命令（>80 字符） | 发送带多个管道的长命令并等待 prompt | exit 0，输出完整 |
| S05a | 完成标记出现在回显里 | `ttypal send -S board --wait --prompt "__DONE_123__" "echo before; printf '\n__DONE_123__\n'"` | 返回 `before`，不在回显处提前结束 |
| S05b | 前置日志含 Unicode | 先发送 `echo 启动日志`，再发送 `uname -m` | 第二次仍正确返回，字节偏移不受 UTF-8 影响 |
| S06 | 自定义 prompt | `ttypal send -S board --wait --prompt "$ " "whoami"` | 返回用户 |
| S07 | 超时 | `ttypal send -S board --wait --prompt "NEVER_MATCH" --timeout 2s "ls"` | exit 非 0，报超时并保留已收集输出 |
| S08 | 特殊字符 | `ttypal send -S board "echo 'hello world' && echo \$HOME"` | 正确发送 |
| S09 | Unicode | `ttypal send -S board "echo 你好世界"` | 正确发送 |

## expect / expect_send

| # | 测试点 | 命令 | 预期 |
|---|---|---|---|
| E01 | 等待后发送 | `ttypal send -S board --expect "login:" "root"` | login 出现后发送 |
| E02 | 等待后发送并等 prompt | 先 `reboot`，再 `ttypal send -S board --expect "login:" --wait --prompt '# ' "root"` | 只匹配新启动的 login |
| E03 | 非回显命令 + 前缀 prompt | prompt 为 `~ # ` 时输入密码并等待 | 密码不回显也能结束等待 |
| E04 | 超时 | `ttypal send -S board --expect "NEVER_APPEAR" --timeout 3s "cmd"` | exit 非 0，报等待超时 |
| E05 | 旧 prompt 不误判 | 重启后旧 login 仍在回看窗口内 | 不会在旧 login 处提前发送 |

## probe

| # | 测试点 | 命令 | 预期 |
|---|---|---|---|
| P01 | 已登录 | `ttypal send -S board --probe` | 返回 prompt |
| P02 | 未登录 | 板子未登录时 probe | 返回 `login:` 或 `Password:` |
| P03 | 空闲 60 秒后 | 静置 60 秒再 probe | 约 2 秒返回，无 socket 超时 |
| P04 | 空闲后 wait | 静置 60 秒后 `--wait` | 立即返回 |

## 日志

| # | 测试点 | 命令 / 操作 | 预期 |
|---|---|---|---|
| L01 | 默认时间戳 | 查看 `client-board.log` | 每行以 `[YYYY-MM-DD HH:MM:SS.mmm] ` 开头 |
| L02 | 关闭时间戳 | 以 `--log-timestamps=false` 启动，查看日志 | 字节与设备输出一致，无前缀 |
| L03 | 轮转 | `--log-rotate-mb 1 --log-keep 3`，持续输出 >3 MiB | 产生 `client-board-*.log` 归档，最多 3 份 |
| L04 | tail 跨轮转 | 轮转发生时保持 `ttypal tail -S board --last 4096 --follow` | 不中断，继续输出新文件 |
| L05 | 权限 | `stat -c '%a' client-board.log` | `600` |
| L06 | 重启追加 | 停止后重启同一 session | 上一行未结束时先换行，不粘连时间戳 |
| L07 | 并发 | TUI + tail + send 同时运行 | 日志行不交错、不丢字 |
| L08 | 自定义目录 | `--log-dir /tmp/ttypal-logs` | 日志写入该目录 |

## session / 控制 API

| # | 测试点 | 命令 | 预期 |
|---|---|---|---|
| A01 | status | `ttypal status -S board` | 显示 port/baud/rx_seq/share/log |
| A02 | status JSON | `ttypal status -S board --json` | 合法 JSON |
| A03 | tail 最近字节 | `ttypal tail -S board --last 1024` | 输出最后 1 KiB |
| A04 | 无 session | `ttypal status -S missing` | exit 非 0，提示无法定位 |
| A05 | socket 权限 | `stat -c '%a' "${XDG_RUNTIME_DIR:-/tmp}/ttypal-board.sock"` | `600` |
| A06 | session 文件权限 | 同上查看 `.session` | `600` |
| A07 | 两个 session | 不同串口/端口启动两个 session | 互不干扰，`-S` 各自可用 |
| A08 | 旧实例退出 | 同名 session 重启后关闭旧实例 | 新 socket 不被删除 |

## TUI

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| T01 | 默认日志焦点 | 直接输入 `ls` + Enter | 按键直达板子，回显出现在日志 |
| T02 | 切换焦点 | `Ctrl-G` | 状态栏显示 edit，输入在本地编辑 |
| T03 | 编辑发送 | edit 焦点输入 `uname -a` + Enter | 命令发送，焦点行为正确 |
| T04 | Tab | 日志焦点按 Tab | 板子收到 Tab（补全） |
| T05 | 鼠标点击 | 点击日志区/输入行 | 焦点正确切换 |
| T06 | 工具栏 | 点击 Bridge/Share/Focus/Clear/Quit | 对应动作生效 |
| T07 | 滚动 | PgUp/PgDn/滚轮，End | 可回看并回到实时 |
| T08 | 退出 | `Ctrl-]` / `Alt-Q` / 工具栏 Quit | 正常退出 |
| T09 | 诊断隔离 | 观察屏幕 | 不出现日志/诊断文字 |

## launcher

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| U01 | 打开表单 | `ttypal launch` | 显示端口/波特率/session 字段 |
| U02 | 选择端口 | 方向键切换 | 端口和 VID/PID 正确 |
| U03 | 启动 TUI | 激活“启动” | 同窗口切到 TUI |
| U04 | 设置持久化 | 修改后退出再打开 | 设置保留 |
| U05 | bridge 字段 | 打开 bridge 开关 | relay/device/token/CA 字段显示 |

## 远程串口

前提：relay 证书可用，bridge 和 attach 各有一份 token。

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| R01 | relay 启动 | `ttypal relay --config relay.toml` | 监听 TLS 端口 |
| R02 | bridge 上线 | `ttypal bridge --config ttypal-bridge.toml` | relay 记录 bridge connected |
| R03 | attach 读写 | `ttypal attach --relay ... --device ... --token ... --mode rw` | 收到板子输出，可发送命令 |
| R04 | 历史回放 | attach 前板子已有输出，attach 不带输入 | 先看到历史 |
| R05 | 断线重连 | 停 relay 再启动 | bridge 重连，attach 恢复，GAP 可见 |
| R06 | bridge 重启 | 重启 bridge | boot_id 变化，客户端重置并回放，不把断档当连续 |
| R07 | 只读 | `--mode ro` 后发送 | 本地拒绝，relay 记录 read_only |
| R08 | 未知设备 | attach 一个不存在的 device id | 立即 `not_found`，不无限重试 |
| R09 | busy | 两个客户端 attach 同一设备 | 第二个返回 busy |
| R10 | bridge 离线 | `ttypal ctl -S board bridge off` 后 attach | `offline` |
| R11 | 运行时开启 | `ttypal ctl -S board bridge on ...` | relay 记录连接，attach 可用 |
| R12 | 租约 | 写租约过期/撤销 | 会话降级为只读并显示标记 |

## 串口吞吐

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| H01 | RX 1 MiB | 板子 `head -c 1048576 /dev/zero \| tr '\0' 'A'` | SHA256 一致，无丢失 |
| H02 | TX 1 MiB | `serialprobe --payload` + 板子 `sha256sum` | 哈希一致 |
| H03 | 持续接收 | 10 MiB | 如有丢失，日志/API 中 GAP 可见 |
| H04 | 重新打开 | 拔插 USB | 自动重连或明确报错 |
| H05 | 心跳 | 空闲 5 分钟 | session 保持可用 |
