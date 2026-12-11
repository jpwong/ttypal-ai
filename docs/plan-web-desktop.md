# 网页控制台与桌面壳开发计划

状态：M0–M3 已完成，M4 原型已完成（打包/更新待做）。日期基线 2026-12-09。

## 目标

1. 浏览器能**读写**一块板子的串口，而不只是看。
2. 用户不用记端口和 token，点一下就能打开某个会话的控制台。
3. 提供桌面壳（Wails v3），带会话列表和原生能力；托盘常驻按 2026-12-09 决定暂缓（关窗即退出）。
4. 核心 `ttypal` 保持 Go 1.22、纯 Go、可交叉编译；桌面壳是独立 module（Go 1.26）。

## 已完成（基线）

| 项 | 状态 |
|---|---|
| `--web` 只读控制台（HTTP + WS + xterm.js） | ✅ |
| 序号续传、gap 标记、32 KiB 分帧 | ✅ |
| token、cookie、Host/Origin 校验、CSP | ✅ |
| `--web-ready-fd`、headless `web=` 输出 | ✅ |
| 会话文件记录 `web`/`web_token`，`ttypal web-url` | ✅ |
| 契约：`ls --json`、`version --json` + capabilities | ✅ |
| 文档与自动化用例 | ✅ |
| 可写控制台、单写者租约、尺寸按钮（M2） | ✅ |
| `ttypal web` 会话目录页（M3） | ✅ |
| 桌面壳原型（M4：列表/启动/终端/退出/捆绑） | ✅ |
| 实机验证 | ✅ W01–W09、W11、W12、W15–W29；◐ W30（单板，只验证目录 + 一个控制台）；⏭ W10/W13/W14 |

## M0：Wails v3 可行性验证（✅ 2026-12-09，可与 M2 并行）

先证伪，再投入。

- 用最小窗口加载 `http://127.0.0.1:<port>`（**远程 URL 窗口**，不用 asset server，因为它不支持 WebSocket）。
- 验证：窗口内 WS 可用、xterm.js 渲染正常、cookie 正常。
- 验证：Linux 目标发行版能装上 GTK4 + WebKitGTK 6.0 并跑起来；Windows 上 WebView2 缺失时的退路。
- 产出：一张“哪些发行版能跑”的结论表，写回本文件。

**不做**：不写业务界面，不接托盘，不打包安装器。

**验收**：同一条 `--web` URL 在 Wails 窗口和 Chrome 里行为一致；记录二进制体积与启动时间。

### 结果（2026-12-09）

验证方式：Ubuntu 24.04 容器 + GTK4 + WebKitGTK 6.0，Xvfb，窗口加载假会话网关
（`http://127.0.0.1:7788/?token=demo`），观察 WebSocket 流与截图。

| 项 | 结果 |
|---|---|
| Wails 版本 | v3.1.0（稳定版） |
| 平台 | Ubuntu 24.04，GTK 4.14.5，WebKitGTK 2.52.6 |
| 构建 | 容器内 `go build` 23.7s，CGO_ENABLED=1 |
| 运行 | 正常；窗口 1100×720，**进程启动到窗口出现约 700ms** |
| 页面 | xterm.js 渲染、ANSI 颜色、WebSocket 实时流、cookie、自动滚动全部正常 |
| 二进制 | 17MB（探针，无资源；含 ttypal 约 26MB） |
| 链接 | `libwebkitgtk-6.0.so.4`、`libgtk-4.so.1`、`libsoup-3.0.so.0`、`libjavascriptcoregtk-6.0.so.1`；共 131 个 .so，全部为系统库，不随包分发 |

环境结论：

- **Ubuntu 24.04 官方仓库已有 `libwebkitgtk-6.0-dev`（2.52.6）**，不需要 PPA。
- Arch 默认只装 `webkit2gtk-4.1`，需要显式安装 `webkitgtk-6.0`；v3.1 起没有 `-tags gtk3` 退路。
- 容器/CI 里跑 WebKit 需要 `WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1` 和 `--shm-size=1g`，属于容器限制，不影响真实桌面。
- 容器没有系统 dbus，托盘/通知不可用；真实桌面有 dbus，M4 需在桌面环境验证。

当时未覆盖：Windows/WebView2、macOS、安装器、自更新、托盘与通知。Windows 本地
构建与冒烟验证后来在 M4 原型结果中补做；安装器、签名和无 WebView2 的退路仍未覆盖。

对后续的影响：

