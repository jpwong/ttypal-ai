# ttypal manual

`ttypal` is one binary with a small set of subcommands:

```text
ttypal client [flags]   local serial session (raw console, headless, log, bridge)
ttypal attach [flags]   remote device through a relay
ttypal bridge [flags]   expose a local serial port through a relay
ttypal relay [flags]    run the relay (Linux)
ttypal launch [flags]   launcher form that hands the window to the raw console
ttypal send [flags] CMD send a command to a running session
ttypal tail [flags]     follow a running session's log
ttypal status [flags]   show session and bridge status
ttypal ls [flags]       list every live session (foreground and headless)
ttypal stop [flags]     stop a running session
ttypal ctl [flags] ...  control bridge/share on a running session
ttypal version          print the version
```

`ttypal --port ...` is shorthand for `ttypal client --port ...`.

## Install

```bash
# GitHub Releases
version=0.10.0
curl -LO "https://github.com/jpwong/ttypal-ai/releases/download/v${version}/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal ttypal-launcher /usr/local/bin/

# Go toolchain
go install github.com/jpwong/ttypal-ai/cmd/ttypal@latest

# Checkout
make build && sudo make install
```

Archives are available for `linux/amd64`, `linux/arm64`, `darwin/amd64`,
`darwin/arm64` and `windows/amd64`. Debian/RPM packages install the binary, the
example configs and a disabled relay unit.

## Sessions

A session is one process that owns a byte source. The name defaults to the
sanitized port or device id:

| Source | Default session |
|---|---|
| `/dev/ttyUSB0` | `_dev_ttyUSB0` |
| `COM5` | `COM5` |
| `tester-01/sv15` | `tester-01_sv15` |

Choose a name explicitly with `--session`. One process owns a port; a second
foreground client on the same port retries the open in the background, so check
`ttypal ls` first. If the port disappears at runtime (for example a USB adapter
is unplugged), the session retries with exponential backoff and exits after 5
consecutive failed reopen attempts; replug within that window and it reopens
automatically. `--headless` fails fast at startup instead of retrying.

Session names are the discovery key, so they must be unique among live sessions.
Starting another client or attach with a name that already answers is refused
with the existing PID and port; pass a different `--session`. A discovery file
left behind by a crashed process does not block the name.

Discovery files live in `$XDG_RUNTIME_DIR` (or `/tmp` on POSIX) and `%TEMP%` on
Windows:

```bash
ls -l "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session
```

## Client

```bash
# Raw console (default in a terminal): stdin -> serial, Ctrl-] quits
ttypal client --port /dev/ttyUSB0 --baud 115200

# Detached background session; returns after the port is open
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --headless

# Auto-select by USB id
ttypal client --port auto --vid 0403 --pid 6010
```

Useful flags:

| Flag | Meaning |
|---|---|
| `--port` | device or `auto` |
| `--baud` | baud rate (default 1500000) |
| `--vid`, `--pid`, `--serial` | USB filters for auto selection |
| `--session`, `-S` | session name |
| `--last-n` | replay this many history bytes on start |
| `--raw` | force the raw console even when the terminal check fails |
| `--headless` | detach and keep the session running in the background |
| `--duration` | exit after a duration (also applies to the headless child) |
| `--no-api` | disable the control socket |
| `--share` | `rw` or `ro` for remote sharing |
| `--bridge*` | publish this session to a relay |

### Raw console

When stdin and stdout are terminals, `ttypal client` becomes a transparent
console: RX bytes are written to stdout unchanged and stdin bytes go to the
serial port. Nothing is parsed, stripped or re-flowed, so colours, cursor
addressing and full-screen programs (`vi`, `top`, `htop`, `dialog`) work.

| Input | Action |
|---|---|
| any key | sent to the device |
| `Ctrl-]` | leave the console (this byte is consumed, not sent) |

The terminal is put into raw mode while the console runs, so line editing is
done by the device's shell, not locally. Window size is not negotiated with the
device: a full-screen program uses the size that the board's console reports.
If it differs from your terminal, set it once on the board:

