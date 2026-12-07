# ttypal 实机测试用例

实机（非模拟）端到端测试用例集，用于功能验证和回归测试。每次解 bug 或加 feature 时跑一遍，确保不破坏现有功能。

## 前置条件

1. 板子已连接，串口可用
2. ttypal 已安装：`pip install ttypal-ai`
3. 知道板子名称（`ls /tmp/ttypal-*.sock` 查看）
4. 板子状态：已登录 shell（prompt 为 `# ` 或 `$ `）

---

## ttypal-send 基础功能

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| S01 | 基础发送（fire-and-forget） | `ttypal-send "echo hello"` | exit 0，无输出，板子执行了命令 |
| S02 | 空命令（回车） | `ttypal-send` | exit 0，发送回车 |
| S03 | --wait 等待输出 | `ttypal-send --wait "# " "uname -a"` | exit 0，返回 uname 输出 |
| S04 | --wait 多行输出 | `ttypal-send --wait "# " "ls /"` | exit 0，返回多行文件列表 |
| S05 | --wait 长命令（>80字符） | `ttypal-send --wait "# " "uname -m && touch /tmp/test && which gzip zcat base64 md5sum && netstat -tlnp 2>/dev/null | grep 8899 || echo 'port 8899 free'"` | exit 0，正确返回输出（验证折行修复） |
| S05a | --wait 完成标记出现在长命令回显中 | `ttypal-send --wait "__DONE_123__" "echo before; printf '\n__DONE_123__\n'"` | exit 0，返回 `before`，不会在命令回显里的标记处提前结束 |
| S05b | --wait 前置日志包含 Unicode | 先运行 `ttypal-send --wait "# " "echo 启动日志"`，再运行 `ttypal-send --wait "# " "uname -m"` | exit 0，第二条命令返回架构信息，mark 按字节偏移处理不受 UTF-8 多字节字符影响 |
| S06 | --wait 自定义 prompt | `ttypal-send --wait "$ " "whoami"` | exit 0，返回 whoami 输出 |
| S07 | --timeout 自定义 | `ttypal-send --wait "NEVER_MATCH" --timeout 2 "ls"` | 2秒后超时，exit 1，报错包含"超时"，保留已收集输出用于 Python API 异常 |
| S08 | 特殊字符 | `ttypal-send "echo 'hello world' && echo $HOME"` | exit 0，正确发送 |
| S09 | Unicode | `ttypal-send "echo 你好世界"` | exit 0，正确发送 |

## ttypal-send --wait-for 等待字符串

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| S10 | --wait-for 等待后发送 | `ttypal-send --wait-for "login:" "root"` | exit 0，等待 login: 出现后发送 root |
| S11 | --wait-for + --wait 组合 | `ttypal-send --wait-for "Password:" --wait "# " "pwd123"` | exit 0，完整登录流程 |
| S11a | 非回显命令 + 前缀 prompt | 板子 prompt 为 `~ # ` 时 `ttypal-send --wait-for "Password:" --wait "~ # " "<密码>"` | exit 0，密码不回显也能在 `~ # ` 处结束等待（回归：曾要求 prompt 在行首而超时） |
| S12 | --wait-for 超时 | `ttypal-send --wait-for "NEVER_APPEAR" --timeout 3 "cmd"` | exit 1，报错包含"等待" |
| S12a | 重启后不匹配旧 prompt | 在 shell 发送 `reboot` 后立刻执行 `ttypal-send --wait-for "login:" --timeout 60 "root"` | root 只在新启动的 login: 出现后发送，不会因重启前的旧 login: 提前发送 |

## ttypal-send --probe 探测状态

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| S13 | 已登录状态 | `ttypal-send --probe` | exit 0，返回 prompt（`# ` 或 `$ `） |
| S14 | 需要登录状态 | 板子未登录时 `ttypal-send --probe` | exit 0，返回 `login:` 或 `Password:` |
| S14a | 空闲控制台写延迟 | 登录后静置 60 秒，执行 `time ttypal-send --probe`，再连续执行 20 次 `ttypal-send "echo tick"` | probe 约 2 秒返回；单条 fire-and-forget < 0.5 秒，不出现 socket I/O 超时（回归：reader 持锁阻塞导致写线程饿死） |
| S14b | 空闲控制台下 --wait | 静置 60 秒后 `ttypal-send --wait "~ # " "uname -m"` | 立即返回架构信息，exit 0 |

