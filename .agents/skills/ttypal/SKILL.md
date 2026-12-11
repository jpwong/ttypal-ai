---
name: ttypal
description: "Operate serial ports through ttypal. Use for UART/serial console access, embedded Linux board debugging, sending commands to a board, reading recent serial output, logging in over a serial console, or attaching to a remote serial port through a relay."
allowed-tools: Bash(ttypal *) Bash(command -v *) Bash(ls *) Bash(lsusb *) Bash(dmesg *) Bash(stat *) Bash(id *) Bash(newgrp *) Bash(tail *) Bash(fuser *) Bash(lsof *)
tags:
  - serial
  - uart
  - embedded
  - debug
  - console
  - remote
---

# ttypal - Serial Console Operations for AI Agents

ttypal is a single Go binary that owns a serial port, keeps a history ring and a
local log, and exposes a JSON control socket so agents and scripts can send
commands and read output.

The same binary also does remote serial: `ttypal relay` (Linux server),
`ttypal bridge` (tester PC), `ttypal attach` (developer machine).

## Runtime installation

This skill is operational guidance only. Loading the skill does not install the
runtime, open a serial device, or start a session.

```bash
# Preferred: GitLab Releases (pin the version you were told to use)
curl -LO https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v<version>/downloads/ttypal_<version>_linux_amd64.tar.gz
tar xzf ttypal_<version>_linux_amd64.tar.gz
sudo install -m 0755 ttypal /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

```bash
# Or with the Go toolchain
GOPRIVATE=gitlab.gz.cvte.cn go install gitlab.gz.cvte.cn/lubo/system/ttypal/cmd/ttypal@latest
```

The desktop bundle (`ttypal-desktop_<version>_<os>_<arch>`) is the default
download on a developer machine: it installs this CLI on PATH and refreshes this
skill on every launch. `ttypal skill status` reports which copy is active.

Verify before touching hardware:

```bash
command -v ttypal
ttypal version          # ttypal <version> (protocol 1)
```

If the command is missing, report that the runtime is not installed. Do not
imply the skill can access the serial console by itself.

## Operating model

- `ttypal client` (default when a terminal is present) owns the serial device,
  keeps `history_bytes` (8 MiB) of history, writes the local log and serves the
  control socket. `ttypal --port ...` is shorthand for `ttypal client`.
- `ttypal attach` does the same, but the byte source is a remote endpoint
  reached through a relay. A relay address is `platform/endpoint`
  (`lab-pc/sv15`). One endpoint is one process and one connection.
- The session is identified by `--session <name>`. The default name is the
  sanitized port (`/dev/ttyUSB0` -> `_dev_ttyUSB0`) or `platform_endpoint`
  (`lab-pc/sv15` -> `lab-pc_sv15`). Prefer an explicit `--session` name.
- `ttypal send|tail|status|ctl|stop -S <session>` talk to that session's control
  socket. They never open the serial device themselves. `ttypal ls` lists every
  live session, foreground or headless.
- One process owns a port. A foreground `ttypal client` on a busy port retries
  the open forever and the session looks empty, so check `ttypal ls` first.
  `--headless` fails fast instead: it exits 1 when the port cannot be opened.
- Session names are unique among live sessions: starting a second client or
  attach with an existing live name is refused (pid and port are reported).
  Use a different `--session`, or `ttypal stop` the old one first.
- A relay endpoint allows exactly one client at a time; a second attach gets
  `busy`. Different endpoints on the same platform are independent.

Session discovery lives in `$XDG_RUNTIME_DIR` on Linux
(`/run/user/<uid>/ttypal-<session>.{sock,session}`), `%TEMP%` on Windows, and
`/tmp` when `XDG_RUNTIME_DIR` is unset. Use `ttypal ls` for live sessions and
`ttypal ls --all` to see stale files. Without the CLI:

```bash
ls -l "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session 2>/dev/null
```

## Linux serial device and permissions

```bash
ttypal ports            # detected ports, with USB metadata in --json
ls -l /dev/ttyUSB* /dev/ttyACM* 2>/dev/null
```

If no node exists, there is nothing to open. Ask the user to check the cable,
power and adapter detection:

```bash
lsusb
dmesg | tail -50
```

Check ownership and the current user's groups (replace the device):

```bash
stat -c '%n owner=%U group=%G mode=%A' /dev/ttyUSB0
id -nG
```

The device group is authoritative. Common values are `uucp` (Arch) and
`dialout` (Debian/Ubuntu):

```bash
sudo usermod -aG dialout "$USER"   # or uucp
```

Group changes need a fresh login session (or `newgrp <group>`).
`sudo chmod 666` is only a temporary diagnostic; it disappears on replug.

## Readiness and session diagnosis

Diagnose from the host downward so a missing runtime, device, permission or
session is not misreported as a board failure.

1. **Runtime**: `command -v ttypal` and `ttypal version`.
2. **Device**: the configured `/dev/ttyUSB*`/`/dev/ttyACM*` node exists.
3. **Permission**: the current user can read and write it (`test -w`).
4. **Session**: list session files (above). If the user named a session, use it
   with `-S`.
5. **Live check**:

   ```bash
   ttypal status -S <session>
   ```

   `status` prints `session=`, `port=`, `baud=`, `rx_seq=`, `share=`, the bridge
   state, the log path and the socket path. `rx_seq=0` on an idle board is
   normal.

- **No session, device and baud known, user agrees**: start one. A session is a
  long-lived process, so in an agent environment prefer reusing an existing
  session; when a new one is really needed, run it in the background (the
  harness's background facility, not a blocking shell call) and record the
  name:

  ```bash
  ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --headless
  ```

  `--headless` detaches (`setsid`) and returns once the port is open, so it is
  safe to call without a harness background facility. Without it, the client
  takes over the terminal as a raw console, which is for humans. End a detached
  session with `ttypal stop -S board`.
- **No session and the port/baud are unknown**: stop and ask the user. There are
  no board profiles; `--port`/`--baud` are explicit.
- **Start fails**: inspect the session log (`ttypal status -S <session>` prints
  its path) and check who owns the port:

  ```bash
  fuser /dev/ttyUSB0
  lsof /dev/ttyUSB0
  ```

  The log directory is `~/.local/state/ttypal/logs` (Linux),
  `%LOCALAPPDATA%\ttypal\logs` (Windows), `~/Library/Logs/ttypal` (macOS).
- **Port disappears while running**: the pump retries the reopen 5 times
  (500 ms → 5 s backoff) and then exits with `ErrReopenExhausted`. Replug within
  that window to resume the same session automatically; otherwise start it again.

## Sending commands

```bash
# Probe: send a CRLF and print the current console text
ttypal ctl -S <session> probe

