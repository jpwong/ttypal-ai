---
name: ttypal
description: "Operate serial ports through ttypal (Go version). Use for UART/serial console access, embedded Linux board debugging, sending commands to a board, reading recent serial output, logging in over a serial console, or attaching to a remote serial port through a relay."
allowed-tools: Bash(ttypal *) Bash(command -v *) Bash(ls *) Bash(lsusb *) Bash(dmesg *) Bash(stat *) Bash(id *) Bash(newgrp *) Bash(tail *) Bash(fuser *) Bash(lsof *)
tags:
  - serial
  - uart
  - embedded
  - debug
  - console
  - remote
---

# ttypal - Serial Console Operations for AI Agents (Go version)

ttypal is a single Go binary that owns a serial port, keeps a history ring and a
local log, and exposes a JSON control socket so agents and scripts can send
commands and read output. The Python distribution (`ttypal-ai` on PyPI) is
frozen; the Go binary is the current implementation and is distributed through
GitHub Releases.

The same binary also does remote serial: `ttypal relay` (Linux server),
`ttypal bridge` (tester PC), `ttypal attach` (developer machine).

## Runtime installation

This skill is operational guidance only. Loading the skill does not install the
runtime, open a serial device, or start a session.

```bash
# Preferred: GitHub Releases (pin the version you were told to use)
curl -LO https://github.com/jpwong/ttypal-ai/releases/download/v<version>/ttypal_<version>_linux_amd64.tar.gz
tar xzf ttypal_<version>_linux_amd64.tar.gz
sudo install -m 0755 ttypal /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

`go install github.com/jpwong/ttypal-ai/go/cmd/ttypal@latest` only works once a
`go/vX.Y.Z` tag exists; plain `vX.Y.Z` tags are the frozen Python release.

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
- `ttypal attach` does the same, but the byte source is a remote device reached
  through a relay.
- The session is identified by `--session <name>`. The default name is the
  sanitized port (`/dev/ttyUSB0` -> `_dev_ttyUSB0`) or the device id with `/`
  replaced by `_` (`tester-01/sv15` -> `tester-01_sv15`). Prefer an explicit
  `--session` name.
- `ttypal send|tail|status|ctl -S <session>` talk to that session's control
  socket. They never open the serial device themselves.
- One process owns a port. Starting a second `ttypal client` on the same
  `/dev/ttyUSB*` does not fail fast: it retries the open forever and the session
  looks empty. Check for an existing session first.
- A relay device allows exactly one client at a time; a second attach gets
  `busy`.

Session discovery lives in `$XDG_RUNTIME_DIR` on Linux
(`/run/user/<uid>/ttypal-<session>.{sock,session}`), `%TEMP%` on Windows, and
`/tmp` when `XDG_RUNTIME_DIR` is unset. List it with:

```bash
ls -l "${XDG_RUNTIME_DIR:-/tmp}"/ttypal-*.session 2>/dev/null
```

## Linux serial device and permissions

```bash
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
  ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --no-tui --follow=false
  ```

  Without `--no-tui` it opens the full-screen TUI, which is for humans.
- **No session and the port/baud are unknown**: stop and ask the user. There are
  no board profiles in the Go version; `--port`/`--baud` are explicit.
- **Start fails**: inspect the session log (`ttypal status -S <session>` prints
  its path) and check who owns the port:

  ```bash
  fuser /dev/ttyUSB0
  lsof /dev/ttyUSB0
  ```

  The log directory is `~/.local/state/ttypal/logs` (Linux),
  `%LOCALAPPDATA%\ttypal\logs` (Windows), `~/Library/Logs/ttypal` (macOS).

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

`--timeout` accepts Go durations (`30s`, `2m`). The JSON control API (one
request line / one response line on the session socket) exposes the same
operations:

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
| `bridge` | `action` (`on`/`off`/`status`), `relay`, `device_id`, `token`, `ca_file`, `insecure` | publish this session |

`ttypal send --wait` exits non-zero with `code: wait_timeout` on timeout and
still prints the partial output.

### Prompt matching

Prompt matching is substring based and, since 0.10, it ignores matches inside the
echo of the command you just sent (`echo __DONE__` with prompt `__DONE__` waits
for the real output).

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
another `send_wait` is running. Markers written into the stream (and therefore
into the log) include:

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
# On the relay host
ttypal relay --config /etc/ttypal/relay.toml

# Publish a local port (or add --bridge to `ttypal client`)
ttypal bridge --config ttypal-bridge.toml

# Attach from another machine (token via env is preferred)
TTYPAL_REMOTE_TOKEN=... ttypal attach --relay tls://relay:7443 \
  --device tester-01/sv15 --mode rw -S board
```

Attach errors are explicit: `auth`, `not_found` (typo or unknown device),
`offline` (bridge down), `busy` (someone else is attached), `read_only` (token or
`--mode ro`). `--mode ro` refuses TX locally with `remote: read-only`, and a
revoked write lease downgrades the session to read-only with a visible marker.

TLS is mandatory; pin a private CA with `--ca` (attach) or `relay.ca_file`
(bridge). `--insecure` is for local testing only.

## TUI (human-driven sessions)

Keys: `Ctrl-G` toggle log/edit focus, `Alt-B`/`F2` bridge on/off,
`Alt-S`/`F3` share rw/ro, `Alt-Q`/`F10`/`Ctrl-]` quit, `PgUp`/`PgDn` scroll,
`End` back to live. In log focus every key goes to the device (Tab completion,
arrows, Ctrl-C); in edit focus `Enter` sends the line and `Backspace`/history are
local. The mouse toolbar is clickable.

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

- Sustained 1.5 Mbaud on FTDI VCP can lose bytes on Windows (documented in
  `go/README.md`). Lower baud rates or a larger-FIFO adapter help. Loss is
  reported as a gap marker, not silently dropped.
- No ZMODEM/`xfer` in the Go version. Use TFTP/SCP or the Python frozen release
  if file transfer over serial is required.
- One client per relay device; no multi-consumer fan-out.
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

Human-oriented manual: `docs/go-manual.md`.