1. 壳锁定 **v3.1.0**，基线 **Ubuntu 24.04+**；老发行版走 AppImage。
2. Linux 包需要声明运行时依赖 `libwebkitgtk-6.0-4`、`libgtk-4-1`（AppImage 也一样依赖系统 WebKit）。
3. 终端窗口用**远程 URL** 的结论成立；asset server 不参与。
4. 启动 700ms 量级，不需要额外优化。

供 CI 复用的容器配方：

```dockerfile
FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential pkg-config ca-certificates curl \
      libgtk-4-dev libwebkitgtk-6.0-dev xvfb x11-utils imagemagick dbus-x11
# go build 与运行都要 CGO_ENABLED=1
```

```bash
docker run --rm --network host --shm-size=1g \
  -e WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1 \
  -e GTK_A11Y=none <image> Xvfb :99 -screen 0 1280x800x24
```

## M1.1：实机回归（✅ 2026-12-09）

- 执行 `docs/manual-test-cases.md` 的 W01–W18。
- 记录任何浏览器差异（Chrome/Edge/Firefox）。

### 结果（2026-12-09）

环境：RK3588 Buildroot（Linux 6.12.69 aarch64），`/dev/ttyUSB3` @ 1500000，
MStar USB Debug Tool。会话 `rk3588` 以 `--headless --web 127.0.0.1:7681` 启动；
浏览器为 headless Chromium（1280×720）。

| 用例 | 结果 | 说明 |
|---|---|---|
| W01 打开页面 | ✅ | LIVE；会话名、端口、波特率、READ-ONLY 均正确 |
| W02 历史回放 | ✅ | 打开页面即看到打开前的 `uname -a` 输出 |
| W03 刷新续传 | ✅ | 刷新前后 `M1.1-START` 各出现 2 次（命令回显 + 输出），无重复、无 gap |
| W04 实时输出 | ✅ | `dmesg` 输出 1 秒内到达页面 |
| W05 无 token | ✅ | 401 + token 表单 |
| W06 错误 token | ✅ | 401，不泄露会话信息 |
| W07 只读 | ✅ | 页面输入 0 次到达板子；`POST /api/send` 返回 405 |
| W08 伪造 Host | ✅ | 403 |
| W09 中文与颜色 | ✅ | `GREEN`/`RED` 颜色正确，中文不乱码 |
| W10 gap 标记 | ⏭ | 未跑：需要 >8 MiB 输出（约 60–90 秒满速），逻辑已由单元测试覆盖 |
| W11 会话结束 | ✅ | `SESSION ENDED`，历史保留，不再重连 |
| W12 headless + 网关 | ✅ | 启动行输出 `web=http://127.0.0.1:7681/?token=...` |
| W13 attach + 网关 | ⏭ | 未跑：会与现有 `tester-01/ps25` 争用同一 endpoint 的单客户端槽位 |
| W14 多会话 cookie | ⏭ | 未跑：需要第二个可用串口/板子 |
| W15 裸端口绑定 | ✅ | `ss` 显示仅 `127.0.0.1:7681` |
| W16 web-url | ✅ | 输出带 token 的地址 |
| W17 JSON 契约 | ✅ | `ls --json` 有 `web`、无 token；`version --json` 含四个 capability |
| W18 headless 查询 | ✅ | 对 headless 会话 `web-url` 正常 |

未发现功能缺陷。两点记录：

- 命令回显里含原始 ESC 字节时，页面会按透明终端的语义解释它（预期行为，与本地 raw console 一致）。
- `ttypal tail` 默认 `--follow=true`；脚本里取快照要加 `--follow=false`，否则会一直跟随。

结论：只读控制台可以进入 M2。写方向的最终确认放到 M2 完成后，在同一块板子上重跑 W 系列。

## M2：可交互控制台（✅ 2026-12-09）

### 范围

1. `web.Source` 增加 `Write([]byte) error`；WS 上行二进制帧直接写设备。
2. `--web-rw` 显式开启写；**默认仍只读**。只读时服务端拒绝任何上行数据帧（不是靠前端隐藏）。
3. **单写者租约**：同一时刻只有一个浏览器连接可以写，其余显示“另一个标签页正在输入 · [接管]”。
   - 断开自动释放；`takeover` 显式抢占。
   - 租约只管浏览器；`ttypal send` 和 raw console 不受约束——文档写明。
4. 键盘：xterm `onData` → WS 二进制帧；`disableStdin` 按模式切换；粘贴走 bracketed paste 原样透传。
5. 尺寸：不做自动 resize（会打断板子上正在跑的程序）。提供“匹配尺寸”按钮，显式发送 `stty rows N cols M`。
6. 新 capability：`web-write`。

