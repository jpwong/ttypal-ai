# ttypal architecture

`ttypal` is a single Go binary. Every subcommand shares the same serial,
session, log and control-API building blocks; the remote path adds a bridge,
relay and attach source on top.

## Package layout

```text
cmd/
├── ttypal/            unified CLI (client, attach, bridge, relay, launch,
│                      send, tail, status, ctl, version)
├── certgen/           development CA/certificate generator
├── serialprobe/       hardware RX/TX diagnostic tool
└── ttypal-launcher/   standalone launcher window

internal/
├── api/               local JSON control API, session discovery, client
├── app/               subcommand wiring, TUI, control CLI, publisher
├── bridge/            bridge runtime: replay, live stream, TX, STATUS
├── config/            bridge/relay TOML config and validation
├── launcher/          settings form and persisted launcher settings
├── link/              TLS dialer, HELLO, heartbeat, reconnect
├── logging/           timestamped, size-rotated console log
├── platform/          timer resolution helpers
├── protocol/          frame encoding and protocol constants
├── pump/              serial read loop, reopen backoff, TX
├── relay/             relay server: tokens/ACL, lease, forwarding
├── remote/            remote device as a local session source
├── ringbuf/           bounded RX history ring with sequence numbers
├── serial/            port discovery, auto selection, open/config
├── session/           local session hub: fan-out, replay, log, gap markers
└── version/           link-time version string
```

## Session model

A **session** is one process that owns a byte source. It has:

- a name (default: sanitized port or device id),
- a history ring of the last `history_bytes` (8 MiB by default),
- a fan-out to subscribers (TUI, follow mode, API, bridge publisher),
- a console log,
- a discovery file with the control endpoint.

The byte source is either a local serial port (`internal/pump`) or a remote
device (`internal/remote`). Consumers do not know the difference.

`internal/session` assigns every RX byte a monotonically increasing sequence
number. If a subscriber falls behind, the session reports the number of lost
bytes and continues from the oldest buffered byte, so a gap is always visible.

## Logging

`internal/logging` writes the session console log:

- active file: `<dir>/<prefix>-<session>.log`,
- one timestamp prefix per line (Go layout, default
  `2006-01-02 15:04:05.000`),
- rotation at `RotateBytes`, archives
  `<prefix>-<session>-<timestamp>.log`,
- `MaxFiles` archives retained; older ones are removed,
- mode `0600`; the directory is created with `0700`,
- an unterminated line from a previous process is separated before appending,
- writes are serialized, so the TUI, follow mode and API never interleave
  partial lines.

Rotation renames the active file and immediately creates a new one at the same
path. `ttypal tail` detects the inode change and follows the new file, so the
active path stays stable for the status API.

`--log-timestamps=false` disables prefixes and writes the raw byte stream.
`--log-rotate-mb 0` disables rotation.

Diagnostics use `log/slog` and go to stderr, or to
`client-<session>.debug.log` while the TUI owns the screen.

## Control API

Requests are one JSON object per line; responses are one JSON object per line.
The POSIX socket is `ttypal-<session>.sock` under `$XDG_RUNTIME_DIR` (or
`/tmp`). It is `chmod 0600` right after `listen`, and the discovery file is
created with `O_EXCL` and mode `0600`.

Windows uses a loopback TCP listener because older releases lack AF_UNIX. A
random per-session token is stored in the discovery file and required on every
request. `api.LookupInfo` rejects session files that are not regular files, are
owned by another user, or point outside the runtime directory / off loopback.

Request commands:

| Command | Purpose |
|---|---|
| `send` | write bytes to the device |
| `send_wait` | write, then wait for a prompt |
| `expect_send` | wait for text, then write |
| `expect_send_wait` | wait, write, wait for a prompt |
| `probe` | send Enter and return the response |
| `status` | session, port, baud, RX sequence, share mode, bridge state |
| `bridge on\|off\|status` | control the relay publisher |
| `share rw\|ro` | choose the share mode |
| `log` | return the active log path |

`send_wait` and `expect_send_wait` take a sequence mark before writing and only
accept a prompt that appears after it, including a prompt in the echoed command
line only when it ends its line. This prevents a prompt from the previous
console state from completing a command that has not run yet.

## Prompt matching

`waitFor` collects RX events from a subscriber until the needle appears. It
strips ANSI CSI/OSC sequences and the timestamp prefixes written by
`internal/logging` before matching, so `~ # ` and `[root@board] # ` both work.

When a command echo is present, the prompt must occur after the echo. When no
echo is available (for example after a password), a prompt match is accepted
only when the prompt ends a line. Output that starts or ends with a short
prompt such as `#` can still truncate early; use a full prompt or a unique
completion marker.

## Remote serial

- **relay** (`internal/relay`) is a TLS server. It authenticates bridges and
  clients with per-device tokens, enforces ACLs and a single writer lease,
  orchestrates replay, and forwards DATA/GAP/STATUS/TX frames.
- **bridge** (`internal/bridge`) exposes one local serial port and connects
  outbound to a relay. It keeps the local ring, so an outage does not lose
  history.
- **attach** (`internal/remote`) is a session source: it replays history,
  follows live data, resumes with `from_seq` and `boot_id`, and can be
  read-only.
- `internal/link` owns TLS dialing, HELLO, heartbeats and reconnect backoff.
- `internal/protocol` defines the 6-byte frame header and payload layout.

The full protocol and failure model are in
[remote-serial-design.md](remote-serial-design.md).

## Serial port ownership

One process owns a port. There is no global lock file: the OS serial driver
rejects a second open on the same device. A second `ttypal client` on the same
port retries the open in the background, so check `ttypal status` / existing
sessions before starting another one.

`ttypal client` opens the port before writing session metadata. If the open
fails (busy, permissions, invalid configuration), no discovery file is written
and a running instance keeps its own metadata.

## TUI

The TUI is a Bubble Tea model (`internal/app/tui.go`). The log area is the
default focus, so keystrokes go straight to the device (shell completion,
arrows, `Ctrl-C`). `Ctrl-G` switches to the local edit line. Mouse clicks focus
the log or the input line, and the toolbar toggles bridge/share/focus/clear/quit.

The TUI never draws diagnostics; they go to `client-<session>.debug.log`. The
control API stays available while the TUI runs.

## Test board

- RK3562 EVB2 (Rockchip), Buildroot, aarch64
- Serial: `/dev/ttyUSB1`, 1500000 baud
- Board IP: 2.0.0.30 (TFTP server running)
- Main apps: inOne (audio DSP), ctrl_server, ptp4l
