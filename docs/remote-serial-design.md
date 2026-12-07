# ttypal 远程串口设计（Go bridge + Python relay/client）

- **状态**：Draft，待评审
- **日期**：2026-11-19
- **范围**：测试员 Windows 机器上的串口，经内网 relay，供开发机上的 ttypal 远程查看和操作
- **相关**：`docs/architecture.md`、`docs/test-cases.md`、`docs/manual-test-cases.md`、`AGENTS.md`

> **实现状态（2026-12-04）**：本文是原始设计稿。实际实现把 **relay 与 client 也用 Go 写**，
> 统一进 `ttypal` 单二进制（`ttypal bridge|relay|client|attach|launch`），Python 客户端已冻结。
> 因此第 0/4/7/9/16 节描述的 “Python asyncio relay / Python `RemoteSerialConnection` /
> `ttypal-remote` 入口 / `bridge-go/` 目录” 与现状不符，协议（第 6 节）、缓冲与回放
> （第 5.3/5.5、8.3 节）、租约与单写者（第 5.4、7.3 节）仍然有效。
> 实际行为、已实现/未实现清单以 `go/README.md` 为准；两者冲突时以 `go/README.md` 为准。

---

## 0. 决策摘要

| 决策 | 选择 |
|---|---|
| Windows bridge | **Go**，单静态 exe，主动连出，无 Python 运行时 |
| relay | **Python asyncio**，内网常驻，做薄：注册/鉴权/配对/转发/审计 |
| 开发机客户端 | 现有 **Python ttypal**，新增 `RemoteSerialConnection` |
| 网络方向 | bridge 和 client 都主动连 relay；只有 relay 需要固定地址 |
| 主缓冲 | **bridge 环形历史**（默认 8 MB）；relay 不保存历史 |
| 回放 | attach/重连时按 `seq`/`last_n` 从 bridge 回放，缺口用 `GAP` 标记 |
| TX | 不缓存、不重放；bridge 离线/租约丢失直接报错 |
| 并发 | MVP 每 device 一个 client（rw 或 ro），单写者；多客户端后续扩展 |
| 协议 | TCP + TLS + 6 字节帧头；控制 JSON、数据二进制 + `seq` |
| Windows 交付 | Linux 交叉编译、可签名、控制台 + 自启动；托盘/服务后置 |
| 实施顺序 | **Windows-first**：M0 serial spike → Go bridge → relay/client → 生产化 |

**一句话**：测试员 Windows 上跑一个 Go 单文件 bridge，打开 COM、保留最近历史、主动连内网 relay；开发机 ttypal 连 relay，先回放再直播，日志落本地；relay 只做薄的注册/鉴权/转发。

---

## 1. 背景与问题

测试员在 Windows 机器上接串口复现问题。开发人员需要拿到现场日志，目前只能到测试员座位拔下串口、接到自己电脑，效率低且容易打断测试。

目标是让测试员端的串口**一直在线**，开发人员在任意时间从自己的机器上像操作本地串口一样查看和操作它：

- 不需要测试员安装 Python/WSL；
- 不需要开发机的 IP 固定或长期监听；
- 测试员复现完再叫开发人员，开发人员连上去还能看到复现前后的日志；
- 网络抖动、USB 拔插、COM 号变化不能导致长时间失联；
- 串口后面可能是 root shell，必须有认证、授权和审计。

## 2. 目标与非目标

### 2.1 目标

1. Windows 测试机上一个**单文件、免安装、无管理员**的 bridge，打开 COM 口并主动连出。
2. 内网一台常驻 **relay**，作为唯一需要固定地址的组件；bridge 和开发机都只做客户端。
3. 开发机 ttypal 通过 `--remote` 使用远端串口，**日志落在开发机本地**，TUI/宏/AI 行为与本地串口一致。
4. bridge 保留最近 N MB 串口历史；开发人员 attach 时先回放历史，再转直播，断线重连后按序号续传。
5. relay 保持“薄”：只做注册、鉴权、配对、转发、租约和审计，不长期保存串口内容。
6. 单写者：同一时刻只有一个 client 能向串口写；MVP 每 device 只允许一个 client，多客户端（一写多读）后续扩展。
7. Windows 交付可交叉编译、可签名、可自启动、可诊断；不依赖 PyInstaller。

### 2.2 非目标（MVP）

- 不做多消费者同时 fan-out（多个开发人员同时看同一路）；先支持单客户端，后续扩展。
- 不做 relay 侧串口录像/长期存储。
- 不做 Web 终端、Web UI、SSO/LDAP 集成。
- 不做公网 WSS/HTTP 代理穿透；内网 TCP/TLS 优先。
- 不做 Windows 服务/托盘的完整 UX；MVP 先做控制台 + 开机自启，托盘/服务后置。
- 不做 ZMODEM 远程传输；先保证交互、`send`/`wait`、日志；ZMODEM 需要单独设计 pause/resume。
- 不做 relay 高可用/多活。

## 3. 术语

| 术语 | 含义 |
|---|---|
| **bridge** | 运行在测试员 Windows 上的 Go 程序 `ttypal-bridge`，打开 COM 口并连 relay |
| **relay** | 内网常驻的 Python 服务 `ttypal-relay`，负责注册、鉴权、配对、转发 |
| **client** | 开发机上的 ttypal，通过 `RemoteSerialConnection` 连 relay |
| **device** | 一个 bridge 暴露的一路串口，用 `device_id` 标识 |
| **stream** | 一路串口 RX 字节流，带单调递增的 `seq` 和 `boot_id` |
| **lease** | 写权限租约；同一设备同一时刻只允许一个写者 |
| **consumer** | attach 到某 device 的 client；MVP 只允许一个 |
| **replay** | attach/重连时从 bridge 环形缓冲补发历史数据 |
| **gap** | 缓冲溢出或网络丢失导致的序号缺口，必须在日志中显式标记 |

## 4. 总体架构

### 4.1 拓扑

```text
测试员 Windows                         内网 Linux relay                    开发机
┌──────────────────────┐              ┌──────────────────────┐            ┌──────────────────────┐
│ ttypal-bridge (Go)   │              │ ttypal-relay (Py)    │            │ ttypal (Py)          │
│                      │  TLS/TCP     │                      │  TLS/TCP   │                      │
│ COM7 ── reader ──────┼── outbound ─►│  设备注册 / 鉴权      │◄─ outbound ┼── RemoteSerialConn   │
│        ring buffer   │              │  配对 / 租约 / 审计   │            │   Logger（本地）      │
│        writer ◄──────┼──────────────│  转发 / 回放编排      │────────────┼── Terminal / daemon   │
└──────────────────────┘              └──────────────────────┘            └──────────────────────┘
```

- bridge 和 client 都主动连 relay，不需要在测试员 PC 或开发笔记本上监听端口。
- 只有 relay 需要固定 DNS/地址；relay 放在内网服务器上，systemd 常驻。
- 开发机不需要长期在线；打开 ttypal 时连 relay，关闭时断开。

### 4.2 组件职责

