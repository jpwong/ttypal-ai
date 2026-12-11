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
└── ttypal-launcher/   standalone launcher UI (tview)

internal/
├── api/               local JSON control API, session discovery, client
├── app/               subcommand wiring, raw console, control CLI, publisher
├── bridge/            bridge runtime: replay, live stream, TX, STATUS
├── config/            bridge/relay TOML config and validation
├── launcher/          persisted launcher settings and client argv builder
├── launchui/          tview launcher: config pages, help, session list
├── sessions/          session discovery, liveness probing and stop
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
├── version/           link-time version string
└── web/               browser console and session directory (HTTP + WebSocket, embedded xterm.js)
```

`desktop/` is a separate Go module (Wails v3) that execs the core binary; it is
not part of the packages above and has its own tests and build targets.

## Session model

A **session** is one process that owns a byte source. It has:

- a name (default: sanitized port or `platform/endpoint`),
- a history ring of the last `history_bytes` (8 MiB by default),
- a fan-out to subscribers (raw console, follow mode, API, bridge publisher),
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
- writes are serialized, so the raw console, follow mode and API never interleave
  partial lines.

Rotation renames the active file and immediately creates a new one at the same
path. `ttypal tail` detects the inode change and follows the new file, so the
active path stays stable for the status API.

`--log-timestamps=false` disables prefixes and writes the raw byte stream.
`--log-rotate-mb 0` disables rotation.

Diagnostics use `log/slog` and go to stderr.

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

The four write commands cap `data` at `MaxSendBytes` (4096 bytes); the CRLF
appended by the API is not counted. An oversized request is rejected with
`too_large` before anything is written or any expect/prompt wait starts.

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

- **relay** (`internal/relay`) is a TLS server. It authenticates bridge and
  attach connections with credential publish/consume scopes, enforces a single
  writer lease per endpoint, orchestrates replay, and forwards
  DATA/GAP/STATUS/TX frames. Credentials come from `tokens.toml` and/or
  `credentials.d`; a SIGHUP swaps the table atomically without dropping
  sessions.
- **bridge** (`internal/bridge`) exposes one local serial endpoint and connects
  outbound to a relay. It keeps the local ring, so an outage does not lose
  history.
- `internal/connections` stores relay/credential profiles and pairing invites.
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
sessions before starting another one. Reopen attempts are bounded: after 5
consecutive failures (500 ms to 5 s backoff) the pump returns
`ErrReopenExhausted` and the process exits instead of retrying forever.

`ttypal client` opens the port before writing session metadata. If the open
fails (busy, permissions, invalid configuration), no discovery file is written
and a running instance keeps its own metadata.

## Raw console

`internal/app/console.go` owns the interactive path. When stdin and stdout are
terminals (and `--headless` is not set), the client puts the local terminal into
raw mode, writes every RX byte to stdout unchanged and forwards stdin bytes to
the device. `Ctrl-]` (0x1d) is consumed locally and ends the session.

Nothing in this path parses or rewrites the stream, so colours, cursor
addressing and full-screen programs work. The device keeps its own console size;
`stty rows/cols` on the board is how it is matched to the local window.

Without a terminal, the same session prints RX bytes in follow mode, and
interaction goes through `send`, `ctl` and the control API.

The launcher is a separate binary. `internal/launchui` renders the form with
tview/tcell, builds the client's argv in `internal/launcher`, and then replaces
itself with the client (`syscall.Exec` on POSIX, a waited child on Windows).
The pairing page imports `ttypal://pair/...` invites through
`internal/connections`; the remote and bridge pages select one of those profiles
instead of asking for a relay URL, token and CA file. The remote page also
queries `LIST_REQ` through `internal/remote` and offers online, idle endpoints in
dropdowns.
`ttypal` itself links no UI toolkit, so its startup never pays for terminal
setup.

A tview form must keep at least one enabled item: `Form.Focus` recurses through
an all-disabled form until the goroutine stack overflows, which kills the
process before tcell can restore the terminal. Inactive pages therefore stay
editable and only their title says that they do not apply to the current mode;
only the bridge detail fields are disabled, and their checkbox always stays
enabled. SIGTERM/SIGHUP/SIGINT are turned into a clean `Application.Stop` so
kills from outside still restore the screen.

## Browser console

`internal/web` serves an xterm.js page from the process that owns the port. It keeps no serial state of its own: `web.Source` is the slice of the
client backend the gateway needs (`Stats`, `PortName`, `SubscribeFrom`,
`Unsubscribe`, `ShareMode`, `BridgeStatus`), so the gateway is just another
subscriber beside the raw console, `tail` and the bridge publisher.

Routes:

| Route | Purpose |
|---|---|
| `GET /`, `/app.js`, `/vendor/*` | embedded page and the vendored xterm.js bundle |
| `GET /api/status` | the same counters as the control API |
| `GET /ws?from_seq=N` | upgrade, subscribe from N, follow live data |

