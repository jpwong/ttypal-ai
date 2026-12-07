# ttypal Go components

Unified Go binary for remote serial: `ttypal bridge` exposes a local serial
port, `ttypal client` attaches to a remote device, `ttypal relay` runs the
relay (Linux only). The bridge opens the port and connects **outbound** to a
relay, so the tester PC needs no inbound ports.

Design: [`docs/remote-serial-design.md`](../docs/remote-serial-design.md).
User manual (Chinese): [`docs/go-manual.md`](../docs/go-manual.md).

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
| Session hub: fan-out, replay, log, gap (`internal/session`) | implemented + unit tests |
| Client: local serial, follow, raw console, log (`ttypal client`) | implemented (hardware verified) |
| Runtime bridge toggle + local JSON API (`internal/api`) | implemented + tests |
| Full-screen TUI (`internal/app/tui.go`) | implemented |
| Click-to-run launcher (`cmd/ttypal-launcher`) | implemented |
| Remote attach over TLS (`ttypal attach`) | implemented: session/TUI/API |
| CLI control: `send`/`tail`/`status`/`ctl` | implemented (hardware verified) |
| Unified binary `ttypal bridge|client|relay` (`cmd/ttypal`) | all three wired |
| Go relay: TLS, token/ACL, lease, replay, forwarding (`internal/relay`) | implemented + end-to-end unit tests (Linux support) |
| Full-screen TUI (`internal/app/tui.go`) | implemented (`Alt-B`/`Alt-S`/`Ctrl-G`, mouse toolbar) |
| Python client | frozen (legacy) |

## Install

Prebuilt binaries are published on GitHub Releases for `windows/amd64`,
`linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`. Each archive
contains `ttypal`, `README.md`, the example configs and `LICENSE`.

```sh
# Linux / macOS client or relay host
version=0.10.0
curl -LO "https://github.com/jpwong/ttypal-ai/releases/download/v${version}/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing   # from the same release
```

```powershell
# Tester PC (Windows): unzip, then
copy ttypal-bridge.toml.example ttypal-bridge.toml   # fill relay.url / token / device_id
.\ttypal.exe bridge --config ttypal-bridge.toml
```

The Debian/RPM packages install `ttypal` to `/usr/bin`, the example configs to
`/etc/ttypal/` and a `ttypal-relay.service` (installed but **not** enabled: it
needs `/etc/ttypal/relay.toml` and `tokens.toml` first).

`go install github.com/jpwong/ttypal-ai/go/cmd/ttypal@latest` works too, but the
module lives in `go/`, so it needs a `go/vX.Y.Z` tag; the plain `vX.Y.Z` tags are
the Python release and are not resolvable by `go install`.

Windows binaries are not Authenticode-signed yet, so SmartScreen may warn on the
tester PC; sign them (or allowlist the hash) before wide rollout.

## Build and test

```sh
cd go
go test ./...
go vet ./...
go build -o dist/ttypal.exe ./cmd/ttypal
go build -o dist/ttypal-bridge.exe ./cmd/ttypal-bridge   # legacy alias
```

`make test-go` from the repository root runs `go vet ./...` and `go test ./...`
(and `make test` includes it), so the pre-commit gate covers the Go code too.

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
copy ttypal-bridge.toml.example ttypal-bridge.toml   # fill relay.url / token / device_id
$env:TTYPAL_BRIDGE_TOKEN = "..."                      # preferred over a plaintext token
.\dist\ttypal.exe bridge --config ttypal-bridge.toml --port COM5 --baud 1500000
```

Lookup order: `--config`, then `ttypal-bridge.toml` next to the exe, then
`%PROGRAMDATA%\ttypal\bridge.toml`. `--diagnose` prints the resolved config path,
serial settings, ports and auto-selection without connecting, and exits non-zero
when the configuration is unusable. Unknown config keys and reserved values are
reported as warnings.

## Client

```powershell
# TUI (default in a terminal): log view, status bar, input line
ttypal --port COM5 --baud 1500000

# plain raw console: stdin -> serial, Ctrl-] quits
ttypal --port COM5 --baud 1500000 --raw