| 组件 | 职责 | 不做什么 |
|---|---|---|
| **bridge** | 打开/重开 COM；持续读串口进环形缓冲；主动连 relay；心跳；按 `seq` 回放；执行 TX；上报状态 | 不保存长期日志；不解析命令；不做业务逻辑 |
| **relay** | TLS 终止；设备 token/客户端 token 鉴权；设备注册；attach/租约；转发 DATA/TX；触发 replay；审计元数据 | 不长期保存串口内容；不解析命令；不做 Web UI |
| **client** | TLS 连接；attach；本地日志；TUI/宏/AI；断线重连；gap 标记 | 不直接访问串口；不依赖 relay 保存历史 |

### 4.3 为什么是 Go bridge + Python relay/client

- **bridge 是唯一运行在不受控 Windows 上的组件**：Go 单静态 exe、无运行时、可交叉编译、启动快，规避 PyInstaller 的解压/AV/Windows 构建问题。
- **relay 是内网常驻服务**：Python asyncio 足够，和 ttypal 同栈、易维护、易写测试；不需要为 150 KB/s/路的规模引入 Go。
- **client 是现有 ttypal**：复用 TUI、Logger、宏、socket daemon、AI 接口；只新增一个 transport。
- **协议是唯一跨语言契约**：Go bridge 和 Python relay/client 各实现一份，用规范 + golden frames + 跨语言集成测试约束。

备选方案见第 17 节。

## 5. 关键设计决策

### 5.1 测试员端主动连出

- bridge 是 TCP/TLS **客户端**，连接 relay；不在测试员 PC 上 listen。
- 测试员 PC 可以在 NAT/防火墙后、DHCP、Wi-Fi/4G；不需要公网 IP、端口映射、入站规则。
- relay 是唯一 listener；开发机也是客户端，不需要固定 IP。
- 内网部署时，防火墙只需放行：测试员网段 → relay:7443，开发网段 → relay:7443。

### 5.2 relay 做薄

relay 的职责限制在：

1. 接受 bridge/client 连接并鉴权；
2. 维护设备在线状态和设备信息；
3. 把 client attach 到 device；
4. 转发 DATA/TX；
5. 触发 replay、转发 GAP/STATUS；
6. 单写者租约和只读控制；
7. 元数据审计。

relay **不**保存长历史、不解析串口内容、不做命令级功能。这样 relay 重启代价低、内存小、隐私面小。

### 5.3 缓冲放在 bridge

- bridge 打开 COM 后**一直读**，无论有没有 client。
- RX 进入固定大小的历史环形缓冲（默认 8 MB），保留最近 N 字节。
- 没有 consumer 时只发心跳/状态，不发数据；有 attach 时先 replay 再直播。
- relay 只保留很小的 socket 发送队列；不作为可靠性缓冲。
- relay 重启、bridge↔relay 断线、无人 attach 这三种情况，只有 bridge 的本地缓冲能覆盖。
- TX 不缓存、不重放：串口控制台不是消息队列，延迟补发 `reboot` 比丢命令更危险。

### 5.4 单写者

- 同一 device 同一时刻只允许一个写者（`mode=rw`）。
- MVP 每 device 只允许一个 client；该 client 可选 `rw` 或 `ro`。其他 client 收到 `busy`。
- 写者通过心跳续租；断线/超时自动释放。
- 多客户端（一写多读）后续扩展；届时 ro 可多个，rw 仍唯一，并需要 targeted replay 或 relay 小缓存。

### 5.5 序号、回放与 gap

- `seq` 是 RX 字节流的单调字节偏移，从 0 开始，`u64`。
- `boot_id` 标识一次 bridge 启动；bridge 重启后 `seq` 归零，必须换 `boot_id`，避免新旧流混在一起。
- attach 时可带 `from_seq`（续传）或 `last_n`（看最近 N 字节）。
- bridge 缓冲范围 `[oldest_seq, newest_seq)`；请求范围在缓冲内则回放，否则先发 `GAP` 再从最旧可用位置回放。
- client 按 `seq` 去重/检测缺口；缺口写入本地日志/状态，不能静默丢数据。

## 6. 协议

### 6.1 传输与安全

- TCP + TLS 1.3（最低 1.2）；relay 提供证书，bridge/client 校验主机名。
- 内网 CA 签发证书；无 CA 时使用自签证书 + 在 bridge/client 配置中 pin CA。
- 生产环境禁止明文；`--insecure` 仅用于本地测试并打印警告。
- 可选 ALPN `ttypal/1`，用于版本探测（非必须）。
- 认证在 TLS 内进行：bridge 用设备 token，client 用用户 token；token 不写日志。
- 可选 mTLS 作为后续增强；MVP 用 TLS + token。

### 6.2 帧格式

所有帧使用固定 6 字节头 + 负载：

```text
 0        1        2        3        4        5        6
+--------+--------+----------------------------------------+
| type   | flags  | length (u32, big-endian)               |
+--------+--------+----------------------------------------+
| payload (length bytes)                                  |
+---------------------------------------------------------+
```

- `type`：1 字节，见 6.3。
- `flags`：1 字节，`0x01 = replay`，其余保留。
- `length`：负载长度，最大 65536；超过直接 `ERROR bad_frame` 并断开。
- 控制帧 payload 是 UTF-8 JSON；数据帧 payload 是二进制。
- 所有整数使用大端；字符串 UTF-8。
- 读取必须处理半包/粘包：先读 6 字节头，再读 `length` 字节。

### 6.3 帧类型

| type | 名称 | 方向 | payload |
|---|---|---|---|
| `0x01` | `HELLO` | bridge → relay | JSON，设备信息 + token |
| `0x02` | `HELLO_ACK` | relay → bridge | JSON，心跳/租约/限制 |
| `0x03` | `HELLO_ERR` | relay → bridge | JSON，错误码 |
| `0x10` | `ATTACH` | client → relay | JSON，device/token/mode/from_seq |
| `0x11` | `ATTACH_ACK` | relay → client | JSON，流信息/缓冲范围 |
| `0x12` | `ATTACH_ERR` | relay → client | JSON，错误码 |
| `0x13` | `DETACH` | client → relay | JSON，原因 |
| `0x20` | `DATA` | bridge → relay → client | `seq:u64 + bytes` |
| `0x21` | `TX` | client → relay → bridge | 原始字节 |
| `0x22` | `TX_ACK` | bridge → relay → client | JSON，可选诊断 |
| `0x23` | `STATUS` | bridge → relay → client | JSON，串口状态 |
| `0x30` | `REPLAY_REQ` | relay → bridge | JSON，`from_seq`/`last_n`/`max_bytes` |
| `0x31` | `GAP` | bridge → relay → client | JSON，缺口范围 |
| `0x40` | `HEARTBEAT` | 双向 | JSON，时间/序号/缓冲范围 |
| `0x41` | `HEARTBEAT_ACK` | 双向 | JSON，回显 |
| `0x50` | `STREAM_START` | relay → bridge | JSON，consumer 开始 |
| `0x51` | `STREAM_STOP` | relay → bridge | JSON，consumer 结束 |
| `0x60` | `LIST_REQ` | client → relay | JSON，token |
| `0x61` | `LIST_RESP` | relay → client | JSON，设备列表 |
| `0x70` | `ERROR` | 双向 | JSON，错误码 + message |
| `0x71` | `BYE` | 双向 | JSON，优雅关闭 |