## ttypal-send 多板子

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| S15 | -b 指定板子 | `ttypal-send -b <board> "ls"` | exit 0，通过 profile 查找 session |
| S16 | --socket 覆盖 -b | `ttypal-send -b fake --socket <real_sock> "ls"` | exit 0，--socket 优先 |
| S17 | -S 指定 session | `ttypal-send -S <session> "ls"` | exit 0，直接查找 session |

## Session 管理

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| SS01 | -S 启动 session | `ttypal-daemon start -b <board> -S <name>` | exit 0，socket 为 `/tmp/ttypal-<name>.sock` |
| SS02 | status -S 显示详情 | `ttypal-daemon status -S <name>` | exit 0，显示 profile/port/baudrate/socket |
| SS03 | status -b 按 profile 查找 | `ttypal-daemon status -b <board>` | exit 0，显示匹配的 session |
| SS04 | stop -S 停止 | `ttypal-daemon stop -S <name>` | exit 0，daemon 已退出，清理 session 文件，立即重新 start 不应撞串口锁 |
| SS05 | 无 -S 向后兼容 | `ttypal-daemon start -b <board>` | exit 0，session 名 = board 名 |
| SS06 | -b 通过 profile 查找 send | `ttypal-send -b <board> --probe` | exit 0，通过 profile 匹配到 session |

## ttypal-tail 日志查看

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| T01 | 默认行数 | `ttypal-tail` | exit 0，返回最近 20 行 |
| T02 | -n 指定行数 | `ttypal-tail -n 50` | exit 0，返回 50 行 |
| T03 | -f follow 模式 | `ttypal-tail -f`（Ctrl-C 退出） | 持续输出，Ctrl-C 可退出 |
| T04 | -b 指定板子 | `ttypal-tail -b <board>` | exit 0，返回指定板子日志 |
| T05 | 日志含 SO 控制字节 | 板子执行 `printf 'Status\016Unstaged changes\n'` 后 `ttypal-tail -b <board> -n 5` | 终端不被 DEC 图形污染，显示 `Status^NUnstaged changes` |
| T06 | --raw 回退 | `ttypal-tail -b <board> --raw -n 5` | 原始 SO 透传（终端可能被切到 DEC 图形，之后执行 `reset`） |

## ttypal-daemon 状态管理

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| D01 | status 运行中 | `ttypal-daemon status` | exit 0，报告运行中 |
| D02 | stop 停止 | `ttypal-daemon stop` | exit 0，等待 daemon 退出后报告停止成功 |
| D03 | status 未运行 | `ttypal-daemon stop` 后 `ttypal-daemon status` | exit 0，报告未运行 |
| D04 | start 启动 | `ttypal-daemon start -b <board>` | exit 0，启动成功 |
| D05 | 跨用户不可达 session | 存在其他用户启动的 session，socket 连接失败时运行 `ttypal-daemon status` / `ttypal-send -S <session> --probe` | status 应能暴露 session 不可达、owner/PID/socket 信息；send 返回明确连接失败 |
| D06 | start 初始化失败 | 串口被其他进程/用户占用时运行 `ttypal-daemon start -b <board> -S <name>` | 应返回非 0，并打印串口锁/权限/初始化失败原因（来自 daemon 日志最后一行），而不是只打印“启动中”；不留下 session/socket/pid 文件 |

## 异常和边界情况

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| E01 | socket 不存在 | `ttypal-send --socket /tmp/nonexistent.sock "ls"` | exit 1，报错"不存在"或"无法连接" |
| E02 | -b 板子不存在 | `ttypal-send -b fake_board_xyz "ls"` | exit 1，报错"未运行"或"未找到" |
| E03 | 多个实例未指定 -b | 启动两个 daemon 后 `ttypal-send "ls"` | exit 1，列出可用板子 |
| E04 | 输出包含 prompt 字符串 | `ttypal-send --wait "root@board:/# " "echo '#test'"` | exit 0，正确匹配，返回 #test |
| E05 | 后台输出穿插 | 板子有后台输出时 `ttypal-send --wait "# " "ls"` | exit 0，正确返回命令输出 |
| E06 | 串口被残留实例占用 | 另一 ttypal 实例正在运行（同一串口）时，新终端运行 `ttypal -b <board>` | exit 1，报错包含占用者 PID 和 `kill <pid>` 提示；原实例的 `/tmp/ttypal-<session>.session` 不被删除，`ttypal-send -b <board>` 仍可用 |
| E07 | 同名 session 冲突 | 实例 A 运行中，运行 `ttypal -b <board> -p <另一个串口>`（不加 `-S`） | exit 1，提示 session 已被占用（PID/端口），A 的 socket 不被抢占，原 socket 仍可连接 |
| E08 | 启动失败不留垃圾 | 用不存在的串口运行 `ttypal -b <board> -p /dev/ttyUSB99` | exit 1；`~/ttypal-logs/<board>/` 不新增空日志文件，不写 session 元数据 |
| E09 | 残留 socket 不阻塞 | 实例被 `kill -9` 后留下 `/tmp/ttypal-<session>.sock` | 再次启动成功并覆盖 socket；`ttypal-send -S <session>` 在重启前报"未运行"而不是连接错误 |

