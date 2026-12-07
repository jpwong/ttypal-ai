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
| L07 | 并发 | raw console + tail + send 同时运行 | 日志行不交错、不丢字 |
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
| A09 | 会话名冲突 | 先在 ttyUSB1 启动 `--session ps25`，再在 ttyUSB3 用同名启动 | 第二次 exit 1，提示已有 pid/端口；`ttypal ls` 仍只有 ttyUSB1 |

## raw console

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| T01 | 默认进入直通 | `ttypal client --port ... --baud ...` 后直接输入 `ls` + Enter | 按键直达板子，输出原样显示 |
| T02 | 裸终端 | 在板端执行 `stty raw -echo` 后按方向键 | 序列原样到达，无本地行编辑 |
| T03 | 全屏程序 | 板端执行 `stty rows 30 cols 100`，再运行 `vi` | 界面、光标、状态行正常 |
| T04 | Tab/补全 | 按 Tab | 板子收到 Tab，补全生效 |
| T05 | Ctrl-C | 按 Ctrl-C | 板子的前台进程收到信号，ttypal 不退出 |
| T06 | 退出 | 按 `Ctrl-]` | 本地终端恢复 cooked 模式并退出 |
| T07 | 裸字节 | 板端 `cat /dev/urandom` 后 Ctrl-] | 终端可能被污染，`reset` 可恢复 |
| T08 | 管道输出 | `ttypal client ... | cat`（stdout 非终端） | 只打印 RX，键盘不发送 |
| T09 | 宽窄不匹配 | 本地 80x24，板端仍为 70x136 时运行 `vi` | 显示超出窗口；执行 `stty rows 24 cols 80` 后正常 |

## headless / 会话管理

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| H01 | 后台启动 | `ttypal client ... --session board --headless` | 命令立即返回，打印 session/pid/port/socket/log |
| H02 | 脱离终端 | headless 启动后关闭终端 | 会话仍存活，`ttypal ls` 可见 |
| H03 | 端口占用 | 端口被占用时 `--headless` | 约 5 秒后 exit 1，提示端口未打开，不留下会话文件 |
| H04 | 列出会话 | 同时开一个前台 raw 和一个 headless，执行 `ttypal ls` | 两条都显示为 live |
| H05 | JSON | `ttypal ls --json` | 合法 JSON 数组，live 字段正确 |
| H06 | 陈旧文件 | `kill -9` 一个 headless 进程后 `ttypal ls` / `--all` | 默认不显示；`--all` 标记 stale |
| H07 | 清理陈旧文件 | `ttypal ls --prune` | stale 的 `.session`/`.sock` 被删除 |
| H08 | 停止会话 | `ttypal stop -S board` | 进程退出，`ttypal ls` 不再显示 |
| H09 | 停止超时 | 进程忽略 SIGTERM 时 `ttypal stop --timeout 2s` | exit 1 并提示未退出 |

## launcher

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| U01 | 打开表单 | `ttypal launch` | 5 个配置页、说明面板、会话列表和按钮行显示正常 |
| U02 | 选择端口 | 方向键/鼠标切换 | 端口和 VID/PID 正确 |
| U03 | 前台启动 | 启动方式=前台直通，F5 | 表单退出，同窗口进入 raw console |
| U04 | 后台启动 | 启动方式=后台会话，F5 | 立即返回，`ttypal ls` 能看到会话 |
| U05 | 设置持久化 | 修改后退出再打开 | 设置保留 |
| U06 | bridge 字段 | 打开 bridge 开关 | relay/device/token/CA/share 可编辑 |
| U07 | 远程字段 | 连接类型=远程设备 | 本地串口字段禁用，attach 字段启用 |
| U08 | 会话列表 | 开一个前台和一个 headless 会话 | 两条都显示，2 秒内刷新 |
| U09 | 停止会话 | 点选一行后 F9，确认 | 会话退出，列表刷新 |
| U10 | 鼠标 | 点击导航、字段、按钮 | 操作与键盘一致 |
| U11 | 小终端 | 80x24 下打开 | 主要字段和按钮仍可操作 |
| U12 | 不适用页 | client 模式点进“远程连接”页，Enter 后连续 Tab | 不崩溃，页面标题提示“此页不生效” |
| U13 | 外部信号 | 运行中 `kill <pid>`（SIGTERM） | 进程退出，终端恢复（`stty -a` 正常、鼠标上报关闭） |
| U14 | 命令面板常显 | 修改任意参数 | 底部“当前命令”在 2 秒内更新，切页后立即更新 |
| U15 | 复制命令 | 按 F7 | 剪贴板收到完整命令（含 export）；无工具时尝试 OSC 52 |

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
| H04 | 重新打开 | 拔插 USB | 5 次重试内插回自动恢复；超限后退出并明确报错 |
| H05 | 心跳 | 空闲 5 分钟 | session 保持可用 |