### 协议

```text
服务端 → 浏览器   二进制: [8B seq][payload]     （不变）
                 JSON: hello / state / end / lease
浏览器 → 服务端   二进制: 原始按键字节
                 JSON: {"type":"takeover"}
```

### 验收

- 只读会话收到上行帧返回错误并关闭，而不是默默丢弃。
- 两个标签页同时打开：只有持有租约的那个能输入；接管后另一个立即变为只读。
- 板子上 `vi`/`top` 可正常操作，`Ctrl-C`、方向键、粘贴正确。
- `go test -race` 覆盖上行、租约、释放。

### 不做

- 不做自动 resize。
- 不做 PTY 语义（这是串口，不是本地 shell）。
- 不做文件传输（ZMODEM 另议）。

### 结果（2026-12-09）

同一块 RK3588（`/dev/ttyUSB3` @ 1500000）；浏览器 headless Chromium 1280×720。

| 用例 | 结果 | 说明 |
|---|---|---|
| W19 写入 | ✅ | 页面输入 `uname -a`，板子执行并返回 |
| W20 默认只读 | ✅ | 键盘帧收到 `read_only` 并以 close 1008 断开；板子 0 字节 |
| W21 租约互斥 | ✅ | 第二标签页显示 `OTHER TAB WRITES`，输入 0 次到达板子 |
| W22 接管 | ✅ | `take over` 后租约切换；原持有者输入 0 次到达 |
| W23 尺寸 | ✅ | `match size` 后板子 `stty size` 返回 `32 159` |
| W24 刷新移交 | ✅ | 刷新后新连接自动拿回 `WRITE` |
| W25 全屏程序 | ✅ | `top` 正常渲染，方向键与 `q` 生效 |

实现要点：

- 租约按“每次连接”计算；断开时移交给最早等待的连接，所以刷新不会降级为只读。
- 租约消息去重（值未变化不重发），同时 `state` 每 2 秒重复一次租约，丢一条也能自愈。
- 只读模式下服务端主动拒绝键盘帧，而不是靠前端隐藏输入。
- `match size` 才发送 `stty`，窗口 resize 不会自动改动板子 tty。

## M3：会话入口（✅ 2026-12-09）

问题：只读 M2 后，用户仍需知道每个会话的端口和 token。

方案：`ttypal web --listen 127.0.0.1:7680` 起一个目录页：

- 列表来自 `sessions.List`（`ls --json` 同源）。
- 每行“打开控制台”直接链接到该会话自己的 `web-url`（不同端口、不同 origin，浏览器直接跳转，不需要代理）。
- 目录页复用现有 token/cookie/Host/Origin 逻辑，抽出公共中间件。
- 显示与 `web` 相同：只读/可写、live、rx_seq。

**不做**：不做反向代理（那会把所有串口流量塞进一个进程，且需要重写 WS 转发）；不做跨机器访问。

**验收**：一个地址打开后能看到所有 live 会话并逐个进入；目录页本身未授权时拒绝。

### 结果（2026-12-09）

完成内容：

| 项 | 结果 |
|---|---|
| 命令 | `ttypal web [--listen 127.0.0.1:7680] [--token ...]`；空地址或 `on` 取 7680 |
| 列表来源 | `sessions.List`，只显示 live；每行带 name/port/baud/rx/started |
| 控制台链接 | 读 discovery 文件的 `web` + `web_token`，直接跳到会话自己的端口；目录不代理任何串口流量 |
| 模式标签 | 请求各控制台的 `/api/status`；`read_only` 决定 `WRITE`/`READ-ONLY`，无响应标 `unreachable` |
| 无控制台会话 | 仍列出，提示 `start it with --web` |
| 认证 | 抽出的 `gate`（token、按端口命名的 cookie、Host 白名单、Origin 校验）与单会话控制台共用 |
| capability | 新增 `web-dir` |
| 页面 | 服务端渲染，无 JavaScript；`Cache-Control: no-store`，刷新按钮重新取列表 |

安全边界：目录 token 是“总钥匙”，能打开页面的人就能打开每行列出的控制台；
HTTP 响应带 `Referrer-Policy: no-referrer`，跳转时不会把目录地址带到控制台。
`ls --json` 仍然不含 token（W17 契约未变）。