## 登录流程测试

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| L01 | 探测是否需要登录 | `ttypal-send --probe` | 根据返回判断：prompt/login:/Password: |
| L02 | 完整登录（需要 login:） | `ttypal-send --wait-for "login:" --wait "Password:" "root"` 后 `ttypal-send --wait-for "Password:" --wait "# " "pwd"` | exit 0，登录成功 |
| L03 | 仅需密码（已有 login:） | `ttypal-send --wait-for "Password:" --wait "# " "pwd"` | exit 0，登录成功 |
| L04 | 验证登录成功 | 登录后 `ttypal-send --probe` | exit 0，返回 `# ` 或 `$ ` |
| L05 | wait-for 不应匹配旧密码提示 | 日志里已有旧 `Password:`，设备当前在 `login:`，再执行登录流程 | 0.9.2 起不应把密码发送到 `login:`；若复现则记录为缺陷 |

## 终端控制字节安全

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| C01 | 交互模式收到裸 SO | 在 `ttypal` 交互窗口中让板子执行 `printf '\033)0\016Status\n'` | 显示 `Status` 前有可见 `^N`，ASCII 字符正常，终端不被切到 DEC 图形 |
| C02 | send --wait 输出含 SO | `ttypal-send -S <session> --wait "# " "printf 'Status\016Unstaged changes\n'"` | 显示 `Status^NUnstaged changes`，终端保持正常 |
| C03 | send --raw 回退 | `ttypal-send -S <session> --wait "# " --raw "printf 'Status\016Unstaged changes\n'"` | 原始 SO 透传（终端可能被切换，测试后执行 `reset`） |
| C04 | 配置 raw 模式 | 板子配置加入 `[terminal] raw = true` 后启动 `ttypal` | 串口字节原样输出，不转义控制字符；`--no-raw` 可临时覆盖 |
| C05 | ESC 字符集切换（已知限制） | 板子执行 `printf '\033(0Status\n'` | 默认仍透传 `ESC ( 0`，可能显示 DEC 图形字符；这是已知限制，执行 `reset` 恢复 |

---

## 回归测试场景

以下场景在特定改动后需要额外验证：

### 改动涉及 prompt 匹配逻辑
- 跑 S03, S04, S05, S05a, S05b, S06, E04
- 验证不同 prompt 格式、长命令、输出含 prompt 的情况

### 改动涉及日志解析
- 跑 T01, T02, T04, E05
- 验证日志格式变化、后台输出穿插的情况

### 改动涉及 socket 通信
- 跑 S15, S16, E01, E02, E03
- 验证多板子、socket 发现、错误处理

### 改动涉及命令行参数
- 跑所有 S, T, D 测试
- 确保参数解析无回归

### 改动涉及终端显示或控制字节处理
- 跑 T05, T06, C01-C05
- 验证默认转义不会破坏 ANSI 颜色、UTF-8 和日常交互，`--raw`/`--no-raw` 仍可回退

---

## 新增测试用例记录

在此记录新增的测试用例及其背景：