### 6.4 握手与 attach 流程

```text
bridge                          relay                           client
  │                               │                               │
  │── TLS connect ───────────────►│                               │
  │── HELLO(device_id, token) ───►│                               │
  │◄─ HELLO_ACK(limits, lease) ───│                               │
  │── HEARTBEAT ─────────────────►│                               │
  │                               │◄─ TLS connect ────────────────│
  │                               │◄─ ATTACH(device_id, token) ───│
  │                               │── REPLAY_REQ(from_seq) ──────►│
  │◄─ STREAM_START ───────────────│                               │
  │── DATA(replay) ──────────────►│── DATA(replay) ──────────────►│
  │── GAP(如需要) ───────────────►│── GAP ───────────────────────►│
  │── DATA(live) ────────────────►│── DATA(live) ────────────────►│
  │                               │◄─ TX ─────────────────────────│
  │◄─ TX ─────────────────────────│                               │
  │── TX_ACK(可选) ──────────────►│── TX_ACK(可选) ──────────────►│
```

- bridge 先连 relay，再等 client attach；没有 client 时只发心跳。
- relay 收到 ATTACH 后：
  - 设备不在线 → `ATTACH_ERR offline`；
  - 已有写者 → `ATTACH_ERR busy`（MVP 也只允许一个 client）；
  - token/ACL 不通过 → `ATTACH_ERR auth`；
  - 通过 → `ATTACH_ACK`，向 bridge 发 `REPLAY_REQ`，向 client 转发 replay + live。
- MVP 单消费者：relay 在 replay 期间不向该 client 发 live；bridge 的发送 goroutine 串行处理 `REPLAY_REQ` 和 `STREAM_START`，保证 replay 先于 live。没有多消费者排序问题。
- 多消费者是后续扩展：需要 targeted replay 或 relay 侧小缓存，见第 18 节。

### 6.5 HELLO / HELLO_ACK

`HELLO` 示例：

```json
{
  "protocol": 1,
  "role": "bridge",
  "device_id": "tester-01/sv15",
  "token": "<device-token>",
  "boot_id": "9f1c...",
  "bridge_version": "0.1.0",
  "serial": {
    "port": "COM7",
    "baud": 1500000,
    "data_bits": 8,
    "parity": "none",
    "stop_bits": 1,
    "flow": "none",
    "dtr": false,
    "rts": false,
    "ok": true
  },
  "buffer": {
    "history_bytes": 8388608,
    "oldest_seq": 0,
    "newest_seq": 0
  },
  "capabilities": ["replay", "status", "ro"]
}
```

`HELLO_ACK` 示例：

```json
{
  "protocol": 1,
  "relay_version": "0.1.0",
  "device_id": "tester-01/sv15",
  "heartbeat_s": 5,
  "heartbeat_timeout_s": 15,
  "lease_ttl_s": 30,
  "max_frame": 65536,
  "max_replay_bytes": 4194304
}
```

错误码：

| code | 含义 |
|---|---|
| `auth` | token 无效/过期/无权限 |
| `version` | 协议版本不兼容 |
| `duplicate` | 同一 device_id 已有活跃 bridge |
| `bad_frame` | 帧格式/JSON 非法 |
| `limit` | 连接数/帧大小超限 |
| `internal` | relay 内部错误 |

### 6.6 ATTACH / ATTACH_ACK

`ATTACH` 示例：

```json
{
  "protocol": 1,
  "role": "client",
  "device_id": "tester-01/sv15",
  "token": "<alice-token>",
  "mode": "rw",
  "from_seq": 123456,
  "boot_id": "9f1c...",
  "last_n": 1048576,
  "client": "ttypal 0.10.0"
}
```

- `from_seq` 和 `last_n` 二选一；`last_n` 优先。
- `boot_id` 不匹配时，relay 忽略 `from_seq`，改用 `last_n`，并在 `ATTACH_ACK` 中置 `reset=true`；`from_seq` 超出 bridge 缓冲范围时由 bridge 回 `GAP`，client 在本地日志记录一次断流。
- `mode=rw` 需要写者租约；`mode=ro` 只收 DATA，不发 TX。

`ATTACH_ACK` 示例：

```json
{
  "device_id": "tester-01/sv15",
  "mode": "rw",
  "boot_id": "9f1c...",
  "oldest_seq": 0,
  "newest_seq": 123456,
  "serial_ok": true,
  "reset": false,
  "lease_ttl_s": 30
}
```

`ATTACH_ERR` code：

| code | 含义 |
|---|---|
| `auth` | token 无效/无该设备权限 |
| `not_found` | device_id 不存在 |
| `offline` | bridge 不在线 |
| `busy` | 已有写者/已有 client（MVP） |
| `read_only` | 该 client 只有只读权限，但请求了 rw |
| `version` | 协议版本不兼容 |
| `limit` | 超过连接/客户端限制 |

### 6.7 DATA / TX / STATUS

`DATA` payload：

```text
+----------------+---------------------------+
| seq (u64 BE)   | bytes                     |
+----------------+---------------------------+
```

- `seq` 是第一个字节的偏移；后续字节连续。
- `flags & 0x01` 表示 replay 数据；client 可以用它区分历史/直播，但排序仍以 `seq` 为准。
- 单帧建议 4–16 KiB；不要超过 64 KiB。

`TX` payload：原始字节，无额外头。bridge 收到后写入 COM；写失败上报 `STATUS`/`ERROR`，不重放。

`STATUS` 示例：

```json
{
  "serial_ok": false,
  "port": "COM7",
  "error": "device removed",
  "ts": 1763550000000
}
```

- bridge 在 COM 打开/关闭/错误时发送；relay 缓存最近状态并转发给当前 client。
- client 收到后写入本地日志/状态，不把它当作串口数据。

`GAP` 示例：

```json
{
  "boot_id": "9f1c...",
  "oldest_seq": 100000,
  "newest_seq": 120000,
  "lost_bytes": 20000
}
```

- 当 client 请求的 `from_seq` 早于 `oldest_seq`，或 bridge 发送队列溢出时发送。
- client 在本地日志中插入可见的 gap 标记，并更新统计。

### 6.8 心跳与租约

- 心跳间隔 5 秒，超时 15 秒（3 次丢失）。
- bridge 心跳携带 `rx_seq`、`oldest_seq`、`newest_seq`、`serial_ok`、`consumers`。
- client 心跳续租；relay 在 `lease_ttl_s`（默认 30 秒）内没收到续租则撤销写者租约，并给 client 发 `ERROR lease_expired`。
- relay 心跳超时则关闭对应连接，释放租约，更新设备离线状态。
- TCP keepalive 作为补充，不能替代应用层心跳。

### 6.9 版本兼容

- `protocol` 是整数，当前为 `1`。
- relay 支持当前协议和上一个 minor 版本；不兼容时 `HELLO_ERR/ATTACH_ERR code=version`。
- 滚动升级顺序：relay → bridge → client；relay 先支持新旧两版。
- `bridge_version`/`client_version` 只用于诊断，不参与功能协商（MVP）。