验证：`go test ./...` 通过（目录认证/列表/转义/错误/模式标签、探针、真实 API
发现）；本地假会话端到端确认链接、端口、baud、rx 与 `WRITE` 标签。

### 实机结果（2026-12-09）

环境：RK3588 Buildroot（Linux 6.12.69 aarch64），`/dev/ttyUSB3` @ 1500000，
headless 会话 + `ttypal web --listen 127.0.0.1:7680`，浏览器为 headless
Chromium（agent-browser）。远端会话 `tester-01_ps25` 作为“无控制台”对照。

| 用例 | 结果 | 说明 |
|---|---|---|
| W26 目录页 | ✅ | 目录列出 `hw-rw`（/dev/ttyUSB3、1500000、rx、WRITE）和无控制台的远端会话；点 `open console` 直接进入真实控制台。单板无法同时开两个控制台，多控制台行由单测/假会话覆盖 |
| W27 模式标签 | ✅ | 同一块板以 `--web-write` 启动显示 `WRITE`；重启为不带写入的 `hw-ro` 后显示 `READ-ONLY` |
| W28 目录鉴权 | ✅ | 无 token 401、错 token 401、伪造 Host 403 |
| W29 无控制台会话 | ✅ | `tester-01_ps25` 行显示 `no console` 与 `start it with --web` |
| W30 cookie 共存 | ✅ | 浏览器中同时存在 `ttypal_web_7680`、`ttypal_web_7681`，均 HttpOnly、SameSite=Strict，互不覆盖；双控制台场景由单测覆盖 |
| M2 回归 W19–W25 | ✅ | 浏览器输入 `echo` 到达板子；只读页输入 0 字节到达板子；第二标签页 `OTHER TAB WRITES`、接管后原标签降级；`match size` 后板子 `stty size` 为 `32 159`；刷新自动拿回租约；`top` 与 `q` 正常 |

未发现问题。测试后已停止临时会话和目录进程，原有 `tester-01_ps25` 未受影响。

决策（原待决策 3）：目录页**独立成命令**，桌面壳仍按 M4 自己实现列表；
命令只依赖 `ls` 的发现数据，不依赖壳。

## M4：桌面壳（🚧 原型已完成 2026-12-09）

### 结构与边界

```text
desktop/              独立 module, go 1.26, module .../ttypal-ai/desktop
  main.go             application.New、主窗口、--open
  core.go             exec ttypal、能力探测、ls/start/stop/web-url
  manager.go          会话归属、控制台 URL、退出流程、JS service
  frontend/           多标签页面（launcher + 控制台标签，嵌入的 HTML/CSS/JS）
  Makefile            捆绑构建（core + shell 同一目录）
```

- **零 import 核心**：只走 `version --json`、`ls --json`、`web-url`，以及
  `client --headless --web 0` 启动行的 `web=` 地址。
- 主窗口用 Wails 资源；控制台以 iframe 嵌入会话标签页（`http://127.0.0.1:<port>/?token=...`），页面保留自己的 origin 和 WebSocket。iframe 对壳是跨站，浏览器不会发送 SameSite=Strict cookie，因此 token 留在 iframe URL 上，并带到页面资源和 WebSocket。
- 启动时探测能力：缺 `ls-json` / `web` / `web-url` 就提示版本过低，窗口仍会打开；`ports-json` 缺失时端口下拉退化为文本框。
- 内核查找顺序：`TTYPAL_BIN` → 壳旁边的 `ttypal`（捆绑发布）→ `PATH`。

### 功能

1. 单窗口多标签：首个标签是 launcher；`+` 新建 launcher 标签；启动会话后当前标签转成该会话的控制台标签；点 `Sessions` 里的 open 新增/聚焦控制台标签。
2. 会话列表：`ttypal ls --json`，2 秒轮询；打开 / 停止（日志查看留待后续）。
3. 启动新会话：端口下拉来自 `ports --json`（可刷新、可 custom），波特率下拉列出常用频率（可 custom），`--headless --web 127.0.0.1:0`，解析启动行；默认只读，勾选后才传 `--web-write`；Advanced 页映射 auto-select、日志和运行时 flags。
4. Relay 页面：Pair 用 `pair --json` 导入邀请并刷新档案；Remote 用 `connections --json` + `endpoints --json` 列出在线空闲 endpoint，启动 `attach --headless --web`；Bridge 用 publish 平台和 endpoint 名称启动 `client --bridge --headless --web`，串口/波特率复用 Local serial。
5. 托盘：**原型不做**（已决定关窗即退出，不做常驻）；后续若需要常驻再议。
6. 原生动作（在浏览器打开、开机自启）：后续；配对导入已做。
7. 自更新：后续；本次先做“壳与内核同目录捆绑”并保留能力探测。
8. 关闭主窗口即退出；本壳启动的会话仍存活时，弹窗选择保留/停止/取消；关闭会话标签只关视图。