# script-friendly follow mode
ttypal --port COM5 --baud 1500000 --no-tui --follow
```

The bottom edit line is always available. Keystrokes go to whichever area has
focus:

- **log focus** (default): keys go straight to the device, so `Tab` completion,
  arrows and `Ctrl-A/E` are handled by the board's shell; the echo appears in
  the log.
- **edit focus**: the bottom line is a local editor; `Enter` sends the line,
  `Backspace` and history work locally.

Click the log area or the bottom line to move focus (or press `Ctrl-G`). The
mouse toolbar is clickable, so Fn/F-keys are not required:

| Input | Action |
|---|---|
| mouse | click log/input to focus; click toolbar buttons; wheel scrolls the log |
| `Ctrl-G` | toggle log/edit focus |
| `Alt-B` / `F2` | toggle the bridge |
| `Alt-S` / `F3` | toggle share `rw`/`ro` |
| `Alt-Q` / `F10` / `Ctrl-]` | quit |
| `PgUp` / `PgDn` | scroll; `End` returns to live |
| log focus | all other keys (`Tab`, arrows, `Ctrl-C`, ...) go to the device |
| edit focus | `Enter` sends; `Backspace`/history are local |

The toolbar is `[Bridge ...] [Share ...] [Focus log|edit] [Clear] [Quit]`.

The TUI never writes logs to the screen; diagnostics go to
`client-*.debug.log` next to the raw log. The local API stays available while
the TUI runs, so AI/scripts can use `ttypal send`/`tail`/`ctl` concurrently.

Logs default to `%LOCALAPPDATA%\ttypal\logs` on Windows,
`~/Library/Logs/ttypal` on macOS and `~/.local/state/ttypal/logs` on Linux.
`--last-n` replays history to the local view; gaps are printed as
`[ttypal] gap: lost N bytes`.

## Launcher

`ttypal-launcher.exe` is a terminal application meant to be opened in a native
terminal window (Windows Terminal on Windows):

```sh
go build -o dist/ttypal-launcher.exe ./cmd/ttypal-launcher
```

A desktop shortcut can run:

```powershell
wt.exe -w 0 new-tab -- "D:\work\ttypal\go\dist\ttypal-launcher.exe"
```

It shows a settings form (port with VID/PID, baud, session name, optional bridge
relay/device/token/CA/share). Activate "启动 TUI"; the same window switches to the
client TUI — no browser and no second terminal.

Keys: `↑/↓` or `Tab` move, `←/→` change selects, typing edits, `Space`/`Enter`
toggles or activates, `Ctrl-C` quits. Mouse clicks focus fields and press
buttons. Settings persist in `%APPDATA%\ttypal\launcher.json`; the file is
written with mode 0600, which POSIX honours but Windows ignores (it inherits the
`%APPDATA%` ACL), so the device token stored there is only as protected as the
user profile. Use `TTYPAL_BRIDGE_TOKEN` with `ttypal bridge` when that matters.

`ttypal launch` runs the same form from any terminal (Windows/Linux/macOS).

## Local control API

Every client session exposes a JSON-over-socket API (Unix socket on POSIX,
loopback TCP on Windows). The socket endpoint and log path are written to
`ttypal-<session>.session` in the platform temp/runtime directory.

Security model:

- the UNIX socket is `chmod 0600` right after `listen`, and the session file is
  always recreated with `O_EXCL` + mode 0600 (a planted symlink is removed, never
  followed);
- session files that are not regular files, are owned by another user, or point
  outside the runtime directory / off loopback are rejected by `Lookup`;
- the loopback TCP endpoint requires the per-session token stored in the session
  file; `ttypal send|tail|status|ctl` send it automatically. Set
  `TTYPAL_API_NO_AUTH=1` only for the frozen Python client on Windows, which
  cannot send the token.

```sh
ttypal status -S COM5
ttypal send   -S COM5 --wait --prompt '# ' 'uname -a'
ttypal ctl    -S COM5 bridge on --relay tls://relay:7443 \
  --device tester-01/sv15 --token "$TTYPAL_BRIDGE_TOKEN"
ttypal ctl    -S COM5 share ro
ttypal tail   -S COM5 --last 4096
```

Commands: `send`, `send_wait`, `expect_send`, `expect_send_wait`, `probe`,
`status`, `bridge on|off|status`, `share rw|ro`, `log`.

Flags may appear after the `ctl` subcommand. `bridge on` can configure the
relay at runtime (or reuse settings given at startup); `share ro` keeps sharing
read-only even when the remote token allows writes. Bridge traffic is served
from the same session ring, so local viewing is never interrupted.

**Python status:** the legacy Python `ttypal` package is frozen. It still
speaks the same JSON protocol on POSIX, but all new work (client, API, TUI,
transfers) happens in Go.

## Remote attach

```sh
ttypal attach --relay tls://relay.example:7443 \
  --device tester-01/sv15 --token "$TTYPAL_REMOTE_TOKEN" --mode rw