## 7. Relay 设计

### 7.1 状态模型

relay 内存中维护：

```text
devices[device_id] = {
  bridge_conn,          # 当前 bridge 连接
  info,                 # HELLO 中的串口/版本/缓冲信息
  boot_id,
  serial_ok,
  oldest_seq,
  newest_seq,
  last_seen,
  client,               # MVP 单 client；后续为 consumers 集合
  lease,                # {client, mode, expires}
}
```

- 不持久化设备状态；relay 重启后由 bridge 重连重建。
- 设备离线时保留最后元数据一段时间，便于 `LIST` 显示；时间可配置。
- 同一 `device_id` 只允许一个活跃 bridge；重复连接返回 `HELLO_ERR duplicate`。

### 7.2 注册与配对

1. bridge 连接后发 `HELLO`；relay 校验 token → device_id/ACL。
2. 校验通过后返回 `HELLO_ACK`，设备标记在线。
3. client 发 `ATTACH`；relay 校验 token/ACL/设备状态/租约。
4. 通过后建立 pairing：
   - 向 bridge 发 `REPLAY_REQ`；
   - 向 bridge 发 `STREAM_START`（如尚未开始）；
   - 向 client 回 `ATTACH_ACK`；
   - 转发 replay DATA、GAP，然后 live DATA。
   - 顺序很关键：`REPLAY_REQ` 必须在 `STREAM_START` 之前；bridge 的发送 goroutine 串行处理，保证 replay 帧先于 live 帧。
5. client `DETACH`/断开：向 bridge 发 `STREAM_STOP`，释放租约。

### 7.3 单写者租约

- `mode=rw` 需要租约；`mode=ro` 不需要。
- 租约由 client 心跳续期；relay 定时清理过期租约。
- 租约被撤销/过期时：
  - 给该 client 发 `ERROR code=lease_expired`；
  - 停止接收其 TX（后续 TX 返回 `ERROR read_only`）；
  - bridge 不需要感知租约，因为 TX 只在 relay 侧过滤。
- 写者断开时立即释放租约；MVP 其他 client 收到 `busy`，需要之后重新 `ATTACH`，relay 不做排队。
- MVP 每 device 只允许一个 client；该 client 可选 `rw`/`ro`。多客户端（一写多读）后续扩展，届时 ro 可多个、rw 仍唯一。

### 7.4 转发与背压

- 每个 bridge 一个 reader task，解析帧并按类型分发。
- 每个 client 一个 writer task + `asyncio.Queue`（默认 512 KiB）。
- DATA 帧使用 `put_nowait`；队列满时丢弃最旧 DATA，标记 gap，并尽快发 `GAP`；**绝不让 bridge 的读循环因单个 client 变慢而阻塞**。
- 控制帧（ERROR/GAP/HEARTBEAT）优先，不参与 DATA 丢帧。
- TX 不进入 DATA 队列；bridge 离线/租约丢失时直接返回 `ERROR`，不缓存、不重放。
- `TCP_NODELAY`；TLS 连接建立后不额外缓冲。

### 7.5 Relay 重启与故障

- relay 不保存历史；重启后：
  - bridge 自动重连，发 `HELLO`；
  - client 自动重连，发 `ATTACH` + `from_seq`/`last_n`；
  - bridge 的历史环形缓冲仍在，可以回放。
- bridge 断开：
  - 标记设备离线；
  - 给当前 client 发 `ERROR code=offline` 并关闭（MVP 简单处理），client 重连/重试；
  - 释放租约。
- client 断开：
  - 释放租约；
  - 向 bridge 发 `STREAM_STOP`（无 consumer 时停止直播，继续缓冲）。
- relay 进程崩溃：systemd 拉起；所有连接重建；无持久状态需要恢复。

### 7.6 配置

```toml
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "/etc/ttypal/relay.crt"
tls_key = "/etc/ttypal/relay.key"
# client_ca = "/etc/ttypal/clients-ca.pem"   # mTLS 可选

[auth]
tokens_file = "/etc/ttypal/tokens.toml"

[limits]
max_frame = 65536
client_queue_bytes = 524288
heartbeat_s = 5
heartbeat_timeout_s = 15
lease_ttl_s = 30
max_connections = 256
max_clients_per_device = 1        # MVP；后续放宽
max_replay_bytes = 4194304

[log]
level = "info"
file = "/var/log/ttypal/relay.log"
audit = true
```

`tokens.toml` 示例（权限 `0600`）：

```toml
[devices."tester-01/sv15"]
token = "<device-token>"
clients = ["alice", "bob"]

[clients.alice]
token = "<alice-token>"
devices = ["tester-01/*"]
mode = "rw"

[clients.bob]
token = "<bob-token>"
devices = ["tester-01/*"]
mode = "ro"
```

- MVP 使用明文 token + 文件权限；后续支持 hash（scrypt/argon2）和轮换。
- token 不写日志；错误消息不包含 token。
- 后续可接 LDAP/SSO 替换 client token。

### 7.7 鉴权与审计

- bridge token → 只允许 `HELLO` 该 device_id；不能冒充其他设备。
- client token → ACL 限定可 attach 的 device；`rw`/`ro` 权限分开。
- 审计事件（JSON lines/日志）：
  - `bridge_connect/hello_ok/hello_err`
  - `client_attach/attach_err/detach`
  - `lease_grant/lease_expire/lease_revoke`
  - `bridge_offline/client_timeout`
  - `gap_drop`
- 审计只记元数据（device_id、client 名、远端 IP、字节数、错误码），不记串口内容。
- 连接数/认证失败限流；失败多次断开并记录。

### 7.8 部署

```ini
# /etc/systemd/system/ttypal-relay.service
[Unit]
Description=ttypal serial relay
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ttypal
Group=ttypal
ExecStart=/usr/local/bin/ttypal-relay --config /etc/ttypal/relay.toml
Restart=always
RestartSec=2
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/log/ttypal

[Install]
WantedBy=multi-user.target
```

- 防火墙：测试员网段/开发网段 → relay:7443；不暴露公网。
- DNS：`ttypal-relay.corp.example`；证书 SAN 匹配。
- 监控：systemd 状态、日志、`ttypal-remote list` 健康检查；后续 Prometheus。
- 升级：重启 relay；bridge/client 自动重连；bridge 缓冲保留最近数据；relay 无状态。
- 备份：只备份配置/证书/token 文件；不备份串口数据。

## 8. Go Bridge 设计

### 8.1 目录与模块

```text
bridge-go/
  go.mod
  cmd/ttypal-bridge/main.go
  internal/config/       # TOML 配置 + CLI
  internal/serial/       # COM 枚举/打开/读写/重开
  internal/protocol/     # 帧编码/解码
  internal/ringbuf/      # 历史环形缓冲
  internal/link/         # TLS 连接/HELLO/心跳/重连
  internal/logging/      # slog + 轮转
  internal/diag/         # --diagnose
```