```bash
stty rows 30 cols 100
```

Without a terminal (pipes), the session only prints RX bytes; use `ttypal send`,
`ttypal ctl` and the control API to interact.

### Headless sessions

`--headless` re-executes the binary in a new session (`setsid` on POSIX,
`DETACHED_PROCESS` on Windows), redirects stdin/stdout to the null device and
waits until the port is open and the control API answers before returning:

```text
session=board pid=4242 port=/dev/ttyUSB0 socket=... log=... daemon_log=...
```

The process survives closing the terminal. The parent fails with a clear message
when the port is busy or missing at startup instead of leaving a retry loop
behind. Diagnostics from the child go to `headless-<session>.log` in the log
directory.

### Listing and stopping sessions

```bash
ttypal ls            # live sessions only
ttypal ls --all      # include stale discovery files
ttypal ls --prune    # delete stale files
ttypal ls --json     # machine-readable
ttypal stop -S board
```

`ls` probes each session's control endpoint, so a session is `live` only when its
API answers. It lists foreground raw consoles and detached headless sessions the
same way. `stop` sends SIGTERM (`TerminateProcess` on Windows) and waits for the
session to disappear; `--timeout` controls that wait.

## Logging

Each session writes `<log-dir>/client-<session>.log`.

```bash
ttypal client --port /dev/ttyUSB0 \
  --log-dir ~/.local/state/ttypal/logs \
  --log-rotate-mb 10 \
  --log-keep 5 \
  --log-time-format '15:04:05.000'
```

| Flag | Default | Meaning |
|---|---|---|
| `--log-dir` | platform log dir | log directory |
| `--log-timestamps` | true | prefix each line with a timestamp |
| `--log-time-format` | `2006-01-02 15:04:05.000` | Go time layout |
| `--log-rotate-mb` | 10 | rotate at this size (0=never) |
| `--log-keep` | 5 | rotated files kept (0=all) |

The active file keeps a stable path; rotation archives it as
`client-<session>-<timestamp>.log` and starts a new active file.
`ttypal tail` follows the active file across rotation.

With `--log-timestamps=false` the log is the raw device byte stream. Logs are
created with mode `0600` and may contain passwords typed at a root shell.

Default log directories:

| OS | Directory |
|---|---|
| Linux | `$XDG_STATE_HOME/ttypal/logs` or `~/.local/state/ttypal/logs` |
| macOS | `~/Library/Logs/ttypal` |
| Windows | `%LOCALAPPDATA%\ttypal\logs` |

## Control API

One JSON request line, one JSON response line. The endpoint and token are in the
session discovery file. CLI commands take `-S <session>` or `-b <profile>`:

```bash
ttypal status -S _dev_ttyUSB0
ttypal send   -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'
ttypal send   -S _dev_ttyUSB0 --expect 'login:' 'root'
ttypal tail   -S _dev_ttyUSB0 --last 4096
ttypal ctl    -S _dev_ttyUSB0 bridge on --relay tls://relay:7443 \
  --device tester-01/sv15 --token "$TTYPAL_BRIDGE_TOKEN"
ttypal ctl    -S _dev_ttyUSB0 share ro
```

### Requests

```json
{"cmd":"send","data":"uname -a"}
{"cmd":"send_wait","data":"uname -a","prompt":"# ","timeout":10}
{"cmd":"expect_send","data":"root","expect":"login:","timeout":10}
{"cmd":"expect_send_wait","data":"uname -a","expect":"login:","prompt":"# "}
{"cmd":"probe","timeout":2}
{"cmd":"status"}
{"cmd":"bridge","action":"on","relay":"tls://relay:7443","device_id":"tester-01/sv15","token":"..."}
{"cmd":"share","mode":"ro"}
{"cmd":"log"}
```

`send` appends CRLF. `send_wait` and `expect_send_wait` start collecting after
the request, so a prompt from an earlier console state does not complete the
command. ANSI sequences and log timestamps are stripped before matching.

### Responses