Each binary WebSocket frame is an 8-byte big-endian sequence number followed by
at most 32 KiB of RX bytes. The browser derives the next `from_seq` from the
last frame it rendered, so a reload resumes exactly; a jump in the sequence is
the only gap signal required, and it renders the same `[ttypal] gap` marker the
console log writes. `hello`, `state` and `end` are JSON text frames.

Authentication is one random token per gateway. A directly opened page accepts
it in the query once, keeps it in an HttpOnly cookie named after the bound port
and drops it from the address bar, so two sessions on one host do not overwrite
each other's cookie. A page that arrives in a cross-site iframe keeps the token
on its URL and repeats it on its assets and WebSocket, because browsers withhold
that cookie from a third-party frame. A request whose `Host` header is
not the listener and a browser socket whose `Origin` is not the page are both
rejected, which is what keeps a hostile page from reaching a console through
DNS rebinding or a same-origin `fetch`.

Typing is opt-in: `--web-write` sets `Options.Write`, and the gateway then hands
one connection at a time a keyboard lease. Without it, keyboard frames are
refused with `read_only` instead of being dropped, so a stale page cannot believe
it typed into a board. The lease is per WebSocket connection, released on
disconnect and handed to the oldest waiter, which makes a reload transparent.
The terminal size is never changed automatically; `match size` sends an explicit
`stty rows/cols`.

The page is a single HTML file plus `app.js`, both embedded with `embed.FS`.
xterm.js 5.5.0 and `addon-fit` 0.10.0 are vendored under
`internal/web/assets/vendor/` (MIT, licence alongside), so the build has no
Node.js or bundler step and the page works offline.

`ttypal web` starts `web.Directory`, a second listener that lists live sessions
and links to each console's own origin. It holds no serial state and proxies no
traffic: `DirectoryOptions.List` is supplied by `internal/app`, which reads the
same discovery records as `ttypal ls` and probes each console's `/api/status` for
its `read_only` flag. Both listeners share `gate` for the token, the per-port
cookie, the `Host` allow-list and the `Origin` check.

## Desktop shell

`desktop/` is a separate Go module pinned to Wails v3.1.0. It imports nothing
from the core: `Core` execs the bundled `ttypal` binary for `version --json`,
`ls --json`, `ports --json`, `defaults --json`, `connections --json`,
`endpoints --json`, `pair --json`, `client --headless --web 0`,
`attach --headless --web 0`, `web-url` and `stop`, and validates
the capability list before enabling actions. The shell is a single Wails
asset-server window with a tab strip. A launcher tab embeds the setup form; a
session tab embeds the session's browser console in an iframe, so the console
page keeps its own origin and WebSocket. Because the iframe is cross-site to
the shell, browsers withhold the console's SameSite=Strict cookie; the token
therefore stays on the iframe URL and is repeated on the page's assets and
WebSocket. `--open` selects a session tab through the page URL.

Session ownership is tracked in `Manager` (which sessions this window started),
and the quit dialog only stops those. Closing a session tab only drops that
view; closing the main window quits the shell. Both `make -C desktop build` and
`make -C desktop dev` use Wails' purego GTK3 backend (`-tags purego,gtk3`,
`CGO_ENABLED=0`): no cgo and no GTK development headers at build time, and the
release build cross-compiles to arm64. At runtime the shell needs GTK 3 and
WebKit2GTK 4.1 (`libgtk-3.so.0`, `libwebkit2gtk-4.1.so.0`), which every
distribution from Ubuntu 20.04 / Debian 11 / RHEL 9 onwards ships. On Windows the
same module builds with plain `go build` and the default WebView2 backend: no
tags, cgo or GTK. Release bundles embed the core and launcher
(`-tags embedcore`) and extract them into the per-user data directory on first
launch; only development builds keep `ttypal.exe` next to the shell.

## Headless sessions

`internal/app/headless.go` re-executes the binary with
`TTYPAL_HEADLESS_CHILD=1`, detaches it (`setsid` on POSIX,
`DETACHED_PROCESS` on Windows) and redirects stdin/stdout to the null device.
The child writes its PID, port, socket and log path to a status file once the
port is open, so the parent can fail fast on a busy port and return only after
the session is usable. Diagnostics go to `headless-<session>.log`.

`internal/app/list.go` probes every discovery file's control endpoint, so
`ttypal ls` shows only sessions that answer; `--all` includes stale files and
`--prune` removes them. `internal/app/stop.go` signals the PID from the session
file and waits for the endpoint and metadata to disappear.

## Test board

- RK3562 EVB2 (Rockchip), Buildroot, aarch64
- Serial: `/dev/ttyUSB1`, 1500000 baud
- Board IP: 2.0.0.30 (TFTP server running)
- Main apps: inOne (audio DSP), ctrl_server, ptp4l