# Fire and forget (a CRLF is appended; do not add \n yourself)
ttypal send -S <session> "reboot"

# Send and wait for a prompt
ttypal send -S <session> --wait --prompt '# ' --timeout 30s 'uname -a'

# Wait for text, then send (login:/Password: flows)
ttypal send -S <session> --expect 'login: ' 'root'

# Wait for text, send, then wait for a prompt
ttypal send -S <session> --expect 'Password: ' --wait --prompt '# ' 'secret'
```

`--timeout` accepts Go durations (`30s`, `2m`). `data` is limited to 4096
bytes (the appended CRLF is not counted). If a send is too long, the CLI exits
2 before connecting; the API returns `code: too_large` with the actual size and
the limit. Split the payload into several sends instead of one long line. The
JSON control API (one request line / one response line on the session socket)
exposes the same operations:

| cmd | fields | use |
|-----|--------|-----|
| `send` | `data` | write, no wait |
| `send_wait` | `data`, `prompt`, `timeout` | write, wait for prompt |
| `expect_send` | `expect`, `data`, `timeout` | wait for text, then write |
| `expect_send_wait` | `expect`, `data`, `prompt`, `timeout` | wait, write, wait |
| `probe` | `timeout` | send CRLF, return response |
| `status` | - | session/bridge/log/socket |
| `log` | - | log file path |
| `share` | `mode` (`rw`/`ro`) | local share mode |
| `bridge` | `action` (`on`/`off`/`status`), `relay`, `platform_id`, `endpoint_id`, `token`, `ca_file`, `insecure` | publish this session |

`ttypal send --wait` exits non-zero with `code: wait_timeout` on timeout and
still prints the partial output. An oversized command exits non-zero with
`code: too_large` and writes nothing; the message states the size and the
4096-byte limit.

### Prompt matching

Prompt matching is substring based and ignores matches inside the echo of the
command you just sent (`echo __DONE__` with prompt `__DONE__` waits for the real
output).

Good: `--prompt '~ # '`, `--prompt 'root@board:/#'`.
Risky: `--prompt '#'` or `'# '` - broad, can match inside command output.

Prefer a prompt that ends the line. If output may contain the prompt text, use a
unique completion marker instead:

```bash
ttypal send -S <session> --wait --prompt '__DONE__' 'echo start; uname -a; echo __DONE__'
```

## Reading output

```bash
# Last 2 KiB of the session log, then follow
ttypal tail -S <session> --last 2048