- 模块路径按实际仓库地址设置（例如 `github.com/<org>/ttypal/bridge`）。
- `bridge-go/` 不参与 Python `pyproject.toml` 打包；CI 单独构建。
- Go 版本 1.22+；依赖：
  - `go.bug.st/serial`（串口 + enumerator）；
  - `github.com/BurntSushi/toml` 或 `pelletier/go-toml/v2`（配置）；
  - 日志轮转可用 `gopkg.in/natefinch/lumberjack.v2` 或自写小轮转；
  - 标准库 `crypto/tls`、`net`、`context`、`log/slog`。

### 8.2 COM 枚举与打开

- `port = "auto"`：
  - 用 enumerator 列出 USB 串口；
  - 如配置了 `vid`/`pid`/`serial_number`，按这些过滤；
  - 恰好一个匹配 → 使用；多个 → 报错并列出候选，要求配置明确；
  - 没有匹配 → 退避重试，上报 `serial_ok=false`。
- `port = "COM7"` 或 Linux `/dev/serial/by-path/...` 时直接使用。
- 打开后显式设置 `DTR=false`、`RTS=false`（SV15 为三线 UART）；注意部分驱动在 open 瞬间会脉冲 DTR，spike 要验证。
- 打开后 `ResetInputBuffer` 清掉陈旧数据；之后持续读。
- 读循环使用 4 KiB 缓冲 + 短超时；写循环独立，`Write` 失败/超时视为串口异常。
- 硬件流控：`go.bug.st/serial` 对 RTS/CTS 的支持需要 spike 确认；SV15 为 `none`，MVP 只保证无流控。若后续板子需要 RTS/CTS，可能需要在 Windows 上使用 syscall 扩展或退回 pyserial 方案。

### 8.3 环形缓冲与回放

```text
type Ring struct {
    buf        []byte   // 固定容量 history_bytes
    start      int      // 最旧字节位置
    size       int      // 当前有效字节数
    oldestSeq  uint64   // start 对应 seq
    nextSeq    uint64   // 下一个写入 seq
    lostBytes  uint64
}
```

- 写入时覆盖最旧数据；`oldestSeq` 前进；`lostBytes` 增加。
- 回放请求：
  - `last_n`：从 `max(oldestSeq, nextSeq-last_n)` 开始；
  - `from_seq`：在 `[oldestSeq, nextSeq)` 内则从 `from_seq` 开始；否则先发 `GAP(oldestSeq)`，再从 `oldestSeq` 开始。
- 回放时对范围做快照（最多 `max_replay_bytes`），释放锁后再发；不要持锁做网络写。
- 直播与回放由单一发送 goroutine 串行化：先 replay，再 live；MVP 单 client，不需要 targeted replay。
- 发送队列有界（如 256 KiB）；网络慢时丢最旧，保留历史 ring；client 可通过 replay 补回。

### 8.4 网络与重连

- `tls.Dial`，使用系统证书池或 `ca_file`；校验 `ServerName`；禁止生产 `InsecureSkipVerify`。
- 连接成功后发 `HELLO`；`HELLO_ACK` 后启动心跳和读写循环。
- 断线：指数退避 + jitter（0.5s → 30s），保持 COM 打开，继续缓冲；重连后重新 `HELLO`。
- 认证/版本错误：记录明确错误并退出（不要无限重试）。
- 心跳 5s；15s 无响应主动断开重连。
- 发送/接收都用 `context` 取消；退出时发 `BYE`（尽力）。
- COM 打不开也连 relay，发 `HELLO serial.ok=false`，让开发人员能在 `LIST`/`STATUS` 看到原因；COM 恢复后发 `STATUS` 并开始推流。

### 8.5 配置

```toml
[relay]
url = "tls://ttypal-relay.corp.example:7443"
token = "REPLACE_ME"
device_id = "tester-01/sv15"
ca_file = "C:\\ProgramData\\ttypal\\corp-ca.pem"
server_name = "ttypal-relay.corp.example"

[serial]
port = "auto"
# vid = "0403"
# pid = "6001"
# serial_number = "A1234567"
baud = 1500000
data_bits = 8
parity = "none"
stop_bits = 1
flow = "none"        # MVP: none
dtr = false
rts = false

[buffer]
history_bytes = 8388608
send_queue_bytes = 262144

[reconnect]
min_delay_ms = 500
max_delay_ms = 30000
heartbeat_s = 5

[log]
dir = "%LOCALAPPDATA%/ttypal/logs"
level = "info"
max_size_mb = 10
max_files = 5
```

- token 可用环境变量覆盖（`TTYPAL_BRIDGE_TOKEN`），避免写进配置文件。
- CLI：`--config`、`--port`、`--baud`、`--relay`、`--token`、`--device-id`、`--diagnose`、`--version`、`--log-level`、`--log-dir`。
- 配置路径默认：`%PROGRAMDATA%\ttypal\bridge.toml`（管理员部署）或 exe 同目录 `ttypal-bridge.toml`（绿色分发）。

### 8.6 日志与诊断

- `slog` 文本/JSON；文件轮转；控制台输出。
- 事件：`startup`、`config`、`serial_open`、`serial_error`、`relay_connect`、`relay_disconnect`、`hello`、`attach`、`stream_start`、`stream_stop`、`tx`、`gap`、`shutdown`。
- 默认不记录串口 payload；调试时 `--log-serial` 显式开启，并提示可能包含敏感信息。
- `--diagnose` 输出：
  - 版本、OS/架构、配置文件路径；
  - COM 口列表（名字、VID/PID、序列号、描述）；
  - 串口打开测试（可选）；
  - relay DNS/TLS 连通性；
  - token 是否存在（不打印值）；
  - 缓冲/心跳参数。
- 诊断输出可直接发给开发人员，便于远程排查。

### 8.7 生命周期与 Windows UX

- MVP：控制台程序；`--install-startup` 在 `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup` 创建快捷方式；`--uninstall-startup` 删除；不需要管理员。
- 单实例：Windows 命名互斥量（`Local\ttipal-bridge-<device_id>`）；Linux 锁文件；防止两个进程打开同一个 COM。
- 托盘：Phase 2；优先选不依赖 cgo 的方案，保证 Linux 交叉编译；否则用独立小工具。
- Windows 服务：Phase 3；`golang.org/x/sys/windows/svc`；需要管理员安装；适合无人值守测试机。
- 退出：SIGINT/SIGTERM/控制台 Ctrl-C；关闭 COM；发 `BYE`；flush 日志。
- 自动更新：Phase 3；签名 manifest + 替换 exe；MVP 手动替换。

### 8.8 打包与签名

```bash
# Linux 交叉编译 Windows x64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=0.1.0" \
  -o dist/ttypal-bridge.exe ./cmd/ttypal-bridge

# ARM64 Windows（后续）
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 \
  go build -trimpath -ldflags "-s -w" \
  -o dist/ttypal-bridge-arm64.exe ./cmd/ttypal-bridge
```

- 产物约 5–7 MB；无运行时、无解压、启动 <100 ms。
- 版本信息/图标：`goversioninfo` 或资源文件（可选）。
- 签名：Windows `signtool` 或 Linux `osslsigncode`；SHA256 时间戳；证书按公司流程。
- 分发：zip（exe + `ttypal-bridge.toml.example` + `README.txt` + SHA256）；内网文件服务器/软件中心。
- Defender/SmartScreen：spike 必须记录；若被拦，签名/提交误报/内部 allowlist；仍不行则退回 Python bridge。
- 不依赖 Python、不依赖 VC++ 运行库（Go 静态链接）。

