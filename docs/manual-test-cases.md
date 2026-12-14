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
| S02 | 空命令 | `ttypal send -S board` | exit 2，提示 missing command；需要空行时用 `ttypal ctl -S board probe` |
| S03 | 等待输出 | `ttypal send -S board --wait --prompt '# ' "uname -a"` | exit 0，返回 uname |
| S04 | 多行输出 | `ttypal send -S board --wait --prompt '# ' "ls /"` | exit 0，返回多行 |
| S05 | 长命令（>80 字符） | 发送带多个管道的长命令并等待 prompt | exit 0，输出完整 |
| S05a | 完成标记出现在回显里 | `ttypal send -S board --wait --prompt "__DONE_123__" "echo before; printf '\n__DONE_123__\n'"` | 返回 `before`，不在回显处提前结束 |
| S05b | 前置日志含 Unicode | 先发送 `echo 启动日志`，再发送 `uname -m` | 第二次仍正确返回，字节偏移不受 UTF-8 影响 |
| S06 | 自定义 prompt | `ttypal send -S board --wait --prompt "$ " "whoami"` | 返回用户 |
| S07 | 超时 | `ttypal send -S board --wait --prompt "NEVER_MATCH" --timeout 2s "ls"` | exit 非 0，报超时并保留已收集输出 |
| S08 | 特殊字符 | `ttypal send -S board "echo 'hello world' && echo \$HOME"` | 正确发送 |
| S09 | Unicode | `ttypal send -S board "echo 你好世界"` | 正确发送 |
| S10 | 4096 字节上限内 | `ttypal send -S board "$(python3 -c 'print("A"*4096, end="")')"` | exit 0；板上用 `printf %s ... \| wc -c` 能数到全部字节 |
| S11 | 超过 4096 字节 | 同上但发 4097 字节 | 连接会话前 exit 2，提示实际 4097 字节和 4096 上限，板子收不到输入 |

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
| A10 | send 超限 | 向 socket 发 `{"cmd":"send","data":"<4097 bytes>"}` | `{"status":"error","code":"too_large",...}`，message 含实际长度和 4096 上限，板子无输入 |
| A11 | 超限先于等待 | 发 `{"cmd":"expect_send","expect":"NEVER","data":"<4097 bytes>"}` | 立即返回 `too_large`，不会先等 `NEVER` |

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

## 浏览器控制台

先启动带网关的会话：

```bash
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --web 127.0.0.1:7681
```