# One shot, no follow
ttypal tail -S <session> --last 8192 --follow=false
```

`tail` reads the log file, not the control socket, so it works even while
another `send_wait` is running. The active log path stays stable across
rotation, so `tail` keeps following.

Log lines carry a timestamp by default (`[2006-01-02 15:04:05.000] `). Start the
session with `--log-timestamps=false` when byte-exact output is required. Log
rotation is controlled by `--log-rotate-mb` and `--log-keep`.

Markers written into the stream (and therefore into the log) include:

- `[ttypal] gap: lost N bytes` - local ring overflow or a slow reader
- `[ttypal] remote gap: lost N bytes (seq a-b)` - relay or bridge gap
- `[ttypal] remote error: <code>: <message>` - relay/bridge rejection
- `[ttypal] remote serial error` / `ok` - serial status changed

Do not claim byte-exact capture when gaps appear; report the loss.

## Login workflow

Always probe before sending credentials:

```bash
ttypal ctl -S <session> probe
ttypal tail -S <session> --last 500 --follow=false
```

Interpret the output:

- shell prompt (`#`, `$`, `~ #`, `root@...`): already logged in;
- `login:`: send the username only;
- `Password:`: send the password only;
- empty: board off, disconnected, or quiet.

Never send credentials blindly. Sending `root` at a shell prompt executes it as
a command. For fragile flows, send one step at a time and verify with `tail`.

## Remote serial (attach / bridge / relay)

Topology: `bridge` (tester PC, outbound) -> `relay` (server) <- `attach`
(developer machine).

```bash
# On the relay host: run the relay and mint an invite for a credential
ttypal relay --config /etc/ttypal/relay.toml
ttypal relay invite --config /etc/ttypal/relay.toml --credential lab-pc

# On the tester/developer machine: import once
ttypal pair 'ttypal://pair/...'

# Inspect the imported profiles and the relay catalog
ttypal connections --json
ttypal endpoints --connection lab-pc --json

# Publish one endpoint (one process per serial port)
# The platform comes from the invite, so the profile name is enough.
ttypal bridge lab-pc --endpoint sv15

# Attach from another machine
ttypal attach lab-pc/sv15 --mode rw -S board
```

Permissions live in the relay's credential sources: `auth.tokens_file`
(`tokens.toml`) and/or `auth.credentials_dir` (one file per credential). A
credential may publish (`bridge`), consume (`attach`), or both. Invites carry no
permissions and no endpoint list. Endpoint names are chosen by the bridge and
need not be pre-registered on the relay. A consume scope may use
`platform = "*"` to match every platform on the relay; publish scopes must name
a concrete platform.

Add or revoke a credential without dropping live sessions:

```bash
ttypal relay credential add --config /etc/ttypal/relay.toml \
  --name alice --consume 'lab-pc/*@ro'
ttypal relay credential revoke --config /etc/ttypal/relay.toml --name alice
ttypal relay reload --config /etc/ttypal/relay.toml   # or: systemctl reload
```