ttypal attach ... --raw        # stdin -> remote TX, Ctrl-] quits
ttypal attach ... --no-tui     # script-friendly follow mode
ttypal attach ... --last-n 1048576
```

`--token` falls back to `$TTYPAL_REMOTE_TOKEN` so the token stays out of the
process table and shell history.

A terminal opens the same TUI as a local session. Attach creates a local
session hub, so the control API, `send`, `tail` and the TUI all work exactly as
for a local port. The session name defaults to the device id with `/` replaced
by `_` (e.g. `tester-01_sv15`):

```sh
ttypal send -S tester-01_sv15 --wait --prompt '# ' 'uname -a'
ttypal tail -S tester-01_sv15
```

`attach` replays history first (`from_seq`/`last_n`), then follows live data;
reconnects resume with `from_seq` and a `boot_id` check. `--mode ro` attaches
read-only: TX is refused locally (and by the relay), and a revoked write lease
downgrades the session to read-only with a visible marker. Gap, serial-status and
relay-error markers are written into the session log and TUI. `F2` shows
`bridge N/C` for an attach session: re-sharing a remote attachment as a bridge
device is refused, so a read-only attachment cannot become a writable device.

For local testing, generate a dev CA and server certificate:

```sh
go run ./cmd/certgen --out ./certs --host 127.0.0.1
```

`certgen` also writes `ca.key` (0600) so a server certificate can be re-issued
without invalidating the `ca_file` pinned on bridges and clients. `go/.gitignore`
keeps `certs/`, `*.pem`, `*.key`, `bridge.toml`, `relay.toml` and `tokens.toml`
out of commits.

### End-to-end TLS check (2026-12-04)

`ttypal relay` (self-signed CA from `cmd/certgen`) on 127.0.0.1, `ttypal
client --port COM5` with the bridge configured, then:

| Step | Result |
|---|---|
| `ttypal ctl -S COM5 bridge on` | relay logged `bridge connected` |
| `ttypal attach ... --token alice --mode rw` + `uname -a` | board output received |
| attach with no input | replayed `uname -a` history |
| `--token bob --mode ro` + TX | relay error `read_only: client is read-only` |
| `ttypal ctl bridge off` then attach | `offline: bridge is offline` |
| `ttypal ctl bridge on` then attach | history + live data again |

## Relay (Linux)

```sh
ttypal relay --config /etc/ttypal/relay.toml --diagnose
ttypal relay --config /etc/ttypal/relay.toml
```

`relay.toml.example` and `tokens.toml.example` describe the format. TLS is
mandatory; use a CA-signed certificate (or pin a self-signed CA in the bridge
with `relay.ca_file`). Tokens are plaintext for the MVP and must be `0600`; the
relay warns at startup when the file is group/other readable.

Relay behaviour implemented so far:

- bridge HELLO with per-device token, duplicate device rejection;
- client ATTACH with token/ACL (`rw`/`ro`), single client per device, `busy`;
  a client ACL without an explicit `mode` is read-only, and a device entry may
  list `clients = [...]` as an extra allowlist;
- unknown device ids are reported as `not_found` (not `offline`), so a typo
  fails fast instead of retrying forever;
- replay orchestration (`REPLAY_REQ` then `STREAM_START`), live DATA/GAP/STATUS
  forwarding, TX and TX_ACK, bridge `ERROR` frames forwarded to the client;
- control frames use a separate never-dropped queue; DATA drops the oldest
  frames inside `limits.client_queue_bytes` and reports a GAP;
- heartbeat/liveness deadlines, write lease with expiry (`lease_expired`),
  `STREAM_STOP` on detach (ordered before the next client's `STREAM_START`);
- `limits.max_connections`, `limits.max_frame`, `limits.max_clients_per_device`
  are enforced (`max_clients_per_device` must be 1: fan-out is not implemented);
- metadata-only audit events when `log.audit = true`, plus `log.file`;
- `LIST_REQ`/`LIST_RESP` filtered by the client ACL and the device allowlist.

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

1. **Production bridge**: file logging with rotation (`[log] dir` is parsed but
   not used yet), single instance, startup shortcut, code signing, release matrix.
2. **Multi-consumer fan-out**: `max_clients_per_device > 1` needs targeted replay
   or a small relay-side buffer.
3. **Remote ZMODEM**: needs a dedicated pause/resume design.