## 9. Python Client 设计

### 9.1 RemoteSerialConnection

实现与 `SerialConnection` 相同的 duck-typed 接口：

```text
open()
close()
read(size=None) -> bytes
write(data)
pause()
resume()
reconnect(retries=5, delay=2) -> bool
is_open
port
baudrate
```

- `port = "remote:<device_id>"`，`baudrate` 来自 board config（仅展示/日志）。
- `open()`：TLS 连接 relay → `ATTACH` → 等待 `ATTACH_ACK` → 启动接收线程/心跳线程。
- `read()`：从本地 RX 缓冲取数据；无数据时短暂 sleep 返回 `b""`，保持与现有 reader 循环兼容。
- `write()`：发 `TX`；relay 离线/只读/租约丢失时抛 `RemoteSerialError`，由 CLI/daemon 显示。
- `pause()/resume()`：为 ZMODEM 预留；MVP 不保证 ZMODEM 远程可用（见 9.6）。
- `reconnect()`：重连 TLS，带 `boot_id`/`from_seq`（或 `last_n`）重新 `ATTACH`；启动接收线程；成功返回 `True`。
- 接收线程处理：
  - `DATA`：按 `seq` 去重/检测 gap；写入缓冲；
  - `GAP`：记录 gap 统计，并在本地日志插入可见标记；
  - `STATUS`：记录串口状态；
  - `ERROR`：根据 code 抛出/记录；
  - `HEARTBEAT`：回应。
- 心跳线程：每 5s 发心跳；`rw` 模式续租；租约丢失时标记只读/报错。
- 线程安全：读写锁保护缓冲；`write` 与心跳可并发；网络写用锁串行化。
- 错误类型：
  - `RemoteAuthError`、`RemoteOfflineError`、`RemoteBusyError`、`RemoteReadOnlyError`、`RemoteProtocolError`、`RemoteConnectionError`。
- 本地日志：仍由 `Logger` 写开发机；不依赖 relay 保存日志。
- gap 标记：在串口日志中写入 `\r\n[ttypal] remote gap: lost <n> bytes (seq <a>-<b>)\r\n`，或写 daemon 日志；确保 `ttypal-tail` 能看到。

### 9.2 transport 工厂与 CLI

新增 `ttypal/transport.py`：

```python
def create_connection(cfg, remote=None):
    if remote:
        from .remote_conn import RemoteSerialConnection
        return RemoteSerialConnection(...)
    from .serial_conn import SerialConnection
    return SerialConnection(...)
```

- `main.py` / `cli_headless.py` 增加：
  - `--remote <url>`（`tls://host:port`）
  - `--device <device_id>`
  - `--remote-token` / `TTYPAL_REMOTE_TOKEN`
  - `--remote-ca`
  - `--remote-mode rw|ro`
- board config 增加 `[remote]` 段（见 9.5）；CLI 覆盖配置。
- `ttypal-daemon` 的 reader 循环在异常时也应调用 `conn.reconnect()`（目前只 break），否则 daemon 模式下远端断线不会恢复；这是实现时的小改动。
- `ttypal-tail`/`ttypal-send` 不直接连 relay；它们连本地 daemon socket，由 daemon 的 transport 负责远端。
- `pyproject.toml` 增加 `ttypal-relay`、`ttypal-remote` 入口；**不增加** `ttypal-bridge`（bridge 是 Go 二进制）。
- Go bridge 不导入 Python 包，因此不需要为了 Windows 做 `__init__.py` 懒加载，也不要把 `serial_conn`/`terminal`/`session` 跨平台化；Python 侧只新增 relay/client 模块。

### 9.3 设备发现

新增 `ttypal-remote` 命令（或 `ttypal remote` 子命令）：

```sh
ttypal-remote list --relay tls://ttypal-relay.corp:7443 --token "$TTYPAL_REMOTE_TOKEN"
```

- 使用 `LIST_REQ`/`LIST_RESP`；输出设备 ID、在线/离线、串口状态、是否 busy、bridge 版本、最后心跳。
- 只显示 token ACL 允许的设备。
- 后续可加 `ttypal-remote status`/`doctor`。

### 9.4 本地 daemon 与 AI

- `ttypal-daemon start -b sv15 --remote ...`：daemon 持有远端连接，AI/脚本通过本地 Unix socket 的 `TtypalClient` 操作，行为与本地串口一致。
- 人类 TUI + AI 同时使用：二选一持有远端连接；交互式 ttypal 自带 socket server，可让 AI 注入命令；不要同时启动 daemon 和交互式 ttypal 抢同一 device（relay 会 busy）。
- 多设备：每个 device 一个 session/daemon；`-S` 区分。

### 9.5 配置

board TOML：

```toml
[serial]
port = ""                 # 远端模式不使用
baudrate = 1500000
bytesize = 8
parity = "none"
stopbits = 1

[remote]
relay = "tls://ttypal-relay.corp.example:7443"
device = "tester-01/sv15"
token_env = "TTYPAL_REMOTE_TOKEN"
ca_file = "/etc/ssl/certs/corp-ca.pem"
mode = "rw"
last_n = 1048576
```

CLI 示例：

```sh
export TTYPAL_REMOTE_TOKEN='<alice-token>'

ttypal-remote list --relay tls://ttypal-relay.corp.example:7443 \
  --ca-file /etc/ssl/certs/corp-ca.pem

ttypal -b sv15 --remote tls://ttypal-relay.corp.example:7443 \
  --device tester-01/sv15

ttypal-daemon start -b sv15 --remote tls://ttypal-relay.corp.example:7443 \
  --device tester-01/sv15

ttypal-send -S sv15 --wait '~ # ' 'cat /proc/version'
ttypal-tail -S sv15 -f
```

### 9.6 ZMODEM / pause/resume

- 现有 `ZmodemTransfer` 依赖 `conn.pause()/resume()` 和直接 `conn.read()/write()`。
- `RemoteSerialConnection` 的接收线程与 ZMODEM 直接读会竞争；需要专门设计：
  - pause 时停止接收线程投递 DATA，由 ZMODEM 同步读帧；
  - 或为 ZMODEM 提供独立的原始流模式。
- MVP 不承诺远程 ZMODEM；先保证交互/`send`/日志。ZMODEM 作为 Phase 4，单独测试；RK FIQ debugger 的老问题仍然存在。

## 10. 配置汇总

### 10.1 Bridge（Windows）

见 8.5。

### 10.2 Relay（Linux）

见 7.6。

### 10.3 Client（开发机）

见 9.5。

## 11. 故障模式与恢复