```json
{"status":"ok","output":"..."}
{"status":"error","code":"wait_timeout","message":"...","output":"..."}
```

Stable codes: `bad_request`, `unknown_command`, `unauthorized`, `write_error`,
`wait_timeout`, `bridge_error`, `internal_error`. Branch on `code`, not on
`message`.

### Security

- The POSIX socket is `chmod 0600` right after `listen`.
- The discovery file is created with `O_EXCL` and mode `0600`; a planted
  symlink is removed, never followed.
- Session files that are not regular files, are owned by another user, or point
  outside the runtime directory / off loopback are rejected.
- The Windows loopback TCP endpoint requires the per-session token.
- If a session log can contain secrets, restrict the log directory.

## Bridge

The bridge opens a local port and connects **outbound** to a relay, so the
tester PC needs no inbound port.

```bash
cp ttypal-bridge.toml.example ttypal-bridge.toml
# fill relay.url, token and device_id

export TTYPAL_BRIDGE_TOKEN=...   # preferred over a plaintext token
ttypal bridge --config ttypal-bridge.toml --port COM5 --baud 1500000
```

Lookup order: `--config`, then `ttypal-bridge.toml` next to the executable, then
`%PROGRAMDATA%\ttypal\bridge.toml` on Windows.

`--diagnose` prints the resolved config path, serial settings, ports and
auto-selection without connecting, and exits non-zero when the configuration is
unusable.

The bridge can also be started from a running client:

```bash
ttypal client --port COM5 --bridge \
  --bridge-relay tls://relay:7443 \
  --bridge-device tester-01/sv15 \
  --bridge-token "$TTYPAL_BRIDGE_TOKEN"
```

## Attach

```bash
ttypal attach --relay tls://relay.example:7443 \
  --device tester-01/sv15 --token "$TTYPAL_REMOTE_TOKEN" --mode rw

ttypal attach ... --raw        # force the raw console, Ctrl-] quits
ttypal attach ... --headless   # detached background attachment
ttypal attach ... --last-n 1048576
```

`--token` falls back to `$TTYPAL_REMOTE_TOKEN`. In a terminal the attachment
uses the same raw console as a local session, and the local control API works
exactly as for a local port:

```bash
ttypal send -S tester-01_sv15 --wait --prompt '# ' 'uname -a'
ttypal tail -S tester-01_sv15
```

`attach` replays history (`from_seq` / `last_n`) and then follows live data.
Reconnects resume with `from_seq` and a `boot_id` check. `--mode ro` refuses TX
locally and at the relay; a revoked write lease downgrades the session to
read-only with a visible marker. Gap, serial-status and relay-error markers are
written to the session log and the raw console.

## Relay (Linux)

```bash
ttypal relay --config /etc/ttypal/relay.toml --diagnose
ttypal relay --config /etc/ttypal/relay.toml
```

TLS is mandatory. Tokens are plaintext in `tokens.toml` and must be `0600`; the
relay warns at startup when the file is group/other readable.

The relay enforces per-device tokens, `rw`/`ro` ACLs, one client per device, a
write lease with expiry, replay orchestration, control-frame priority, queue
limits, heartbeat deadlines and audit logging. See
[remote-serial-design.md](remote-serial-design.md) and
`relay.toml.example` / `tokens.toml.example`.

For local tests, generate a development CA:

```bash
go run ./cmd/certgen --out ./certs --host 127.0.0.1
```

`certgen` also writes `ca.key` (0600), so a server certificate can be re-issued
without invalidating the CA pinned by bridges and clients.

## Launcher

The launcher is a separate binary, `ttypal-launcher`, so the `ttypal` CLI never
links a UI toolkit. `ttypal launch` simply hands over to it:

```bash
ttypal launch          # or run ttypal-launcher directly
```

It opens a mouse-driven configuration screen. The left column selects a page,
the right side shows the fields for that page, the panel below lists live
sessions, and the bottom always shows the command that will be run, followed by
the status line and the action buttons.