A reload applies to new handshakes only; an established bridge/attach keeps
running. A malformed file keeps the previous table and the relay stays up. Run
these commands as the relay user so it can read the files.

Attach errors are explicit: `auth`, `not_allowed` (no consume scope), `offline`
(no bridge for that endpoint), `busy` (someone else is attached), `read_only`
(token or `--mode ro`), `duplicate` (another bridge owns that endpoint).
`--mode ro` refuses TX locally with `remote: read-only`, and a revoked write
lease downgrades the session to read-only with a visible marker.

TLS is mandatory; pin a private CA with `--ca` or an inline `--ca-pem` (attach),
`relay.ca_file` / `relay.ca_pem` (bridge), or let `ttypal pair` store the CA from
the invite. `--insecure` is for local testing only.

## Raw console (human-driven sessions)

In a terminal, `ttypal client` / `ttypal attach` hand the terminal to the
device: RX bytes go to stdout unchanged, every key goes to the device, and
`Ctrl-]` leaves the console. Full-screen programs (`vi`, `top`) and colours work
because nothing is parsed or re-flowed.

The device keeps its own console size. If a full-screen program draws outside
the window, set the board's tty once: `stty rows 30 cols 100`.

For bridge/share toggles use `ttypal ctl -S <session> ...`; there is no in-console
toolbar.

## Browser console (human-driven sessions)

`--web 127.0.0.1:7681` (or `--web 0` for a free port) adds a **read-only**
xterm.js page to the same process. Use it when a human wants to watch a session
from a browser; keep using `send` for anything that needs to type. The startup
line prints the URL including its token, a headless session prints the same URL
as `web=`, and `ttypal attach ... --web ...` serves a remote endpoint.

Rules:

- Treat the URL as a secret: whoever holds the token can read the console, and a
  serial console is often a root shell. Do not paste it into a shared channel.
- A bare port binds loopback. Only write out `0.0.0.0:<port>` when the user
  explicitly wants another machine to reach it.
- A `[ttypal] gap: lost N bytes` line in the page means the ring or the tab fell
  behind. Re-read with `ttypal tail` before trusting the missing section.

When several sessions have consoles, `ttypal web --listen 127.0.0.1:7680` serves
a directory that links to each one. Its token is a master key over every console
it lists, and its rows are rebuilt from `ttypal ls` data on each page load.

## Error handling

- `ttypal send --wait` / `expect_send_wait`: exit 1 on timeout, partial output on
  stdout, `code: wait_timeout` in the JSON response.
- `write_error: remote: offline` means the attach session is not connected right
  now; `remote: read-only` means the attachment may not write.
- `api: connect ... no such file or directory` means the session name is wrong
  or the session exited. Re-list session files; do not guess.
- `api: connect ... connection refused` on Windows means the session died but
  the metadata is stale.
- Do not hide partial output from failures; it is often the only debug signal.

## Known limitations

- Sustained 1.5 Mbaud on FTDI VCP can lose bytes on Windows. Lower baud rates or
  a larger-FIFO adapter help. Loss is reported as a gap marker, not silently
  dropped.
- One client per relay endpoint; no multi-consumer fan-out.
- No endpoint multiplexing: one bridge process and one relay connection per
  endpoint.
- macOS has no USB metadata (the upstream enumerator lacks a darwin build), so
  `--port auto` does not work there; pass the device explicitly.
- Windows binaries are unsigned; SmartScreen may warn.

## Practical rules

- One serial command at a time per session; do not run parallel
  `send --wait` calls.
- Prefer the most specific stable prompt, or a unique marker.
- After unexpected output, `ttypal tail -S <session> --last 2000 --follow=false`
  before sending anything else.
- Stop after repeated login failures; ask the user to check credentials, baud,
  and board state.
- Never assume the serial console is trusted: it may be a root shell.

Human-oriented manual: `docs/manual.md`.