启动行会打印 `web console ready url=http://127.0.0.1:7681/?token=...`，用浏览器打开该 URL。

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| W01 | 打开页面 | 浏览器打开启动行的 URL | 页面加载，状态为 LIVE，标题栏显示 session/端口/波特率/READ-ONLY |
| W02 | 历史回放 | 板子先输出几行，再打开页面 | 打开即看到最近的输出，不需要重新触发 |
| W03 | 刷新续传 | 按 F5 | 内容不重复、不丢行，随后继续实时刷新 |
| W04 | 实时输出 | 在板子上执行 `dmesg` | 1 秒内出现在页面，自动滚到底部 |
| W05 | 无 token | 新开隐私窗口访问不带 token 的地址 | 401 页面要求输入 token，输入后正常 |
| W06 | 错误 token | 用错误 token 访问 | 仍为 401，不泄露会话信息 |
| W07 | 只读 | 点击终端并敲键盘；`curl -X POST 'http://127.0.0.1:7681/api/send?token=...'` | 页面不接受输入；POST 返回 405 |
| W08 | 跨源 Host | `curl -H 'Host: evil.example' 'http://127.0.0.1:7681/api/status?token=...'` | 403 |
| W09 | 中文与颜色 | 板子输出带 ANSI 颜色和中文的行 | 颜色正确，中文不乱码 |
| W10 | gap 标记 | 让板子连续输出超过 8 MiB，或把页面标签挂起一段时间再恢复 | 出现 `[ttypal] gap: lost N bytes`，之后继续实时 |
| W11 | 会话结束 | `ttypal stop -S board` | 页面显示 `session ended`，不再重连 |
| W12 | headless + 网关 | `--headless --web 0` 启动 | 启动输出含 `web=http://...`，URL 可正常打开 |
| W13 | attach + 网关 | `ttypal attach <平台>/<端点> --web 127.0.0.1:7682` | 浏览器能看到远端输出 |
| W14 | 多会话 cookie | 同一主机开两个会话，各自 `--web` 不同端口，在同一浏览器分别打开 | 两个页面都正常，互不串 token |
| W15 | 裸端口绑定 | `--web 7681` | 只监听 127.0.0.1；`ss -ltn` 中不是 0.0.0.0 |
| W16 | 查询已运行会话 | 另开终端执行 `ttypal web-url -S board` | 输出带 token 的 URL，浏览器打开即可看到同一会话 |
| W17 | JSON 契约 | `ttypal ls --json` / `ttypal version --json` | `ls` 的 `web` 字段无 token；`version` 的 capabilities 含 `web-url`、`web-dir` |
| W18 | headless 会话查询 | `--headless --web 0` 启动后执行 `ttypal web-url -S board` | 返回实际端口，URL 可打开 |
| W19 | 写入 | `--web-write` 启动后在页面输入 `uname -a` 回车 | 板子执行并返回结果 |
| W20 | 默认只读 | 不带 `--web-write` 时在页面敲键 | 板子无任何输入；服务端主动拒绝键盘帧 |
| W21 | 租约互斥 | 两个标签页打开同一会话 | 一个显示 `WRITE`，另一个显示 `OTHER TAB TYPING` 且无法输入 |
| W22 | 接管 | 在等待页点 `take keyboard` | 租约切换，原页面立即变为 `OTHER TAB TYPING` 并不能再输入 |
| W23 | 尺寸 | 持有租约时点 `match size`，随后在板子执行 `stty size` | 返回与浏览器终端一致的行数和列数 |
| W24 | 刷新移交 | 刷新持有租约的标签页 | 新页面自动重新获得 `WRITE`，不需要点接管 |
| W25 | 全屏程序 | `--web-write` 下在板子运行 `top`，用方向键和 `q` 操作 | 按键正确，退出后 shell 正常 |
| W26 | 目录页 | 两个会话分别 `--web` 不同端口，执行 `ttypal web --listen 127.0.0.1:7680`，打开启动行 URL | 列出两个会话，含端口、波特率、rx；`open console` 直达对应页面 |
| W27 | 目录模式标签 | 一个会话 `--web-write`，另一个不加 | 两行分别显示 `WRITE` 和 `READ-ONLY` |
| W28 | 目录鉴权 | 不带 token / 错误 token 打开目录；`curl -H 'Host: evil.example' '<目录URL>/'` | 401 表单；403 |
| W29 | 无控制台会话 | 一个会话不带 `--web`，再打开目录 | 该行显示 `no console` 和 `start it with --web` |
| W30 | 目录与 console cookie 共存 | 同一浏览器先开目录，再开两个不同端口的控制台 | 三者互不串 token，目录刷新后链接仍可用 |
| W31 | 桌面嵌入 | 桌面壳从 Sessions 打开一个会话标签 | iframe 内直接显示终端，不出现 token 表单；刷新标签仍可用 |