| 故障 | 现象 | 处理 | 恢复 |
|---|---|---|---|
| bridge ↔ relay 断 | relay 收不到数据 | bridge 继续读 COM、进历史 ring、退避重连 | 重连后 HELLO，client 按 `from_seq` replay |
| relay ↔ client 断 | client 收不到数据 | relay 丢弃该 client 的队列；bridge 不受影响 | client 重连/ATTACH + replay |
| relay 重启 | 所有连接断 | bridge/client 自动重连；relay 无状态 | 重建注册/租约；bridge 缓冲回放 |
| bridge 重启 | `seq` 归零 | 新 `boot_id`；client 检测到 boot_id 变化，改用 `last_n` | 历史丢失；记录断流 |
| COM 拔插 | 读/写错误 | bridge 关闭端口，按 VID/PID/序列号重开；`STATUS` 上报 | COM 恢复后继续；期间 gap |
| COM 写阻塞/EIO | TX 失败 | bridge 关闭/重开；不重放 TX | client 收到错误，用户重试 |
| client 慢 | relay 队列积压 | 丢最旧 DATA + GAP；不阻塞 bridge | client 收到 gap；可重新 attach replay |
| token 错误 | HELLO/ATTACH 失败 | 拒绝并关闭；审计 | 修配置/token |
| 重复 device_id | 第二个 bridge 被拒 | `HELLO_ERR duplicate` | 停掉旧 bridge 或改 device_id |
| 网络黑洞 | 心跳超时 | relay/bridge 关闭连接、释放租约 | 自动重连 |
| relay 过载 | 连接/队列满 | 拒绝新连接/丢帧 + 错误 | 扩容/限流 |

## 12. 性能与容量

- 1,500,000 baud，8N1 = 10 bit/byte → **150,000 B/s** 每路。
- bridge 历史 8 MB ≈ 56 秒满载连续数据；控制台日志通常突发，实际覆盖更久。
- relay 每 client 队列 512 KiB ≈ 3.5 秒；慢 client 丢最旧并标 gap。
- 帧开销：6 B 头 + 8 B seq / 4 KiB 数据 ≈ 0.34%。
- 延迟：内网 LAN 通常 <5 ms；TLS 只在连接时握手；数据帧不额外 flush；`TCP_NODELAY`。
- Go bridge：CPU 通常 <5%，内存约 20–40 MB（含 8 MB ring）。
- Python relay：每连接约 1–2 MB；50 路设备约 100 MB 量级；asyncio 足够。
- 规模建议：MVP 5–10 个测试员/设备；50 路以内 Python relay 无需 Go；上百路再评估。
- 时钟：心跳/租约用 monotonic；日志时间戳用本地时间；设备间不要求时钟同步。

## 13. 安全与威胁模型

### 13.1 资产

- 串口控制台（可能是 root shell）。
- device token / client token。
- 串口日志（可能含密码、密钥、客户数据）。
- relay 配置/证书。

### 13.2 威胁与缓解

| 威胁 | 缓解 |
|---|---|
| 未授权 client 连 relay | TLS + client token + ACL；失败限流/审计 |
| 未授权 bridge 冒充设备 | 每设备独立 token；重复 device_id 拒绝；可选 mTLS |
| 中间人 | TLS 校验主机名/CA；禁止生产 `insecure`；内网 CA |
| token 泄露 | 文件 0600/ACL；不写日志；可轮换；后续 DPAPI/keyring |
| relay 被攻破 | 最小职责、无历史、只转发；独立低权限用户；host 加固；后续 E2E |
| 测试员 PC 被攻破 | bridge 只开配置的 COM/连配置的 relay；无任意命令执行；签名；最小权限 |
| 重放/串流混淆 | `boot_id` + `seq`；TLS；token |
| 两个人同时写 | 单写者租约；只读模式；心跳续租 |
| 日志泄露敏感信息 | 默认不记录 payload；本地日志权限；relay 不存 payload |
| DoS | 帧大小/连接数/队列上限；认证失败限流；心跳超时 |
| AppLocker/WDAC 拦截 | 代码签名/内部 allowlist；spike 提前验证 |

### 13.3 信任边界

- relay 终止 TLS，能看到明文串口数据；必须是可信内网服务器，最小权限、加固、限制访问。
- 如果 relay 不可信，后续加 bridge↔client 端到端加密（relay 只转发密文）；MVP 不做。
- 串口数据默认只落开发机本地日志；relay 不长期保存。
- 代码签名是 Windows 分发的必要条件之一；Go 静态 exe 仍需签名。

## 14. 部署与运维

### 14.1 Relay

- 内网 Linux VM/物理机，systemd 常驻；DNS 固定名。
- TLS 证书：公司内网 CA；SAN 匹配 DNS；到期轮换。
- token 文件权限 0600，属主 `ttypal`；不放入代码仓库。
- 防火墙：只允许测试员/开发网段访问 7443；不暴露公网。
- 日志：`/var/log/ttypal/relay.log`，轮转；审计单独文件可选。
- 监控：systemd、连接数、认证失败、设备在线数；后续 Prometheus。
- 升级：先升级 relay（兼容旧协议），再升级 bridge/client；重启后自动重连。
- 备份：配置/证书/token；不备份串口数据。

### 14.2 Bridge（测试员 Windows）

- 分发 zip：`ttypal-bridge.exe`、`ttypal-bridge.toml.example`、`README.txt`、SHA256。
- 测试员步骤：插 USB-UART → 确认 COM/驱动 → 解压 → 填 relay/device/token → 双击运行 → 开机自启（可选）。
- 无管理员：exe 普通用户运行；自启动放用户 Startup；驱动安装可能需要 IT。
- 升级：停止旧 exe → 替换 → 启动；Phase 3 自动更新。
- 诊断：`ttypal-bridge.exe --diagnose > diag.txt`，发给开发人员。
- 安全：token 文件 ACL；不要放在共享目录；日志目录权限。

### 14.3 Client（开发机）

- `pip install -U ttypal-ai`；`ttypal-remote list` 确认设备在线。
- token 用环境变量/keyring，不放 shell history。
- 本地日志目录权限；`ttypal-tail` 查看。
- 多设备用 `-S` 区分 session。

## 15. 测试策略与验收

### 15.1 单元测试

- Go：
  - 帧编码/解码、半包/粘包、非法长度/类型；
  - ring buffer 覆盖写、`oldest_seq`/`next_seq`、replay 范围、gap；
  - 配置解析、COM 检测过滤（mock enumerator）；
  - 重连状态机、心跳/租约计时；
  - `go test -race ./...`。
- Python：
  - `remote_protocol` 帧编解码、JSON 校验；
  - `Relay` 注册/attach/租约/超时/队列丢弃；
  - `RemoteSerialConnection` 读/写/重连/gap 去重；
  - `transport` 工厂、CLI 参数；
  - 现有 `make test` 全部通过。

### 15.2 跨语言集成

- Linux PTY 模拟串口：Go bridge ↔ Python relay ↔ Python client。
- golden frames：Python 生成，Go 解码；Go 生成，Python 解码。
- 断线/重连：停 relay、杀 bridge、慢 client、duplicate attach、token 错误、lease 过期。
- 故障注入：toxiproxy 或 netem 增加延迟/丢包/断连；验证 replay/gap。
- 真实串口：Orange Pi + SV15（Linux bridge 或 Go bridge），验证 1.5M/启动日志/回放。

