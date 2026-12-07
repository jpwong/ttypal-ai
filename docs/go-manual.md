# ttypal Go 版使用手册

ttypal 是一个 Go 单文件程序，用来把串口"用起来"：本地交互、记日志、给脚本/AI
发命令，以及通过 relay 把测试机上的串口共享给远程开发机。

- 适用版本：0.10 及以后（`ttypal version` 显示 `0.10.x`）
- 命令：`ttypal`（bridge / relay / client / attach / launch / send / tail / status / ctl）
- 设计背景：`docs/remote-serial-design.md`；组件状态：`go/README.md`
- AI 代理用：`.agents/skills/ttypal/SKILL.md`

> Python 版（PyPI `ttypal-ai`）已冻结。本手册讲 Go 版；两者的差异和迁移见第 8 节。

---

## 1. 安装

### 1.1 GitHub Releases（推荐）

每个 release 提供 `windows/amd64`、`linux/amd64`、`linux/arm64`、
`darwin/amd64`、`darwin/arm64` 的 tar.gz（Windows 是 zip），以及 `checksums.txt`、
deb/rpm 包。

```sh
version=0.10.0
curl -LO "https://github.com/jpwong/ttypal-ai/releases/download/v${version}/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

Windows 测试机：解压 zip，`ttypal.exe` 和 `ttypal-bridge.exe` 都在里面。

```powershell
copy ttypal-bridge.toml.example ttypal-bridge.toml   # 填 relay/token/device
.\ttypal.exe bridge --config ttypal-bridge.toml
```

> Windows 二进制目前没有 Authenticode 签名，SmartScreen 可能拦截。正式铺开前请签名，
> 或把哈希加入内网白名单。

### 1.2 deb / rpm（relay 主机）

```sh
sudo dpkg -i ttypal_0.10.0_linux_amd64.deb
# 或者：sudo rpm -i ttypal_0.10.0_x86_64.rpm
```

包内容：`/usr/bin/ttypal`、`/etc/ttypal/*.example`、
`/usr/lib/systemd/system/ttypal-relay.service`（**安装但不会自动启用**）。

### 1.3 go install

```sh
GOBIN=~/.local/bin go install github.com/jpwong/ttypal-ai/go/cmd/ttypal@latest
```

模块在 `go/` 子目录，所以需要 `go/vX.Y.Z` 形式的 tag；仓库里普通的 `vX.Y.Z`
是 Python 的发布 tag，`go install` 解析不到。

### 1.4 从源码构建

```sh
cd go
go build -trimpath \
  -ldflags "-s -w -X github.com/jpwong/ttypal-ai/go/internal/version.Version=$(git describe --tags --always)" \
  -o ~/.local/bin/ttypal ./cmd/ttypal
```

---

## 2. 快速开始：本地串口

```sh
# 全屏 TUI（终端里默认就是这个）
ttypal client --port /dev/ttyUSB0 --baud 115200
ttypal --port /dev/ttyUSB0 --baud 115200          # 等价简写

# 纯控制台（stdin 直通串口，Ctrl-] 退出）
ttypal client --port /dev/ttyUSB0 --baud 115200 --raw

# 只打印设备输出，不接管键盘（适合脚本/日志）
ttypal client --port /dev/ttyUSB0 --baud 115200 --no-tui --follow

# 常驻但不打印：只为了提供会话和控制 socket
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --no-tui --follow=false
```

常用参数：

| 参数 | 说明 |
|---|---|
| `--port` | 设备名；`auto`（默认）要求恰好一个 USB 串口 |
| `--vid/--pid/--serial` | `auto` 时的 USB 过滤条件 |
| `--baud` | 默认 1500000 |
| `--session` | 会话名，后续命令用 `-S` 引用；默认取端口名 |
| `--profile` | 只是一个标签，用于会话查找，不是板子配置 |
| `--last-n` | 启动时回放多少历史字节（client 默认 0 = 只看实时） |
| `--share rw\|ro` | 本地共享给远端时的读写模式（默认 rw） |
| `--duration` | 运行指定时间后退出 |
| `--log-dir` | 覆盖日志目录 |
| `--no-api` | 不启动本地控制 socket |

日志默认写到：

- Linux：`~/.local/state/ttypal/logs`
- macOS：`~/Library/Logs/ttypal`
- Windows：`%LOCALAPPDATA%\ttypal\logs`

文件名为 `client-<端口>-<时间戳>.log`；TUI 模式额外有 `.debug.log`（诊断信息不会打到屏幕上）。

> 同一个串口只能被一个进程打开。第二个 `ttypal client` 不会立刻报错，而是一直重试
> 打开失败，看起来像"没有输出"。先确认没有旧会话：`fuser -v /dev/ttyUSB0`。

---

## 3. 会话与控制

每个会话都在运行 `ttypal client`/`attach` 的进程里，提供一个 JSON 控制 socket：

- Linux/macOS：`$XDG_RUNTIME_DIR/ttypal-<session>.sock`（未设时 `/tmp`）
- Windows：`127.0.0.1:<随机端口>`，端口和 token 写在 `%TEMP%\ttypal-<session>.session`

`.session` 文件记录 socket 路径、PID、端口、波特率；控制 socket 权限是 0600。

```sh
# 列出会话
ls -l "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session

# 状态（session/port/baud/rx_seq/share/bridge/log/socket）
ttypal status -S board
ttypal status -S board --json

# 发命令
ttypal send -S board 'uname -a'                       # 不等回显
ttypal send -S board --wait --prompt '# ' 'uname -a'  # 等 prompt
ttypal send -S board --wait --prompt '__DONE__' 'echo a; uname -m; echo __DONE__'
ttypal send -S board --expect 'login: ' 'root'        # 等文本再发
ttypal send -S board --expect 'Password: ' --wait --prompt '# ' 'secret'

# 当前控制台内容（发一个回车，返回收到的文本）
ttypal ctl -S board probe

# 跟日志
ttypal tail -S board                    # 默认最后 4 KiB 然后持续跟随
ttypal tail -S board --last 8192 --follow=false

# 运行时控制
ttypal ctl -S board share ro            # 本地共享切只读
ttypal ctl -S board bridge on --relay tls://relay:7443 \
  --device tester-01/sv15 --token "$TTYPAL_BRIDGE_TOKEN"
ttypal ctl -S board log
```

说明：

- `send` 会自动补 `\r\n`，不要自己在命令里加 `\n`。
- `--timeout` 用 Go 时长写法（`30s`、`2m`），默认 10s；上限 1 小时。
- `--wait` 超时会退出码 1，并打印已收到的部分输出。
- prompt 匹配是子串匹配，并且会**跳过命令回显里的匹配**（`echo __DONE__` + prompt
  `__DONE__` 会等到真正的输出行）。
- 想用别的语言接控制 socket，就是"一行 JSON 请求 / 一行 JSON 响应"：

  ```json
  {"cmd":"send_wait","data":"uname -a","prompt":"# ","timeout":10}
  {"status":"ok","output":"..."}
  ```

  支持的命令：`send`、`send_wait`、`expect_send`、`expect_send_wait`、`probe`、
  `status`、`log`、`share`、`bridge`。

> Windows 的 loopback TCP 端点要求 token（在 `.session` 文件里），Go 的 CLI 会自动带上。
> 只有冻结的 Python 客户端才需要 `TTYPAL_API_NO_AUTH=1`；不要在正常使用中开这个。

---

## 4. TUI 操作

| 操作 | 效果 |
|---|---|
| `Ctrl-G` | 切换"日志焦点 / 编辑框" |
| `Alt-B` 或 `F2` | 开关桥接（bridge on/off） |
| `Alt-S` 或 `F3` | 切换共享 `rw`/`ro` |
| `Alt-Q`、`F10`、`Ctrl-]` | 退出 |
| `PgUp` / `PgDn` / `End` | 翻页 / 回到实时 |
| 鼠标滚轮 | 翻日志 |
| 点击日志区 / 输入行 | 切到日志焦点 / 编辑焦点 |
| 点击工具栏 | `[Bridge]` `[Share]` `[焦点]` `[Clear]` `[Quit]` |

- **日志焦点**（默认在 attach 里是编辑框，client 默认是编辑框；按 `Ctrl-G` 切）：所有按键
  原样发给设备，板子上的 Tab 补全、方向键、`Ctrl-C`、readline 行为都保留。
- **编辑框**：本地编辑，`Enter` 发送整行，`Backspace` 和上下键历史是本地行为；可以正常
  输入带空格的命令。

---

## 5. 远程串口

### 5.1 拓扑

```text
测试机 Windows                内网 relay               开发机
┌──────────────┐            ┌─────────────┐         ┌──────────────┐
│ ttypal bridge│── TLS ────►│ ttypal relay│◄─ TLS ──│ ttypal attach│
│  /dev/ttyUSB0│  主动连出   │  鉴权/转发   │  主动连出 │   TUI/日志    │
└──────────────┘            └─────────────┘         └──────────────┘
```

bridge 和 attach 都主动连 relay，只有 relay 需要固定地址。relay 不保存历史：历史在
bridge 的 ring 里，attach 时按 `last_n`/`from_seq` 回放。

### 5.2 relay（Linux 服务器）

```toml
# /etc/ttypal/relay.toml
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "/etc/ttypal/relay.crt"
tls_key = "/etc/ttypal/relay.key"

[auth]
tokens_file = "/etc/ttypal/tokens.toml"

[limits]
max_connections = 256
client_queue_bytes = 524288
heartbeat_s = 5
heartbeat_timeout_s = 15
lease_ttl_s = 30
max_frame = 65536
max_clients_per_device = 1     # 暂不支持多消费者
max_replay_bytes = 4194304

[log]
level = "info"
file = "/var/log/ttypal/relay.log"
audit = true
```

```toml
# /etc/ttypal/tokens.toml   必须是 0600，且 token 不能重复、不能用 REPLACE_ 开头
[devices."tester-01/sv15"]
token = "换成设备token"
clients = ["alice", "bob"]      # 可选：只允许这些 client

[clients.alice]
token = "换成alice的token"
devices = ["tester-01/*"]       # path.Match 语法，* 不跨 /
mode = "rw"

[clients.bob]
token = "换成bob的token"
devices = ["tester-01/*"]
mode = "ro"                     # 省略 mode 也等于 ro
```

```sh
# 证书：内网 CA 签发；本地测试可以自己生成
go run ./cmd/certgen --out ./certs --host 127.0.0.1

# 先自检配置，再启动
ttypal relay --config /etc/ttypal/relay.toml --diagnose
ttypal relay --config /etc/ttypal/relay.toml

# systemd（deb 已安装 unit，但需要先建用户/目录/配置）
sudo useradd --system --no-create-home --shell /usr/sbin/nologin ttypal
sudo install -d -o ttypal -g ttypal -m 0750 /var/log/ttypal
sudo systemctl enable --now ttypal-relay
```

配置校验规则：`heartbeat_timeout_s > heartbeat_s`、`lease_ttl_s > heartbeat_timeout_s`、
`max_frame <= 65536`、`max_clients_per_device` 必须是 1。启动时会警告 tokens 文件权限过宽、
未知配置项和过小的队列。

### 5.3 bridge（测试机）

```toml
# ttypal-bridge.toml（放在 exe 同目录；或者 --config 指定）
[relay]
url = "tls://relay.corp.example:7443"
token = "换成设备token"          # 也可以用环境变量 TTYPAL_BRIDGE_TOKEN
device_id = "tester-01/sv15"
ca_file = "C:\\ProgramData\\ttypal\\corp-ca.pem"
# server_name = "relay.corp.example"

[serial]
port = "auto"
baud = 1500000
data_bits = 8
parity = "none"
stop_bits = 1
flow = "none"
dtr = false
rts = false

[buffer]
history_bytes = 8388608
max_data_bytes = 16384
max_replay_bytes = 4194304

[reconnect]
min_delay_ms = 500
max_delay_ms = 30000
heartbeat_s = 5
heartbeat_timeout_s = 15
```

```sh
ttypal bridge --config ttypal-bridge.toml --diagnose   # 打印解析后的配置、串口列表、auto 选择结果
ttypal bridge --config ttypal-bridge.toml
```

也可以不单独跑 bridge，而是让本地会话直接共享：

```sh
ttypal client --port COM5 --baud 1500000 \
  --bridge --bridge-relay tls://relay:7443 \
  --bridge-device tester-01/sv15 --bridge-token "$TTYPAL_BRIDGE_TOKEN"
```

### 5.4 attach（开发机）

```sh
export TTYPAL_REMOTE_TOKEN='alice的token'     # 比 --token 更安全
ttypal attach --relay tls://relay:7443 --device tester-01/sv15 --mode rw

ttypal attach ... --raw            # 纯控制台
ttypal attach ... --no-tui         # 只打印
ttypal attach ... --last-n 1048576 # 首次回放 1 MiB
ttypal attach ... --mode ro        # 只读：TX 会被本地拒绝
ttypal attach ... --session board  # 固定会话名，便于 send/tail
```

- 断线自动重连（0.5s→10s，带抖动），日志里会写
  `[ttypal] remote disconnected; reconnecting`。
- 回放先于直播；按 seq 去重并检测缺口。
- 板子重启（`boot_id` 变化）会写 `remote stream reset (boot changed)`，并从
  `last_n` 重新回放。
- 只读 attach 或写租约过期后，`ttypal send` 返回 `remote: read-only`，不会把命令发出去。

### 5.5 错误码

| code | 含义 | 怎么处理 |
|---|---|---|
| `auth` | token 无效、设备不在 ACL、或设备白名单不允许该 client | 检查 tokens.toml |
| `not_found` | device_id 不存在 | 检查拼写 / 设备是否注册过 |
| `offline` | bridge 不在线 | 等 bridge 重连，或检查测试机 |
| `busy` | 已有其他 client 连着 | 等对方断开（单客户端） |
| `read_only` | token 只读 / 请求了 rw / 本地 share 为 ro | 换 token 或 `ctl share rw` |
| `lease_expired` | 写租约过期（心跳断了） | 重新 attach |
| `duplicate` | 同一个 device_id 已有 bridge | 停掉旧的 bridge |
| `limit` | 连接数超限 | 调整 `max_connections` |
| `write_failed` / `write_timeout` | 串口写失败/超时 | 检查 USB/适配器；TX 不会重放 |

升级顺序：**先 relay，再 bridge，最后 client**。协议 `protocol=1` 不匹配时会明确报
`version`。

---

## 6. 日志与排错

日志里的标记：

| 标记 | 含义 |
|---|---|
| `[ttypal] gap: lost N bytes` | 本地 ring 溢出或消费太慢，丢了 N 字节 |
| `[ttypal] remote gap: lost N bytes (seq a-b)` | relay/bridge 侧丢帧 |
| `[ttypal] remote error: <code>: <msg>` | relay/bridge 拒绝（如只读、租约过期） |
| `[ttypal] remote serial error` / `ok` | 远端串口状态变化 |
| `[ttypal] remote stream reset (boot changed)` | 对端重启，流重新开始 |

常见问题：

| 现象 | 原因/处理 |
|---|---|
| `serial open failed ... permission denied` | 用户在 `dialout`/`uucp` 组；重新登录 |
| `no matching port` | `auto` 没找到 USB 串口；用 `--port` 或 `--vid/--pid` |
| `multiple matching ports` | 插了多个；用 `--vid/--pid/--serial` 或显式 `--port` |
| 第二个会话没有输出 | 串口被占；`fuser -v /dev/ttyUSB0` |
| `api: connect ... no such file` | 会话名错或进程已退出；重新列会话文件 |
| attach 一直 `offline` | bridge 没连上；看 relay 日志的 `bridge_connect` |
| attach 一直 `busy` | 有别的人连着；等对方退出 |
| Windows 上 `connection refused` | 会话已退出，`.session` 文件是残留 |
| `--insecure` 才连得上 relay | 证书 SAN 不匹配或 CA 没配；用 `--ca`/`relay.ca_file` |

诊断入口：

```sh
ttypal bridge --config ttypal-bridge.toml --diagnose   # 配置、串口列表、auto 选择
ttypal relay --config /etc/ttypal/relay.toml --diagnose # 证书、tokens、limits
```

---

## 7. 已知限制

- **1.5 Mbaud 持续传输在 FTDI VCP 上可能丢字节**（Windows）。短包通常没问题；长跑
  请降低波特率或换大 FIFO 的适配器。丢了会写 gap 标记，不会静默。
- **没有 ZMODEM/xfer**。需要串口传文件请用 TFTP/SCP，或退回 Python 版。
- **单客户端**：一个设备同时只能有一个 attach；`max_clients_per_device` 只能是 1。
- **macOS 没有 USB 元数据**（上游库没有 darwin 枚举实现），`--port auto` 不可用，
  请显式指定 `/dev/cu.*`。
- **Windows 二进制未签名**，SmartScreen 可能提示。
- **没有板子配置文件**：Python 版的 `-b <board>` 不存在了，端口/波特率要显式给。
- relay 会警告 `tokens.toml` 权限过宽，但不会拒绝启动；请自己保证 0600。

---

## 8. 从 Python 版迁移

| 旧（Python，PyPI `ttypal-ai`） | 新（Go） |
|---|---|
| `ttypal -b board` | `ttypal client --port ... --baud ...`（`-b` 已无板子配置语义） |
| `ttypal-daemon start -b board -S s` | `ttypal client --port ... --session s --no-tui --follow=false` |
| `ttypal-send -S s --probe` | `ttypal ctl -S s probe` |
| `ttypal-send -S s --wait P CMD` | `ttypal send -S s --wait --prompt P CMD` |
| `ttypal-send -S s --wait-for T CMD` | `ttypal send -S s --expect T CMD` |
| `ttypal-tail -S s -n 50` | `ttypal tail -S s --last N` |
| `ttypal-xfer`（ZMODEM） | 无；用 TFTP/SCP |
| 会话在 `/tmp` | 会话在 `$XDG_RUNTIME_DIR`（`/run/user/<uid>`） |
| Python `TtypalClient` | 直接说控制 socket 的 JSON（第 3 节），或继续用冻结的 Python 包 |

想回退：

```sh
pipx install --force ttypal-ai
# 或者两个都留：mv ~/.local/bin/ttypal ~/.local/bin/ttypal-go
```

两者可以共存：Python 会话在 `/tmp`，Go 会话在 `$XDG_RUNTIME_DIR`；只是同一个串口
不能同时被两边打开。
