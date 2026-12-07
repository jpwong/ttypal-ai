# ttypal manual

`ttypal` is one binary with a small set of subcommands:

```text
ttypal client [flags]   local serial session (TUI, raw, follow, log, bridge)
ttypal attach [flags]   remote device through a relay
ttypal bridge [flags]   expose a local serial port through a relay
ttypal relay [flags]    run the relay (Linux)
ttypal launch [flags]   launcher form that becomes the client TUI
ttypal send [flags] CMD send a command to a running session
ttypal tail [flags]     follow a running session's log
ttypal status [flags]   show session and bridge status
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
sudo install -m 0755 ttypal /usr/local/bin/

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
client on the same port retries the open in the background, so check for an
existing session first.

Discovery files live in `$XDG_RUNTIME_DIR` (or `/tmp` on POSIX) and `%TEMP%` on
Windows:

```bash
ls -l "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session
```

## Client

```bash
# TUI (default in a terminal)
ttypal client --port /dev/ttyUSB0 --baud 115200

# Raw console: stdin -> serial, Ctrl-] quits
ttypal client --port /dev/ttyUSB0 --raw

# Script-friendly follow mode
ttypal client --port /dev/ttyUSB0 --no-tui --follow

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
| `--raw` | raw console mode |
| `--tui`, `--no-tui` | force or disable the TUI |
| `--follow` | print RX bytes to stdout (default true) |
| `--duration` | exit after a duration |
| `--no-api` | disable the control socket |
| `--share` | `rw` or `ro` for remote sharing |
| `--bridge*` | publish this session to a relay |

### TUI keys

| Input | Action |
|---|---|
| mouse | click log/input to focus, click toolbar, wheel scrolls |
| `Ctrl-G` | toggle log/edit focus |
| `Alt-B` / `F2` | toggle the bridge |
| `Alt-S` / `F3` | toggle share `rw`/`ro` |
| `Alt-Q` / `F10` / `Ctrl-]` | quit |
| `PgUp` / `PgDn` | scroll; `End` returns to live |
| log focus | all other keys (`Tab`, arrows, `Ctrl-C`, ...) go to the device |
| edit focus | `Enter` sends; `Backspace`/history are local |

The toolbar is `[Bridge ...] [Share ...] [Focus log|edit] [Clear] [Quit]`.
Diagnostics never appear on screen; they go to
`client-<session>.debug.log`.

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

ttypal attach ... --raw        # stdin -> remote TX, Ctrl-] quits
ttypal attach ... --no-tui     # script-friendly follow mode
ttypal attach ... --last-n 1048576
```

`--token` falls back to `$TTYPAL_REMOTE_TOKEN`. A terminal opens the same TUI as
a local session, and the local control API works exactly as for a local port:

```bash
ttypal send -S tester-01_sv15 --wait --prompt '# ' 'uname -a'
ttypal tail -S tester-01_sv15
```

`attach` replays history (`from_seq` / `last_n`) and then follows live data.
Reconnects resume with `from_seq` and a `boot_id` check. `--mode ro` refuses TX
locally and at the relay; a revoked write lease downgrades the session to
read-only with a visible marker. Gap, serial-status and relay-error markers are
written to the session log and TUI.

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

`ttypal launch` opens the settings form and then switches the same window to the
client TUI:

```bash
ttypal launch
```

It shows port (with VID/PID), baud, session name and optional bridge settings.
Settings persist in `%APPDATA%\ttypal\launcher.json`; the file is written with
mode `0600`, which Windows ignores, so the stored device token is only as
protected as the user profile. Prefer `TTYPAL_BRIDGE_TOKEN` for the bridge.

Keys: arrow keys or `Tab` move, `←/→` change selects, typing edits,
`Space`/`Enter` toggles or activates, `Ctrl-C` quits. Mouse clicks focus fields
and press buttons.

`cmd/ttypal-launcher` is the standalone entry point for a desktop shortcut.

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

### TUI screen is corrupted by binary output

Use `--raw` only when you trust the stream; arbitrary binary output can still
change terminal state. Prefer `--no-tui --follow` for scripted capture.