### 15.3 Windows 硬件测试

- 适配器：FTDI、CP210x、CH340（记录兼容性）。
- 1.5M loopback：1 MB/10 MB 图案，SHA256 一致；60 分钟无丢字节。
- 拔插/COM 重编号：按 VID/PID/序列号重开，≤5 秒。
- DTR/RTS：设置 false；确认不复位板子。
- 休眠/恢复、网络切换：自动重连。
- 普通用户运行；Defender/SmartScreen 结果；开机自启。
- 真实板子：接一块 SV15，验证启动日志、登录、命令、断线重连。
- 多实例/单实例：同一 COM 不允许两个 bridge。

### 15.4 验收标准（MVP）

| 项 | 标准 |
|---|---|
| 1.5M loopback | 10 MB SHA256 一致；60 分钟无丢字节 |
| 断线重连 | relay/bridge 任一重启，5 秒内恢复 |
| 回放 | attach 可看到最近 ≥1 MB 历史；gap 有标记 |
| 本地日志 | `ttypal-tail` 正常，时间戳/轮转正常 |
| 交互 | `ttypal --remote` 可登录、执行命令、reboot |
| AI | `ttypal-daemon --remote` + `ttypal-send` 正常 |
| 安全 | 无 token/错 token 被拒；只读不能 TX；租约生效 |
| Windows | 普通用户可运行；自启动；诊断可用 |
| 性能 | 5 路并发时 relay/bridge CPU/内存可接受 |
| 稳定性 | 24 小时长测无泄漏/崩溃 |

### 15.5 文档与用例

- 新增 `docs/remote.md`（用户指南）、`docs/windows-bridge.md`（测试员指南）、`docs/relay.md`（运维）。
- 更新 `docs/architecture.md` 模块图、`README.md`、`.agents/skills/ttypal/SKILL.md`。
- 新增自动化用例到 `docs/test-cases.md`；手动用例到 `docs/manual-test-cases.md`。
- 按 `AGENTS.md`：`make test` 通过后再提交；版本走 minor。

## 16. 分阶段实施（Windows-first）

### M0：Windows serial spike（先做）

- Go 最小程序：COM 枚举、1.5M loopback、读写线程、DTR/RTS、拔插重开。
- 交叉编译 Windows exe；在目标 Windows/适配器上跑。
- 记录 Defender/SmartScreen、CPU/内存、丢字节、COM 重编号。
- **Go/no-go**：通过 → Go bridge；不通过 → Python bridge + pyserial（备选）。

### M1：Go bridge MVP

- 配置、日志、`--diagnose`、单实例。
- TLS 连接 Python 测试 server；HELLO/心跳/DATA/TX/replay。
- 环形缓冲 + `seq`/`boot_id` + gap。
- Linux PTY 集成测试；Windows loopback 集成测试。

### M2：Python relay + client MVP

- `relay.py`/`cli_relay.py`：TLS、token、注册、attach、租约、转发、replay。
- `remote_protocol.py`、`remote_conn.py`、`transport.py`、`--remote`。
- `ttypal-remote list`。
- 单设备、单 client、rw/ro、本地日志。
- Linux 端到端：Go bridge（PTY）↔ relay ↔ ttypal。

### M3：Windows 生产化

- 真实 USB-UART/板子；拔插/休眠/网络切换。
- 无需 PyInstaller/Python 运行时；Go exe 签名/分发/自启动。
- Defender/SmartScreen/普通用户验证。
- `--diagnose`、日志轮转、单实例。

### M4：多设备/运维/文档

- 多 device/ACL/只读/审计；systemd/监控。
- 真实 SV15 长测；故障注入。
- 文档/测试用例/发布。

### M5：后续增强

- 多消费者 fan-out / targeted replay。
- WSS/443 代理穿透。
- mTLS、端到端加密、relay HA。
- Windows 托盘/服务/自动更新。
- 远程 ZMODEM。

## 17. 备选方案对比

| 方案 | 优点 | 缺点 | 结论 |
|---|---|---|---|
| **Go bridge + Python relay/client（本方案）** | 单静态 exe、交叉编译、无运行时、并发好；relay/client 复用 Python | 两套语言、协议双实现、Go 串口库需 spike | **首选** |
| Python bridge + PyInstaller | 单栈、复用 pyserial/测试 | 必须在 Windows 构建；onefile AV/解压/启动；onefile 误报多 | 备选/回退 |
| com2tcp + socat + PTY | 今天可用、零代码 | 无认证/回放/注册；PTY 单客户端；断线脆弱 | 临时试点 |
| USB/IP（usbipd-win + usbip） | 真 `/dev/ttyUSB`，任何工具可用 | 需管理员/入站可达；USB 层延迟/缓冲溢出；设备从 Windows 消失 | 同 LAN 备选 |
| 硬件串口服务器（Pi Zero + ser2net） | 不依赖测试员 PC、always-on | 需要硬件/重新接线；1.5M 设备支持需确认 | 固定工位备选 |
| C#/.NET bridge | Windows 串口/服务生态好；单文件发布 | 第三语言/生态；跨平台构建不如 Go 简单 | 可评估 |
| Rust bridge | 安全/性能好 | 学习/构建成本高；收益不明显 | 不优先 |
| 远程桌面 | 零开发 | 依赖测试员在线/桌面；不适合高频 | 兜底 |

## 18. 未决问题

1. **TLS**：公司内网 CA 是否可用？是否需要 mTLS？自签 pin 的证书轮换流程？
2. **Token**：按设备还是按测试员发？是否需要 hash/轮换/SSO？token 存 Windows DPAPI 还是配置文件 ACL？
3. **relay 部署**：哪台内网服务器？是否允许 systemd/7443？是否有监控/备份？
4. **多消费者**：是否需要多个开发人员同时看？如果需要，targeted replay 还是 relay 小缓存？
5. **缓冲默认值**：8 MB 是否合适？attach 默认回放 1 MB 还是 4 MB？
6. **Windows UX**：控制台 + 自启动是否够？何时需要托盘/服务/自动更新？
7. **代码签名**：公司是否有证书/签名流程？没有的话内网 allowlist 是否可行？
8. **流控**：未来板子是否需要 RTS/CTS？`go.bug.st/serial` 对硬件流控的支持需 spike；不支持则 Python 或 syscall 扩展。
9. **ZMODEM**：远程是否需要？pause/resume 语义和测试成本。
10. **WSS/代理**：内网是否有只允许 443/HTTP 代理的场景？是否需要 WSS？
11. **多 COM**：一个测试员 PC 是否有多块板子？一个 bridge 进程多路还是多进程？
12. **协议版本策略**：relay 支持 N/N-1 的窗口；bridge/client 升级节奏。

## 19. 参考

- `docs/architecture.md`：现有 ttypal 架构、daemon/socket/logger 设计。
- `docs/test-cases.md`、`docs/manual-test-cases.md`：测试用例维护约定。
- `AGENTS.md`：开发/测试/发布流程。
- `go.bug.st/serial`：Go 串口库（Windows/Linux/macOS + enumerator）。
- RFC 8446（TLS 1.3）、RFC 6455（WebSocket，后续可选）。
