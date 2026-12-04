# ttypal Go components

Unified Go binary for remote serial: `ttypal bridge` exposes a local serial
port, `ttypal client` attaches to a remote device, `ttypal relay` runs the
relay (Linux only). The bridge opens the port and connects **outbound** to a
relay, so the tester PC needs no inbound ports.

Design: [`docs/remote-serial-design.md`](../docs/remote-serial-design.md).

## Status

| Area | State |
|---|---|
| Wire protocol framing (`internal/protocol`) | implemented + unit tests |
| RX history ring, replay planning (`internal/ringbuf`) | implemented + unit tests |
| Serial discovery / auto select / open (`internal/serial`) | implemented + unit tests (hardware test pending) |
| Serial read loop, reopen backoff, TX writes (`internal/pump`) | implemented + unit tests |
| CLI skeleton (`--version`, `--diagnose`, `--config`) | implemented |
| `serialprobe` hardware diagnostic (`cmd/serialprobe`) | implemented |
| Relay link: TLS dial, HELLO, heartbeat, reconnect (`internal/link`) | implemented + fake-relay unit tests |
| Runtime: config, replay, live stream, TX, STATUS (`internal/config`, `internal/bridge`) | implemented + unit tests |
| Unified binary `ttypal bridge|client|relay` (`cmd/ttypal`) | bridge + relay wired; client stub |
| Go relay: TLS, token/ACL, lease, replay, forwarding (`internal/relay`) | implemented + end-to-end unit tests (Linux support) |
| Headless/TUI client (`internal/client`, `internal/tui`) | pending (P2/P4) |

## Build and test

```sh
cd go
go test ./...
go vet ./...
go build -o dist/ttypal.exe ./cmd/ttypal
go build -o dist/ttypal-bridge.exe ./cmd/ttypal-bridge   # legacy alias
```

Cross-compile the Windows binary from Linux:

```sh
cd go
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath \
  -ldflags "-s -w -X github.com/jpwong/ttypal-ai/go/internal/version.Version=0.1.0" \
  -o dist/ttypal.exe ./cmd/ttypal
```

## Run

```powershell
copy ttypal-bridge.toml.example bridge.toml   # fill relay.url / token / device_id
$env:TTYPAL_BRIDGE_TOKEN = "..."              # preferred over a plaintext token
.\dist\ttypal.exe bridge --config bridge.toml --port COM5 --baud 1500000
```

Lookup order: `--config`, then `ttypal-bridge.toml` next to the exe, then
`%PROGRAMDATA%\ttypal\bridge.toml`. `--diagnose` prints the resolved config,
serial settings, ports and auto-selection without connecting.

## Relay (Linux)

```sh
ttypal relay --config /etc/ttypal/relay.toml --diagnose
ttypal relay --config /etc/ttypal/relay.toml
```

`relay.toml.example` and `tokens.toml.example` describe the format. TLS is
mandatory; use a CA-signed certificate (or pin a self-signed CA in the bridge
with `relay.ca_file`). Tokens are plaintext for the MVP and must be `0600`.

Relay behaviour implemented so far:

- bridge HELLO with per-device token, duplicate device rejection;
- client ATTACH with token/ACL (`rw`/`ro`), single client per device, `busy`;
- replay orchestration (`REPLAY_REQ` then `STREAM_START`), live DATA/GAP/STATUS
  forwarding, TX and TX_ACK;
- heartbeat/liveness deadlines, write lease with expiry (`lease_expired`),
  `STREAM_STOP` on detach;
- `LIST_REQ`/`LIST_RESP` filtered by the client ACL.

## Protocol notes

- 6-byte header: `type:u8`, `flags:u8`, `length:u32` (big-endian), max payload
  65536 bytes.
- `DATA` payload: `seq:u64` (big-endian) + bytes. `flags & 0x01` marks replay.
- `seq` is the byte offset in the RX stream since bridge start; `boot_id`
  changes when the bridge restarts.
- The ring keeps the last `history_bytes` and drops the oldest on overflow,
  counting dropped bytes in `lost_bytes`.

## M0 hardware result (2026-12-04)

Setup: FTDI FT2232 (`VID_0403 PID_6010`) as `COM5`, 1.5 Mbaud 8N1, no flow
control. The target is a **3-wire UART** (TX/RX/GND only), so DTR/RTS are not
wired; the bridge still configures them low so adapters that do wire them are
never driven high. Target board runs Debian 6.12.69 aarch64 with a root
console.