### 打包

| 平台 | 内容 |
|---|---|
| Windows | NSIS/MSI；WebView2 采用“缺失时给出下载链接”而不是内嵌；未签名需在文档写明 SmartScreen |
| Linux | AppImage + deb；GTK4/WebKitGTK 依赖写进包信息；CI 用 ubuntu-24.04 构建 |

### AI/CLI 安装（已实现：随壳自动安装）

只装桌面壳会让 AI 找不到 `ttypal` 命令，也拿不到当前版本的 skill。实现方式
是把 `ttypal`、`ttypal-launcher` 和 skill 一起内嵌进 `ttypal-desktop`，不再提供
“是否安装给 AI”的选项：下载一个文件，首启即完成安装。

- **内嵌**：`scripts/build-desktop.sh` 为同一目标构建 core 和 launcher，放进
  `desktop/assets/`，用 `-tags embedcore` 编进壳；发布物只剩一个可执行文件。
- **解包**：`~/.local/share/ttypal/bin`（Windows `%LOCALAPPDATA%\ttypal\bin`，
  macOS `~/Library/Application Support/ttypal/bin`）。每次启动比对 SHA-256，
  变了才原子替换；运行中的文件（Windows）保留并下次重试。
- **PATH**：Linux/macOS 在 PATH 中第一个可写目录建软链（优先 `~/.local/bin`）；
  Windows 把解包目录追加到 `HKCU\Environment\Path` 并广播；失败只提示，不阻塞。
- **skill**：`ttypal skill install`（随内核发布），写到
  `~/.agents/skills/ttypal/SKILL.md`，仅给已存在的 harness 目录建链接；
  团队 registry（cskills）管理的副本由二进制覆盖并刷新其 `fileHashes`。
- **自检与升级**：解包后立即执行 `version --json` 探测能力；壳版本变化时
  CLI 和 skill 同步刷新，旧会话不受影响。
- **可卸载**：`ttypal skill uninstall` + 删除解包目录/链接；壳记录自己创建的
  链接，cskills 创建的不动。

验收：

1. 全新机器只下载桌面包，首启后新终端能直接 `command -v ttypal`、
   `ttypal version --json`、`ttypal ls/send/tail/ctl`；skill 可被发现。
2. 升级后解包副本和 skill 版本与新壳一致；运行中的会话不断开。
3. PATH 不可写或安装失败时窗口仍可用，横幅给出可操作提示。
4. 重复启动幂等：不重写未变化的文件、不重复 PATH 项。
5. 卸载后没有自己创建的残留文件或链接；cskills 管理的部分保持可同步。

### 验收

- 关闭主窗口即退出；本壳启动的会话仍存活时，询问保留还是停止。
- 关闭会话标签只关视图，会话继续跑。
- 壳启动时若 `ttypal` 不存在或过旧，给出可操作的提示。
- 桌面包首启后 CLI 在 PATH、skill 已刷新（见上）。
- 更新后 `ttypal` 与壳版本一致（打包阶段）。
- CI：核心 job（Go 1.22）与壳 job（Linux cgo）互不阻塞。

### 原型结果（2026-12-09）

已实现：

- `desktop/` 独立 module，Wails **v3.1.0**，Go 1.26；核心仍是 Go 1.22 的纯 Go 二进制。
- 主窗口：嵌入前端、标签栏、launcher（左导航 Local serial / Advanced / Sessions）、2 秒轮询、启动/停止/打开控制台、能力与版本状态。
- 启动：`--headless --web 127.0.0.1:0`，解析 `web=` 行；默认只读，`allow typing` 才传 `--web-write`。
- 控制台标签：iframe 嵌入 `ttypal web-url` 的令牌 URL，非 loopback 地址拒绝。
- 退出：关主窗口即退出；本壳启动的会话弹窗选择保留/停止/取消；会话标签关闭不影响会话。
- 捆绑：`make -C desktop dev|build` 把 `ttypal` 和 `ttypal-desktop` 放进同一 `build/bin/`，壳优先用同目录内核。
- `--open <session>` 可在启动时打开某个会话标签（便于桌面集成和验证）。

验证：