## launcher

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| U01 | 打开表单 | `ttypal launch` | 5 个配置页（本地/远程/Bridge/配对/高级）、说明面板、会话列表和按钮行显示正常 |
| U02 | 选择端口 | 方向键/鼠标切换 | 端口和 VID/PID 正确 |
| U03 | 前台启动 | 启动方式=前台直通，F5 | 表单退出，同窗口进入 raw console |
| U04 | 后台启动 | 启动方式=后台会话，F5 | 立即返回，`ttypal ls` 能看到会话 |
| U05 | 设置持久化 | 修改后退出再打开 | 设置保留 |
| U06 | bridge 字段 | 进入 Bridge 发布页 | 串口/连接档案/platform 下拉/endpoint/share/启动方式可编辑；平台来自 relay publish 权限 |
| U07 | 远程字段 | 进入远程连接页 | connection/platform/endpoint/启动方式可编辑 |
| U08 | 会话列表 | 开一个前台和一个 headless 会话 | 两条都显示，2 秒内刷新 |
| U09 | 停止会话 | 点选一行后 F9，确认 | 会话退出，列表刷新 |
| U10 | 鼠标 | 点击导航、字段、按钮 | 操作与键盘一致 |
| U11 | 小终端 | 80x24 下打开 | 主要字段和按钮仍可操作；内容超出时右侧显示滚动条 |
| U12 | 不适用页 | client 模式点进“远程连接”页，Enter 后连续 Tab | 不崩溃，页面标题提示“此页不生效” |
| U13 | 外部信号 | 运行中 `kill <pid>`（SIGTERM） | 进程退出，终端恢复（`stty -a` 正常、鼠标上报关闭） |
| U14 | 命令面板常显 | 修改任意参数 | 底部“当前命令”在 2 秒内更新，切页后立即更新 |
| U15 | 复制命令 | 按 F7 | 剪贴板收到完整命令（使用 --connection，不含 token）；无工具时尝试 OSC 52 |
| U16 | 配对 | 配对页粘贴邀请码，点“导入配对码” | connections.toml 出现对应档案，下拉框可选 |
| U17 | 多个配对 | 同一会话连续导入两个邀请码 | 两个档案都存在，bridge/attach 下拉框都能选择 |
| U18 | 选择档案 | 远程页/bridge 页切换 connection | 当前命令预览使用对应 `--connection` |
| U19 | 自动发现 | 打开远程连接页（relay 上有在线空闲 bridge） | 平台/Endpoint 下拉框自动出现可选值 |
| U21 | 按页启动 | 本地页 F5 / 远程页 F5 / Bridge 页 F5 | 分别启动 client / attach / client --bridge，不需要先选连接类型 |
| U24 | 各页会话名 | 在本地/远程/Bridge 页分别设置会话名并启动 | 启动命令各自带对应的 `--session`，互不覆盖 |
| U25 | 滚动条 | 缩小终端或打开字段较多的“高级”页 | 右侧出现滚动条，焦点移动时滚动块跟随 |
| U26 | 鼠标拖动滚动条 | 拖动滚动条滑块/点击轨道 | 表单跟随滚动，字段焦点移动到对应位置 |
| U22 | 串口跨页同步 | 本地页改串口/波特率，切到 Bridge 页 | Bridge 页显示同一串口和波特率 |
| U23 | bridge 平台自动发现 | 选择 tester 档案 | 平台下拉自动出现 `tester-01`，无需手输 |
| U20 | 刷新设备 | 在 bridge 上线前后点“刷新可选设备” | 在线空闲 endpoint 出现，离线/busy 不出现 |

## 远程串口