| Page | What it configures |
|---|---|
| 启动方式 | 前台直通 / 后台会话, duration, control API |
| 本地串口 | port, manual port, baud, VID/PID/serial auto-selection |
| 远程连接 | attach relay, device, token, CA, rw/ro |
| 会话与日志 | session name, profile, log dir, rotation, retention, timestamps, replay |
| Bridge 发布 | publish the port to a relay: relay, device, token, CA, share rw/ro |

Every page has a **说明** panel that explains the modes in plain language, so a
new user can tell the difference between a foreground raw console and a
headless background session before starting anything.

Path fields accept the quoted form that Explorer's "Copy as path" produces;
the surrounding quotes are removed before the command is built. The launcher
also checks that the CA file is readable before it closes its window, so a
missing certificate is reported in the status line instead of the console
flashing a one-line error.

### Keys and mouse

| Input | Action |
|---|---|
| `↑` / `↓` | choose a configuration page |
| `Enter` | enter the page's form (or activate a field/button) |
| `Esc` | return from the form to the page list |
| `Tab` / `Shift-Tab` | move between fields inside a form |
| `F5` | start with the current settings |
| `F6` | focus the running-session list |
| `F7` | copy the command preview |
| `F9` | stop the selected session (asks for confirmation) |
| `F10` | quit without starting |
| mouse | click pages, fields, dropdowns, buttons and session rows |

The session list is refreshed every two seconds. It shows every live session,
foreground or headless, with name, port, baud, PID, start time and state. Select
a row and press `F9` (or click 停止选中) to stop it.

### Current command

The panel titled 当前命令 (above the status line) always shows the shell command
assembled from the current form, one `export` line per token plus the
`ttypal client` / `ttypal attach` invocation. It refreshes after a page switch,
when leaving a form and every two seconds, so it tracks edits without a separate
page.

`F7` copies the complete command (including the `export` lines) through
`wl-copy`, `xclip`, `xsel`, `pbcopy` or `clip`, falling back to the OSC 52
terminal clipboard. Long commands wrap; click the panel and scroll if the
visible rows are not enough, and F7 always copies the full text. Tokens are
included, so a pasted command is immediately reusable but will land in the
shell history.

### Starting

`启动 (F5)` uses the 启动方式 dropdown: `前台直通` starts the raw console,
`后台会话` starts a detached `--headless` session and returns. `后台启动`
forces the second mode regardless of the dropdown.

On POSIX the launcher replaces itself with `ttypal client` / `ttypal attach`, so
`Ctrl-]` returns to the shell exactly as if the client had been started by hand.
On Windows it waits for the client and returns its exit code. Settings and
tokens persist in `%APPDATA%\ttypal\launcher.json` (`~/.config/ttypal` on
POSIX), mode `0600`; prefer `TTYPAL_BRIDGE_TOKEN` / `TTYPAL_REMOTE_TOKEN` when
the token must not sit on disk.

If `ttypal-launcher` is not installed next to `ttypal`, `ttypal launch` reports
it and suggests running `ttypal-launcher` directly.

## serialprobe

A hardware diagnostic tool for RX/TX verification:

```bash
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

## Troubleshooting

### `ttypal send` cannot find a session

- List discovery files: `ls "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session`.
- Pass `-S <session>` explicitly.
- Check that the client is still running: `ttypal status -S <session>`.

### No output after connecting

- Check the baud rate.
- Check that no other process owns the port (`lsof`, `fuser`).
- Check `dmesg` for a disconnect.

### Bridge shows `offline` or `not_found`

- `offline`: the bridge is not connected to the relay (check `bridge on`).
- `not_found`: the device id is not in the relay token file (typo).
- `busy`: another client holds the device lease.

### Binary output corrupts the terminal

The raw console is transparent: arbitrary bytes reach the terminal and can
change its state. Use `--headless` plus `ttypal tail` for scripted capture, and `reset` to
recover a terminal that a device left in a strange mode.

### A full-screen program draws outside the window

The device's console keeps its own size. Set it once on the board so it matches
your terminal:

```bash
stty rows 30 cols 100
```