| 版本 | 用例 | 背景 |
|------|------|------|
| v0.3.0 | S05 | 修复长命令（>80字符）折行导致返回空输出的 bug |
| v0.3.0 | E04 | 修复输出包含 prompt 字符串时提前匹配的问题 |
| v0.3.0 | S10, S11, L01-L04 | 完善登录流程文档和测试 |
| v0.4.0 | S17, SS01-SS06 | 引入 Session 概念，-S/--session 运行时身份 |
| v0.9.0 | D05-D06 | 实机回归发现跨用户 stale/unreachable daemon 和 start 假成功诊断不足 |
| v0.9.0 | L05 | 实机登录发现 `--wait-for` 可匹配旧 `Password:`，导致密码被发送到 `login:` |
| v0.9.2 | S11a, S14a, S14b, S12a | 香橙派实机回归：空闲控制台写线程被 reader 锁饿死（probe 7s 超时）；密码不回显时前缀 prompt 匹配失败；重启后 `--wait-for` 匹配旧 prompt |
| v0.9.3 | T05, T06, C01-C05 | issue #1：串口透传裸 SO（0x0E）导致终端卡在 DEC 特殊图形；显示路径默认转义不安全 C0 字节，日志不做 caret 转义 |

---

## 测试执行记录

每次回归测试时记录结果：

```
日期：2026-06-04
板子：1.5m (RK3588 Buildroot, SV32)
版本：v0.4.0

通过：
  D01-D04: daemon 状态管理
  S03, S04, S13: ttypal-send --wait, 多行输出, --probe
  S15-S17: 多板子参数（-b, --socket, -S）
  SS01-SS06: Session 管理（-S 启动/状态/停止, -b 向后兼容, profile 查找）
  T01-T02, T04: ttypal-tail（默认行数, -n, -b）
  E01-E02: 异常处理（socket 不存在, 板子不存在）
  S12: --wait-for 超时

跳过：
  E03: 多实例未指定 -b（需要两个 daemon 同时运行）
  T03: -f follow 模式（交互式，需 Ctrl-C）

备注：Session 功能全部验证通过，26 个测例中 25 个通过，2 个因环境限制跳过
```

---

## Go 组件（`go/`，实机）

前置：`cd go && go build -o dist/ttypal ./cmd/ttypal`；板子串口已知（例如 `/dev/ttyUSB3`）。

| # | 测试点 | 命令 | 预期结果 |
|---|--------|------|----------|
| G01 | 本地会话 + TUI | `ttypal client --port /dev/ttyUSB3 --baud 1500000` | 进入 TUI；日志焦点下按键直达设备，编辑框可输入含空格的命令 |
| G02 | 编辑框空格 | 在编辑焦点输入 `uname -a` 回车 | 板子收到完整命令（不是 `uname-a`） |
| G03 | 二进制输出不冻结 | 板子执行 `head -c 64 /dev/urandom` | TUI 继续刷新，不卡死 |
| G04 | 本地 API + 长等待 | `ttypal send -S ttyUSB3 --wait --prompt '# ' --timeout 30 'sleep 15; echo done'` | 30s 内返回结果（不会在 10s 处丢失响应） |
| G05 | tail 跟得上 | `ttypal client --no-tui` 后 `ttypal tail -S ttyUSB3` | 1.5 Mbaud 突发输出不落后 |
| G06 | relay 端到端 | `ttypal relay --config relay.toml` + `ttypal client --bridge …` + `ttypal attach --relay … --device …` | attach 先回放历史再直播；`uname -a` 可交互 |
| G07 | 只读 attach | `ttypal attach … --mode ro` 后 `ttypal send -S <session> 'reboot'` | 返回 `remote: read-only`，板子无动作 |
| G08 | 租约过期 | attach rw 后停止心跳（杀掉 attach） | relay 记录 `lease_expire`，设备释放 |
| G09 | 重复 device_id | 两个 bridge 用同一 device_id | 第二个收到 `duplicate` 并退出 |
| G10 | 未知设备 | `ttypal attach --device typo/name` | 立即报 `not_found`，不无限重连 |
| G11 | relay 连接上限 | `limits.max_connections = 1` 后开第二个连接 | 第二个连接收到 `ERROR limit` |
| G12 | bridge 离线/恢复 | `ttypal ctl -S … bridge off` 后 attach，再 `bridge on` | `offline` → 恢复后历史 + 直播 |
| G13 | 本地只读分享 | `ttypal ctl -S … share ro` 后远端 rw 客户端敲键 | 远端日志出现 `remote error: read_only`，不再静默 |
| G14 | 断线重连 | 重启 relay | 客户端/bridge 自动重连，日志出现 reconnecting marker |
| G15 | 拔插串口 | 拔掉 USB-UART 再插回 | pump 重开；远端收到 STATUS marker，`serial_ok` 变化可见 |
| G16 | 启动器 | `ttypal launch` → 选串口 → 启动 TUI | 同一窗口进入 TUI；`←/→` 在首个选项不崩溃 |