前提：relay 证书可用，`tokens.toml` 或 `credentials.d` 里有 publish/consume 凭证，或已用 `ttypal pair` 导入邀请码。

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| R01 | relay 启动 | `ttypal relay --config relay.toml` | 监听 TLS 端口 |
| R02 | bridge 上线 | `ttypal bridge lab-pc --endpoint sv15` 或 `--config` | relay 记录 bridge connected |
| R03 | attach 读写 | `ttypal attach lab-pc/sv15 --mode rw` | 收到板子输出，可发送命令 |
| R04 | 历史回放 | attach 前板子已有输出，attach 不带输入 | 先看到历史 |
| R05 | 断线重连 | 停 relay 再启动 | bridge 重连，attach 恢复，GAP 可见 |
| R06 | bridge 重启 | 重启 bridge | boot_id 变化，客户端重置并回放，不把断档当连续 |
| R07 | 只读 | `--mode ro` 后发送 | 本地拒绝，relay 记录 read_only |
| R08 | 未知 endpoint | attach 一个未上线的 endpoint | `offline`，可重试 |
| R09 | busy | 两个客户端 attach 同一 endpoint | 第二个返回 busy |
| R10 | bridge 离线 | `ttypal ctl -S board bridge off` 后 attach | `offline` |
| R11 | 运行时开启 | `ttypal ctl -S board bridge on ...` | relay 记录连接，attach 可用 |
| R12 | 租约 | 写租约过期/撤销 | 会话降级为只读并显示标记 |
| R13 | 同平台多 endpoint | 两个 bridge 进程发布 sv15/sv16 | 两个都可以同时在线和 attach |
| R14 | 自由命名 | `ttypal bridge lab-pc --endpoint my-board` | 不需要 relay 预注册名称 |
| R15 | 权限拒绝 | 用只有 consume 的凭证执行 bridge | relay 返回 `not_allowed` |
| R16 | 邀请码 | `relay invite` 后 `pair`，再 `bridge`/`attach` | 不需要再输入 relay/token/CA |
| R17 | 同机双角色 | 同一台机器同时跑 bridge 和 attach | 两个进程互不冲突 |
| R18 | 热发凭证 | 在线 bridge+attach 时执行 `relay credential add --name alice --consume 'lab-pc/*'` | 原会话不中断，新 attach 立即可用，`systemctl status` 的 NRestarts 不变 |
| R19 | 热吊销 | `relay credential revoke --name alice` 后新建 attach | 新握手返回 `auth`，已建立的会话继续运行 |
| R20 | 非法重载 | 把 credentials.d 里某个文件改坏后 reload | relay 不退出，旧凭证继续可用，日志有 reload failed |
| R21 | 目录凭证权限 | 以 relay 用户执行 add，查看文件 | 文件 0600、属主 ttypal，`relay invite` 能找到该凭证 |
| R22 | 重启持久化 | 新增凭证后 `systemctl restart` | 目录凭证仍在，bridge 自动重连 |

## 串口吞吐

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| H01 | RX 1 MiB | 板子 `head -c 1048576 /dev/zero \| tr '\0' 'A'` | SHA256 一致，无丢失 |
| H02 | TX 1 MiB | `serialprobe --payload` + 板子 `sha256sum` | 哈希一致 |
| H03 | 持续接收 | 10 MiB | 如有丢失，日志/API 中 GAP 可见 |
| H04 | 重新打开 | 拔插 USB | 5 次重试内插回自动恢复；超限后退出并明确报错 |
| H05 | 心跳 | 空闲 5 分钟 | session 保持可用 |

## 桌面壳（desktop/）

先构建捆绑目录。

Linux/macOS：

```bash
make -C desktop build  # purego + GTK3，无需 GTK 开发包；运行时需要 GTK3/WebKit2GTK 4.1
```

Windows（PowerShell，WebView2 运行时，无需 cgo/GTK）：

```powershell
cd desktop
mkdir build\bin -Force | Out-Null
go build -trimpath -ldflags "-H windowsgui" -o build\bin\ttypal-desktop.exe .
cd ..
go build -trimpath -o desktop\build\bin\ttypal.exe .\cmd\ttypal
.\desktop\build\bin\ttypal-desktop.exe
```

`build/bin/` 中同时存在内核和桌面壳（Windows 下为 `ttypal.exe` 与
`ttypal-desktop.exe`）。