| Check | Result |
|---|---|
| RX 1 MiB pattern (`head -c 1048576 /dev/zero \| tr '\0' 'A'`) | SHA256 matches, 0 bytes lost |
| RX burst (`timeout 3 cat /dev/zero`) | 459,236 NUL bytes contiguous, no gaps |
| Throughput | ~153 KB/s, i.e. full 1.5 M line rate (10 bit/byte) |
| TX 1 MiB pattern (`B` repeated) | board-side `sha256sum` matches host hash |
| Reset on open | not applicable (3-wire, no DTR/RTS); `/proc/uptime` stayed at 680,825 s across opens |
| Command round-trip | root prompt, `uname -a`, pipelines all work |

Still pending for M0 sign-off: replug / COM renumbering, 10 MiB and 60 min
soak, and a true TX-RX loopback (needs a jumper or a second adapter; the board
console only allows the patterns above).

### Sustained-rate findings (same day, longer runs)

Short 1 MiB runs were clean, but longer runs exposed loss. Loopback adapter:
FT232R (VID_0403 PID_6001, TX-RX shorted); board link: FT2232D (VID_0403
PID_6010).

| Test | Result |
|---|---|
| Loopback 1 MiB @ 1.5 M | 0/5 lossless (81-858 bytes lost per run) |
| Loopback 1 MiB @ 1 M | 3/3 lossless |
| Loopback 1 MiB @ 921600 | 1/3 lossless |
| Loopback 1 MiB @ 500 k | 1/2 lossless |
| Loopback 256 KiB @ 115200 | 2/2 lossless |
| Loopback 10 MiB @ 1 M | 5,649 bytes lost (0.054%) |
| Board RX 10 MiB @ 1.5 M | 816 bytes lost (~133 KB/s effective) |
| Board RX 10 MiB @ 1.5 M + `timeBeginPeriod(1)` | 873 bytes lost |
| Loopback 1 MiB @ 1.5 M + `timeBeginPeriod(1)` | 3/5 lossless |

Interpretation: **1.5 Mbaud sustained transfers are not lossless on this
Windows host with the FTDI VCP driver.** The FT232R has a 256-byte RX FIFO
(1.7 ms at 1.5 M) and the FT2232D about 384 bytes (2.6 ms); occasional Windows
USB scheduling delays overflow it. Lowering the baud reduces but does not
eliminate loss (10 MiB still lost 5.6 KB at 1 M). FTDI `LatencyTimer` 1 ms and
`USBTransferSize`/`InBufferSize` 64 KiB made things worse and were rolled back
to defaults. `timeBeginPeriod(1)` helps short bursts but not the 10 MiB run.

Implication for M0: the current host + VCP path does not meet the "1.5 M, no
lost bytes" acceptance. Options are an adapter with a larger FIFO
(FT2232H/FT232H, CP2102N), FTDI D2XX with large USB transfers, or a different
transport (hardware serial server / USB/IP). `internal/platform` exposes
`SetTimerResolution` so the bridge can still raise the timer at startup.

**Decision (2026-12-04): accepted as an extreme-case limitation.** Sustained
1.5 M loss on FTDI VCP is treated as a known best-effort behaviour and does not
block M1. The bridge keeps the history ring and `GAP` marking so any loss is
visible to the client/log; M1 (relay link) proceeds.

## serialprobe

```sh
# read 3 s of console output
go run ./cmd/serialprobe --port COM5 --send '\r' --duration 3s

# capture exactly what arrives
go run ./cmd/serialprobe --port COM5 --duration 5s --out recv.bin

# stream a payload into a board-side checksum
go run ./cmd/serialprobe --port COM5 --duration 15s --idle-timeout 2s \
  --pre-send 'stty raw -echo\n' \
  --send 'head -c 1048576 | sha256sum; stty sane\n' \
  --payload payload.bin
```

## Next steps

1. **M0 hardware**: replug / COM renumbering and 60 min soak remain; sustained
   1.5 M loss is accepted (see above).
2. **M2 relay + client**: Python asyncio relay and `RemoteSerialConnection`,
   then end-to-end `bridge ↔ relay ↔ ttypal` on COM5/COM6.
3. **Production**: file logging, single instance, startup shortcut, code
   signing.