- `make -C desktop test`（purego 标签）通过；`TestLiveSession` 在 RK3588 `/dev/ttyUSB3` @ 1500000 上完成真实 start / list / web-url / stop。
- 原生窗口在 Hyprland（GTK3 purego）下验证：列表显示真实会话、轮询 rx、远程 URL 控制台窗口收到板子输出、关闭列表后进程退出。
- **Windows 11 本地验证（2026-12-09）**：Go 1.27.4，默认 WebView2 后端，`go build` 无需 tags/cgo/GTK；`go test ./...` 通过（POSIX 假内核用例按设计跳过），`TestLiveSession` 在 COM5 @ 115200 上完成真实 start / list / web-url / stop；GUI 实测 start → 控制台窗口（LIVE、READ-ONLY）→ stop → 关闭列表退出，无残留会话。安装器、签名和无 WebView2 时的退路仍未验证。
- 前端在 Chromium 中用 stub runtime 验证排版、表单和 2 秒刷新；Wails 原生窗口里 `Status`/`List` 绑定正常。
- GTK4 purego 可编译；**cgo GTK4 发布构建已在 Ubuntu 24.04 容器验证通过**（GTK 4.14.5、WebKitGTK 2.52.6、Go 1.27.5、Wails v3.1.0，产物 17 MB）。本机仍缺 `webkitgtk-6.0` 开发包，日常用 purego 构建即可。
- 未做：AppImage/deb/NSIS、自更新、托盘常驻、日志查看、配对导入。

## 顺序与依赖

```text
M1.1 实机回归 ──► M2 交互 ──► M3 目录页 ✅
                      │
M0 Wails 验证 ────────┴──────► M4 桌面壳（原型 ✅，打包待做）
```

- M2 独立于 M4，可并行。
- M4 的列表功能只依赖 M1 的契约，不依赖 M2；但**会话标签里的控制台是否可写**取决于 M2。
- M3 已完成但可选使用；M4 仍自己实现列表，两者不互相依赖。

## 风险

| 风险 | 影响 | 应对 |
|---|---|---|
| Wails v3 仅发布 6 周，API 可能变 | 返工 | 锁 **v3.1.0**（M0 已验证）；壳的业务逻辑集中在 `desktop/manager.go` |
| Linux 需要 GTK4/WebKitGTK 6.0 | 老发行版跑不了 | 目标基线定为 Ubuntu 24.04+；老系统走 AppImage；M0 出结论表 |
| 误触输入打断板子 | 数据损坏 | 默认只读；单写者租约；头部常显写状态；`--web-write` 显式开启 |
| 贪心自动 resize | 打断全屏程序 | 只提供按钮，不自动发送 |
| 壳与内核版本漂移 | 命令/参数不兼容 | 同包发布 + 启动能力探测 |
| 只装 GUI 时 AI 找不到 CLI/skill 过旧 | 后台自动化不可用或按旧命令操作 | 每种安装包都提供 AI/CLI 安装选项；安装后自检能力并刷新 skill |
| 更新时替换正在运行的二进制 | 更新失败 | 用 Wails v3 updater（Windows rename-aside + `.old` 清理） |
| 没有带板子的 CI | 回归靠人工 | M1.1 与每个里程碑后的 W 系列用例 |

## 待决策

1. ~~写模式默认值~~：已定 `--web-write` 默认关（M2 已实现）。
2. ~~租约模型~~：已定单写者 + 显式接管，断开自动移交（M2 已实现）。
3. ~~M3 是否做~~：已定独立成 `ttypal web` 命令（M3 已实现）；桌面壳仍自己实现列表。
4. ~~壳是否捆绑 `ttypal` 二进制~~：已定**捆绑同包发布**（M4 原型已实现同目录查找）。
5. ~~Linux 基线~~：已定 **Ubuntu 24.04+**（M0 验证：24.04 仓库自带 WebKitGTK 6.0）。老系统走 AppImage。
6. **托盘是否还要**：已定原型**关窗即退出、不做托盘常驻**；若后续需要后台常驻，再单独加托盘并重新定义关闭行为。

## 工作量汇总（单人）

| 里程碑 | 估时 |
|---|---|
| M0 Wails 验证 | 2–3 天 |
| M1.1 实机回归 | 0.5 天 |
| M2 交互 | 3–4 天 |
| M3 目录页 | 2–3 天 |
| M4 壳原型 | 5–7 天 |
| M4 打包/签名/更新 | 5–8 天 |

到“M2 + 可用的壳原型”约 2 周；到三平台可发布约 4–5 周。