| # | 测试点 | 操作 | 预期 |
|---|---|---|---|
| D01 | 列表与轮询 | 启动壳，另开 `ttypal client ... --headless` | 2 秒内出现会话；rx 随板子输出增长 |
| D02 | 启动会话 | 从下拉框选端口和波特率，勾选允许输入，start | 当前 launcher 标签变成该会话的控制台标签；可输入 |
| D03 | 默认可写 | 保持 Allow typing 勾选直接 start | 控制台显示 WRITE，键盘输入能到板子 |
| D03a | 取消勾选 | 取消 Allow typing 后 start | 控制台显示 READ-ONLY，键盘输入不到板子 |
| D03b | 勾选状态记忆 | attach 选 ro（自动取消勾选）再切回 rw；以及手动取消后切 ro/rw | 手动取消的勾选不会自己恢复；从未手动改过时切回 rw 会自动恢复勾选 |
| D04 | 打开已有会话 | 对已有 `--web` 会话点 open | 新增（或聚焦）会话标签并显示控制台和历史，不再开原生窗口 |
| D05 | 关闭主窗口即退出 | 关闭主窗口（无会话 / 只有本窗口启动的会话 / 混有外部终端启动的会话） | 无会话时直接退出；有会话时逐个列出名称、端口、波特率、pid，外部会话标注来源；可选“全部关闭并退出”“保持运行并退出”“取消”；停止失败时不退出并显示原因 |
| D06 | 关闭会话标签 | 关闭控制台标签 | 只关视图，会话仍在列表且板子继续运行 |
| D16 | 多标签流程 | 启动后确认首个标签是 launcher；点 `+` 新建 launcher；配置并 start；再开一个会话 | 每次 start 只转换当前标签；多个会话标签同时存在，切换时控制台保持连接 |
| D17 | 标签快捷键 | `Ctrl+T`、`Ctrl+W`、`Ctrl+Tab` | 新建 launcher、关闭当前标签、循环切换；关掉最后一个标签后自动出现新的 launcher 标签 |
| D18 | 端口/波特率下拉 | 打开 launcher，展开 Port 和 Baud；插拔 USB 串口后点 refresh | Port 列出内核枚举的串口及 VID:PID；Baud 列出常用频率；refresh 后新增设备出现；custom… 可输入非列表值 |
| D19 | 旧内核回退 | 用不支持 `ports-json` 的旧内核启动壳 | Port 自动变成文本框并提示核心不支持枚举；start 仍可用 |
| D20 | 配对 | Pair 页粘贴完整 `ttypal://pair/...`（长邀请码）并导入 | 文本域能完整显示/换行邀请码；成功后提示 profile，Remote/Bridge 的 Connection 下拉出现新档案 |
| D21 | 远程 attach | Remote 页选档案，刷新 catalog，选在线空闲平台/endpoint，Attach | 当前标签变成远程会话控制台；ro 模式时浏览器输入禁用 |
| D22 | Bridge 发布 | Local 选串口/波特率，Bridge 页选档案/平台，填 endpoint，Start bridge | 当前标签变成该串口会话的控制台；relay 上能看到发布的 endpoint |
| D23 | 日志目录默认值 | 打开 Advanced 页看 Log directory | 输入框中是内核实际默认路径（如 `/home/<user>/.local/state/ttypal/logs`），可直接选中复制；清空后仍回退到内核默认 |
| D24 | 端口自动解析 | 打开 Local serial 页；有多个 USB 串口时看 Port 下拉和提示 | 默认显示具体端口而不是 `auto`；提示说明 auto 是否唯一；`auto` 选项标签显示解析结果或歧义原因 |
| D25 | 键盘租约 | `--web-write` 会话在两个浏览器标签打开同一控制台 | 一个显示 `WRITE`，另一个显示 `OTHER TAB TYPING` + `take keyboard`；点击后租约切换 |
| D26 | 结束后租约状态 | 控制台打开时从 Sessions 页 stop 会话 | 页面变红显示 `SESSION ENDED`；`OTHER TAB TYPING`/`take keyboard` 隐藏，不再出现点了没反应的按钮 |
| D27 | 重新加载 | 会话仍存活时点会话页底部 `reload`；再 stop 后点一次 | 存活时重新取 `web-url` 并重连；stop 后显示 `Session ended` 并提示 reload 不能复活会话 |
| D07 | 内核缺失/过旧 | `TTYPAL_BIN=/bin/false` 启动；或指向旧版 | 窗口仍打开，横幅显示可操作错误，start 禁用 |
| D08 | 内核查找优先级 | 分别准备：`TTYPAL_BIN`、解包目录、壳同目录、`PATH` 四个不同版本 | 依次优先 `TTYPAL_BIN` > 解包副本 > 壳同目录 > `PATH`；每次启动日志打印实际使用的路径 |
| D09 | 非 loopback 拒绝 | 手工把 discovery 的 `web` 改成非 loopback | open 失败，不开窗 |
| D10 | 无控制台会话 | 列表里存在不带 `--web` 的会话 | open 按钮禁用并提示 |
| D11 | 首启自解包 | 清空 `~/.local/share/ttypal`，用新 `HOME` 启动发布包 | 首启解出 `ttypal` 和 `ttypal-launcher`；`command -v ttypal ttypal-launcher` 命中；`ttypal version --json` 与壳同版本 |
| D12 | 升级后 CLI | 在同一 `HOME` 下换成新版本发布包启动，再执行 `ttypal version` | 解包副本和 skill 一起更新；PATH 里没有重复项；旧会话仍可 `ttypal ls` |
| D13 | PATH 不可写降级 | 把 `PATH` 限制为只读目录后启动 | 窗口正常打开，横幅显示无法加入 PATH 的提示；桌面功能不受影响 |
| D14 | 卸载与恢复 | `ttypal skill uninstall`，再手工删除解包目录和链接 | skill 恢复为之前的 `SKILL.md.bak`；没有残留 manifest/链接；卸载只删自己创建的文件 |
| D30 | cskills 共存 | 用 `cskills add ttypal -g` 装好 skill 后启动发布包 | `SKILL.md` 变为内置版本；`.cskills-meta.json` 的 `fileHashes` 更新、`version`/链接不变；`cskills sync` 不报本地修改 |
| D31 | 运行中升级 | 用解包副本跑着会话，换上新的发布包启动 | 运行中的文件无法替换时横幅提示，旧会话不受影响；停掉会话后再启动即更新 |
| D32 | Windows 用户 PATH | 首次启动发布包，重开一个终端执行 `ttypal version` | `%LOCALAPPDATA%\ttypal\bin` 只出现一次；新终端能直接运行；不弹命令行窗口 |
| D33 | 表单状态持久化 | 改端口/波特率/会话名/高级选项/勾选状态，关闭壳再启动 | 新窗口的 launcher 预填上次的值；端口已拔出时回退到 `auto` 或 `custom…` |
| D34 | 新标签继承 | 改完设置后点 `+` 新建 launcher | 新标签与当前表单一致，而不是模板默认值 |
| D15 | Windows 本地构建 | 按上面的 PowerShell 命令构建并启动 | 主窗口正常打开；start → 控制台标签 → stop → 关闭主窗口退出全流程通过，无残留会话 |
| D28 | 无控制台窗口 | 在资源管理器双击 `ttypal-desktop.exe`，并执行 start/open/stop | 全程不弹出命令行窗口（包括启动时探测内核、轮询 `ls` 和停止会话） |
| D29 | 窗口标题跟随标签 | 在 launcher 点 Start session，再切换到其他标签、切回会话标签 | 标题栏立即变为 `<会话名> — ttypal desktop`；launcher 标签显示 `New session — ttypal desktop` |
| D35 | Windows 解包文件名 | 在已有旧版无扩展名副本的机器上首次启动发布包 | `%LOCALAPPDATA%\ttypal\bin` 中的工具带 `.exe` 后缀；旧的无扩展名副本被清理；窗口不报 “no usable ttypal binary”，状态栏显示内核版本 |

2026-12-09 已在 Windows 11（amd64、Go 1.27.4、WebView2）验证 D15，并顺带跑通
D03/D05 的 Windows 变体：COM5 @ 115200，`go test ./...` 与 `TestLiveSession`
通过；GUI 启动只读会话、打开控制台标签（LIVE、READ-ONLY）、停止并关闭主窗口退出。
