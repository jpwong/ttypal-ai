# ttypal manual

`ttypal` is one binary with a small set of subcommands:

```text
ttypal client [flags]   local serial session (raw console, headless, log, bridge)
ttypal attach [flags]   remote endpoint through a relay
ttypal bridge [flags]   expose a local serial port through a relay
ttypal pair [flags]     import a ttypal://pair/... invite
ttypal relay [flags]    run the relay (Linux); relay invite mints a pairing URL
ttypal relay credential  add/list/revoke credentials without a restart
ttypal relay reload      re-read credentials (SIGHUP) without dropping sessions
ttypal launch [flags]   launcher form that hands the window to the raw console
ttypal send [flags] CMD send a command to a running session
ttypal tail [flags]     follow a running session's log
ttypal status [flags]   show session and bridge status
ttypal ls [flags]       list every live session (foreground and headless)
ttypal ports [flags]    list detected serial ports
ttypal defaults [flags] print runtime defaults (log directory)
ttypal connections      list relay connection profiles
ttypal endpoints        list relay platforms/endpoints for a profile
ttypal stop [flags]     stop a running session
ttypal ctl [flags] ...  control bridge/share on a running session
ttypal web [flags]      serve a directory of running sessions' consoles
ttypal web-url [flags]  print a running session's browser console URL
ttypal version          print the version
```

`ttypal --port ...` is shorthand for `ttypal client --port ...`.

## Install

```bash
# GitLab Releases
version=0.10.0
curl -LO "https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v${version}/downloads/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal ttypal-launcher /usr/local/bin/

# Go toolchain
GOPRIVATE=gitlab.gz.cvte.cn go install gitlab.gz.cvte.cn/lubo/system/ttypal/cmd/ttypal@latest

# Checkout
make build && sudo make install
```

Archives are available for `linux/amd64`, `linux/arm64`, `darwin/amd64`,
`darwin/arm64`, `windows/amd64` and `windows/arm64`. Debian/RPM packages install
the binary, the example configs and a disabled relay unit.

The desktop bundle (`ttypal-desktop_<version>_<os>_<arch>.tar.gz|zip`) is the
default download for developer machines. It embeds the core, the terminal
launcher and the AI skill and installs them on first launch:

1. `ttypal` and `ttypal-launcher` go to `~/.local/share/ttypal/bin`
   (`%LOCALAPPDATA%\ttypal\bin` on Windows, `~/Library/Application Support/ttypal/bin`
   on macOS) whenever the embedded copy differs from the installed one;
2. they are linked into the first writable directory on `PATH`, preferring
   `~/.local/bin`; Windows appends the managed directory to the user `PATH`
   instead of using symlinks;
3. `ttypal skill install` refreshes the AI skill (see [AI skill](#ai-skill));
4. the launcher form is saved to `~/.config/ttypal/desktop.json`
   (`%APPDATA%\ttypal\desktop.json` on Windows) and restored into every new tab.

Installs are idempotent and hash-checked, so a second launch rewrites nothing.
A file that is running cannot be replaced on Windows; it is kept and retried
later. An older manual copy in the PATH directory is moved aside as
`ttypal.bak` (logged, not shown as a warning). Problems that need action, such
as no writable PATH directory or a failed skill install, appear in the launcher
banner once per launch, on the first launcher page; new tabs start clean and a
successful launch shows nothing.

## AI skill

`ttypal skill` installs the agent skill that ships inside the binary:

```bash
ttypal skill status                 # path, version, manager, up to date?
ttypal skill install                # write it and link the harnesses
ttypal skill install --json         # same, for scripts
ttypal skill uninstall              # remove what this tool created
```

The canonical copy is `~/.agents/skills/ttypal/SKILL.md`
(`%USERPROFILE%\.agents\skills\ttypal\SKILL.md` on Windows). Harness
directories (`~/.codex/skills`, `~/.claude/skills`,
`~/.config/opencode/skills`, `~/.gemini/skills`, `~/.cursor/skills`) are linked
only when their parent already exists: installing the skill never creates a
config tree for a tool that is not installed. On Windows the skill is copied
when a symlink is not permitted.

The copy that ships with the binary wins over the team skills registry: an
existing `SKILL.md` is replaced and the `fileHashes` entry in
`.cskills-meta.json` is refreshed, so `cskills sync` does not report a local
edit. The previous file is kept as `SKILL.md.bak` and restored by
`ttypal skill uninstall`. `--force` removes an edited file as well.

`ttypal skill` ships with the core, so CLI-only installs get it too. The
desktop shell calls the same command on every launch.

## Sessions

A session is one process that owns a byte source. The name defaults to the
sanitized port or `platform/endpoint`:

| Source | Default session |
|---|---|
| `/dev/ttyUSB0` | `_dev_ttyUSB0` |
| `COM5` | `COM5` |
| `lab-pc/sv15` | `lab-pc_sv15` |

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
| `--web` | serve the browser console (`127.0.0.1:7681`, `0` = free port); read-only without `--web-write` |
| `--web-token` | fixed console token (default: random per run) |
| `--web-ready-fd` | write the console URL and token as one JSON line to this descriptor |
| `--web-write` | allow typing from the browser console (default: read-only) |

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

### Browser console

`--web` adds an HTTP listener to the same process that owns the serial port and
serves an xterm.js page:

```bash
ttypal client --port /dev/ttyUSB0 --baud 115200 --web 127.0.0.1:7681
# web console ready url=http://127.0.0.1:7681/?token=4f2c... read_only=true
```

The gateway is a session subscriber, not a wrapper around the control API:

- RX bytes come from the session hub, so the page sees the same byte stream and
  the same sequence numbers as the raw console.
- A first visit replays the ring (8 MiB by default) and then follows live data.
- A reload reconnects with `from_seq` set to the last byte the page rendered, so
  nothing is duplicated and nothing is silently skipped.
- Bytes that fell out of the ring, or that a slow tab missed, are rendered as
  `[ttypal] gap: lost N bytes`, matching the console log marker.

Address and token:

| Invocation | Listener |
|---|---|
| `--web 7681` | `127.0.0.1:7681` |
| `--web :7681` | `127.0.0.1:7681` (never all interfaces by accident) |
| `--web 0` | `127.0.0.1`, OS-assigned port |
| `--web 0.0.0.0:7681` | all interfaces, with a warning in the log |

The token is printed once in the startup line. On a direct page load it is
accepted as `?token=...`, stored in an HttpOnly, SameSite=Strict cookie and then
removed from the address bar. A console embedded in a cross-site iframe, such
as a desktop shell's session tab, keeps the token on the iframe URL instead: it
is repeated on the page's assets and WebSocket, because browsers do not send a
SameSite=Strict cookie from a third-party frame. The gateway rejects requests
whose `Host` is not the listener and browser sockets whose `Origin` is not its
own page, so a hostile page cannot reach a console through DNS rebinding or a
plain cross-origin `fetch`.

`--headless` reports the URL in its startup output:

```text
session=board pid=4242 port=/dev/ttyUSB0 socket=... log=... daemon_log=...
web=http://127.0.0.1:7681/?token=4f2c...
```

`--web-ready-fd 3` writes one JSON line (`{"url":...,"token":...}`) to an
inherited descriptor, which is how a desktop shell learns the port when it
passed `--web 0`; the descriptor must be 3 or higher. `ttypal attach --web ...`
serves a remote endpoint the same way.

While the session runs, its address is recorded in the discovery file, so
`ttypal web-url -S <session>` prints it later without restarting anything:

```bash
$ ttypal web-url -S board
http://127.0.0.1:7681/?token=4f2c...
```

Schemas: [Machine-readable interfaces](#machine-readable-interfaces).

### Typing

`--web-write` gives the page a keyboard. It is off by default: the console is
often a root shell, so a stray click must not be able to type into it. The
desktop shell checks **Allow typing from the browser console** by default, so
sessions it starts are writable unless you uncheck it; the option needs a core
with the `web-write` capability.

```bash
ttypal client --port /dev/ttyUSB0 --baud 1500000 --web 127.0.0.1:7681 --web-write
```

One browser tab holds the keyboard lease at a time. The others show
`OTHER TAB TYPING` and a `take keyboard` button, and lose input the moment the
lease moves. Clicking `take keyboard` moves the lease to the current tab;
closing or reloading the holder's tab hands it to the oldest waiting tab
automatically, so a refresh does not leave you read-only. The lease only
arbitrates browsers: `ttypal send` and the raw console still write directly.

When the session ends, the page turns red, shows `SESSION ENDED`, and hides the
lease chip and the `take keyboard` button. A stopped session never accepts
input; a visible takeover button on a dead page would do nothing.

Without `--web-write` the server refuses keyboard frames with `read_only`; hiding
the button is not what protects the device.

Terminal size is not negotiated on every resize, because the device keeps its own
console size and changing it under a running full-screen program breaks it. While
the tab holds the lease, `match size` sends `stty rows R cols C` as an explicit
action.

### Session directory

When several sessions run consoles, `ttypal web` serves a directory instead of
hunting for each port and token:

```bash
ttypal web --listen 127.0.0.1:7680
# web directory ready url=http://127.0.0.1:7680/?token=...
```

The list comes from the same discovery records as `ttypal ls` and only shows
live sessions. Each "open console" link points at that session's own port and
carries its token, so the directory proxies nothing: the page, the WebSocket and
the serial bytes still belong to the process that owns the device.

- A console is labelled `WRITE` or `READ-ONLY` from its `/api/status`, and
  `unreachable` when it does not answer in time.
- A session started without `--web` is listed with `start it with --web`.
- The directory token is a master key: whoever can load the page can open every
  console it links to. Treat it like the per-session tokens.
- `--listen` defaults to `127.0.0.1:7680`; a bare port binds loopback and
  `0.0.0.0:7680` is the explicit all-interface choice. `--token` fixes the secret
  instead of generating one per run.
- The list is rebuilt on every page load; the `refresh` link reloads it. It is
  not a live-updating dashboard.

The page itself uses the same token, cookie, Host and Origin checks as a console,
with its own cookie name (cookies are scoped per host, so the port is part of the
name). A directory on 7680 and consoles on 7681+ therefore coexist in one
browser.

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
session discovery file. CLI commands take `-S <session>` (or omit it when exactly one session is live):

```bash
ttypal status -S _dev_ttyUSB0
ttypal send   -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'
ttypal send   -S _dev_ttyUSB0 --expect 'login:' 'root'
ttypal tail   -S _dev_ttyUSB0 --last 4096
ttypal ctl    -S _dev_ttyUSB0 bridge on --relay tls://relay:7443 \
  --platform lab-pc --endpoint sv15 --token "$TTYPAL_BRIDGE_TOKEN"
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
{"cmd":"bridge","action":"on","relay":"tls://relay:7443","platform_id":"lab-pc","endpoint_id":"sv15","token":"..."}
{"cmd":"share","mode":"ro"}
{"cmd":"log"}
```

`send` appends CRLF. The four write commands (`send`, `send_wait`,
`expect_send`, `expect_send_wait`) accept at most 4096 bytes of `data`; the
appended CRLF is not counted. A larger request is rejected with
`{"code":"too_large", ...}` before anything is written or any wait starts; the
message reports the actual size and the limit. Split long payloads into several
sends. The CLI applies the same check before it contacts the session.
`send_wait` and `expect_send_wait` start collecting after
the request, so a prompt from an earlier console state does not complete the
command. ANSI sequences and log timestamps are stripped before matching.

### Responses

```json
{"status":"ok","output":"..."}
{"status":"error","code":"wait_timeout","message":"...","output":"..."}
```

Stable codes: `bad_request`, `unknown_command`, `unauthorized`, `write_error`,
`too_large`, `wait_timeout`, `bridge_error`, `internal_error`. Branch on `code`,
not on `message`.

### Security

- The POSIX socket is `chmod 0600` right after `listen`.
- The discovery file is created with `O_EXCL` and mode `0600`; a planted
  symlink is removed, never followed.
- Session files that are not regular files, are owned by another user, or point
  outside the runtime directory / off loopback are rejected.
- The Windows loopback TCP endpoint requires the per-session token.
- If a session log can contain secrets, restrict the log directory.

## Machine-readable interfaces

Shells, agents and scripts should use these instead of parsing human output or
startup logs.

> **Pre-1.0 policy.** ttypal is still `0.x`. Interfaces, JSON fields, capability
> names and the remote wire protocol may change without notice; there is no
> backward-compatibility promise yet. The compatibility policy starts with the
> first `1.x` release.
>
> `protocol` is a hard wire-format version: a bridge, relay and attach built
> from different protocol versions refuse to talk rather than adapt. That is
> mismatch detection, not a compatibility guarantee. Within one release the
> shell and core are built from the same tag.

### `ttypal version --json`

```json
{
  "version": "0.10.0",
  "protocol": 1,
  "go": "go1.22.12",
  "capabilities": ["ls-json", "ports-json", "defaults-json", "connections-json",
                   "endpoints-json", "pair-json", "web", "web-ready-fd",
                   "web-url", "web-write", "web-dir", "skill-install"]
}
```

`capabilities` names the interfaces this build provides; check for the one you
need before using it. An older binary simply omits it.

| Capability | Interface |
|---|---|
| `ls-json` | `ttypal ls --json` |
| `ports-json` | `ttypal ports --json` |
| `defaults-json` | `ttypal defaults --json` |
| `connections-json` | `ttypal connections --json` |
| `endpoints-json` | `ttypal endpoints --json` |
| `pair-json` | `ttypal pair --json` |
| `web` | `ttypal client` / `ttypal attach` `--web` |
| `web-ready-fd` | `--web-ready-fd N` |
| `web-url` | `ttypal web-url` |
| `web-write` | `--web-write` (keyboard input plus the single-writer lease) |
| `web-dir` | `ttypal web` (session directory) |
| `skill-install` | `ttypal skill status\|install\|uninstall --json` |

### `ttypal ls --json`

An array of session objects with `session`, `port`, `baud`, `pid`, `started`,
`socket`, `log`, `share`, `web`, `rx_seq` and `live`. `web` is the console root
without its token, so the output stays safe to log; use `web-url` for an address
that opens.

### `ttypal ports --json`

An array of serial ports detected by the OS, for launchers and GUI shells:

```json
[
  {"port": "/dev/ttyUSB3", "usb": true, "vid": "1a86", "pid": "7523",
   "serial_number": "58D6K12345", "product": "USB2.0-Serial"}
]
```

`port` is the value accepted by `--port`. The USB metadata is informational and
empty when the platform has no enumerator (macOS); `usb` is then false. Without
`--json`, one device name is printed per line. An empty list is `[]`, not an
error.

### `ttypal defaults --json`

The runtime defaults used when the matching flag is empty:

```json
{"log_dir": "/home/dev/.local/state/ttypal/logs"}
```

The path is platform-specific (`%LOCALAPPDATA%\ttypal\logs` on Windows,
`~/Library/Logs/ttypal` on macOS, `$XDG_STATE_HOME/ttypal/logs` or
`~/.local/state/ttypal/logs` on Linux). Without `--json`, the path is printed on
one line for shells that want to open it directly.

### `ttypal connections --json`

The relay profiles imported by `pair`, for GUI dropdowns. Tokens and token
files are never printed:

```json
{
  "default": "lab",
  "path": "/home/dev/.config/ttypal/connections.toml",
  "connections": [
    {"name": "lab", "relay": "lab-pc", "relay_url": "tls://relay.example:7443"}
  ]
}
```

Without `--json`, one profile name is printed per line. A missing file is an
empty `connections` array, not an error.

### `ttypal endpoints --json`

Asks the selected profile's relay which platforms and endpoints it may use
(`LIST_REQ` with the profile token):

```json
{
  "connection": "lab",
  "publish": [{"platform": "lab-pc", "endpoints": ["ps25", "bench-*"]}],
  "consume": [{"platform": "lab-pc", "endpoints": ["sv15"]}],
  "platforms": [
    {"platform_id": "lab-pc", "endpoints": [
      {"endpoint_id": "sv15", "online": true, "busy": false, "serial_ok": true}
    ]}
  ]
}
```

`--connection NAME` selects a profile; without it the `default` profile is used.
Without `--json`, one `platform/endpoint online=… busy=…` line is printed per
platform endpoint.

### `ttypal web-url -S <session>`

Prints the console URL including its token:

```bash
$ ttypal web-url -S board
http://127.0.0.1:7681/?token=4f2c...
```

`--json` splits the two, which is what a desktop shell wants:

```json
{"session": "board", "url": "http://127.0.0.1:7681/", "token": "4f2c..."}
```

`--no-token` prints or emits the bare URL. With no `-S`, exactly one live
session must exist. The command fails when the session does not answer or was
started without `--web`. A session started with `--no-api` has no discovery
file, so it cannot be looked up this way; read the address from the startup line
instead.

### `--web-ready-fd N`

One newline-terminated JSON object on the inherited descriptor (3 or higher):

```json
{"url": "http://127.0.0.1:51234/", "token": "4f2c..."}
```

Standard streams are refused. A detached `--headless` child cannot inherit the
descriptor; the parent reports the same address as `web=` instead.

### Discovery file

While a console runs, the session file
(`$XDG_RUNTIME_DIR/ttypal-<session>.session`, mode 0600) records `web` and
`web_token`. Readers reject a file whose `web` address is not loopback. Treat the
file as a secret: the token grants read access to the serial console.

## Pairing

An invite contains the relay URL, a CA bundle, a credential token, a profile
name and — when the credential publishes under a single platform — that platform
id. Permissions stay on the relay.

```bash
# On the relay host: print one invite for a credential in tokens.toml
ttypal relay invite --config /etc/ttypal/relay.toml --credential lab-pc

# On the tester/developer PC: import it once
ttypal pair 'ttypal://pair/...'
ttypal pair --file invite.txt
ttypal pair --name work --force 'ttypal://pair/...'
ttypal pair --json 'ttypal://pair/...'   # profile, relay, config, ca
```

`pair` writes `~/.config/ttypal/connections.toml` (Windows
`%APPDATA%\ttypal\connections.toml`) with mode `0600` and stores the CA next to
it. Use `TTYPAL_CONNECTIONS` or `--connections` to choose another path.

The launcher has the same flow: open the 配对 page, paste an invite, click
导入配对码, and repeat for additional invites. The 远程连接 and Bridge 发布
pages then offer every profile in a dropdown.

After pairing, a profile only needs the command:

```bash
ttypal bridge lab-pc --endpoint sv15
ttypal attach lab-pc/sv15
```

`pair` stores the invite's platform in the profile, so
`ttypal bridge <profile> --endpoint <name>` publishes under the right platform
without repeating it. Platform precedence is `--platform`, then an explicit
`platform/endpoint` argument, then the profile, then the connection name (the
last one keeps older invites working). `ttypal relay invite --platform <id>`
overrides what the invite embeds; without it the invite uses the credential's
publish platform when that is unambiguous.

One invite works for both commands if the relay credential has both publish and
consume scopes. It carries no role and no endpoint list.

## Bridge

The bridge opens one local port and connects **outbound** to a relay, so the
tester PC needs no inbound port. One process owns one endpoint; run several
processes to publish several ports from the same host.

```bash
cp ttypal-bridge.toml.example ttypal-bridge.toml
# fill platform.id, endpoint.id, relay.url and token

export TTYPAL_BRIDGE_TOKEN=...   # preferred over a plaintext token
ttypal bridge --config ttypal-bridge.toml --port COM5 --baud 1500000

# Or use a paired connection profile
ttypal bridge lab-pc --endpoint sv15
ttypal bridge lab-pc/sv15
```

Lookup order: `--config`, then `ttypal-bridge.toml` next to the executable, then
`%PROGRAMDATA%\ttypal\bridge.toml` on Windows.

`--diagnose` prints the resolved config path, platform/endpoint, serial settings,
ports and auto-selection without connecting, and exits non-zero when the
configuration is unusable.

In the launcher, selecting a bridge profile reads its `publish` scopes from the
relay and fills the platform dropdown automatically. The endpoint name is still
chosen by the bridge; the relay only requires that the credential may publish
under that platform and that the name is unused:

```bash
ttypal bridge lab-pc --endpoint my-board --port auto
```

The bridge can also be started from a running client:

```bash
ttypal client --port COM5 --bridge \
  --bridge-relay tls://relay:7443 \
  --bridge-platform lab-pc --bridge-endpoint sv15 \
  --bridge-token "$TTYPAL_BRIDGE_TOKEN"
```

## Attach

```bash
ttypal attach lab-pc/sv15
ttypal attach --connection lab-pc --endpoint sv15
ttypal attach --relay tls://relay.example:7443 \
  --platform lab-pc --endpoint sv15 --token "$TTYPAL_REMOTE_TOKEN" --mode rw

ttypal attach ... --raw        # force the raw console, Ctrl-] quits
ttypal attach ... --headless   # detached background attachment
ttypal attach ... --last-n 1048576
```

`--token` falls back to `$TTYPAL_REMOTE_TOKEN`. When `--platform` is omitted, the
connection profile name is used as the platform. In a terminal the attachment
uses the same raw console as a local session, and the local control API works
exactly as for a local port:

```bash
ttypal send -S lab-pc_sv15 --wait --prompt '# ' 'uname -a'
ttypal tail -S lab-pc_sv15
```

`attach` replays history (`from_seq` / `last_n`) and then follows live data.
Reconnects resume with `from_seq` and a `boot_id` check. `--mode ro` refuses TX
locally and at the relay; a revoked write lease downgrades the session to
read-only with a visible marker. Gap, serial-status and relay-error markers are
written to the session log and the raw console.

In the launcher, the 远程连接 page reads the relay's LIST response and offers
online, idle platforms and endpoints in dropdowns; use 刷新可选设备 to refresh
after a bridge comes online. Each endpoint is a separate process. Attach to
several endpoints by running several attaches:

```bash
ttypal attach lab-pc/sv15 --headless
ttypal attach lab-pc/sv16 --headless
```

## Relay (Linux)

```bash
ttypal relay --config /etc/ttypal/relay.toml --diagnose
ttypal relay --config /etc/ttypal/relay.toml
ttypal relay invite --config /etc/ttypal/relay.toml --credential lab-pc
ttypal relay credential add --config /etc/ttypal/relay.toml \
  --name alice --consume 'lab-pc/*@ro'
ttypal relay credential list --config /etc/ttypal/relay.toml
ttypal relay credential revoke --config /etc/ttypal/relay.toml --name alice
ttypal relay reload --config /etc/ttypal/relay.toml
```

Credentials come from `auth.tokens_file` and/or `auth.credentials_dir`
(one `<name>.toml` per credential). Both are plaintext and must be `0600`; the
relay warns when a file is group/other readable. `relay credential` and
`relay reload` SIGHUP the running process (`[server].pid_file`) and apply to
new handshakes only, so issuing or revoking a credential does not drop live
bridge/attach sessions. A reload that fails validation keeps the previous
table and the process stays up. Run the commands as the relay user (`ttypal`)
so the relay can read the files.

A consume scope may use `platform = "*"` to match every platform on the relay,
which is how a single credential covers endpoints published by many machines:

```bash
ttypal relay credential add --config /etc/ttypal/relay.toml \
  --name portal-client --consume '*/*@rw'
```

Publish scopes must name a concrete platform. A publish wildcard is rejected on
load, because one credential claiming every platform would defeat per-machine
isolation.

The relay enforces credential publish/consume scopes, one bridge and one client
per endpoint, a write lease with expiry, replay orchestration, control-frame
priority, queue limits, heartbeat deadlines and audit logging. See
[remote-serial-design.md](remote-serial-design.md) and
`relay.toml.example` / `tokens.toml.example`.

`relay invite` reads `[server].public_url` (or `--url`) and embeds
`[server].ca_file` (or `--ca`; defaults to the TLS certificate). It reads both
credential sources and never modifies them.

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
| 本地串口 | session name, port, manual port, baud, VID/PID/serial, foreground/headless |
| 远程连接 | session name, paired profile, platform, endpoint, rw/ro, foreground/headless |
| Bridge 发布 | session name, serial port, paired profile, publishable platform, endpoint, share, foreground/headless |
| 配对 | paste one or more `ttypal://pair/...` invites and store them as profiles |
| 高级 | run duration, control API, logs, replay |

There is no separate start page. Pressing F5 starts the mode of the page you are
on: 本地串口 starts `ttypal client`, 远程连接 starts `ttypal attach`, and
Bridge 发布 starts `ttypal client --bridge`. 配对 and 高级 do not start a
session.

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
assembled from the current form. It uses `--connection` for paired profiles, so
tokens and CA paths are not put on the command line. It refreshes after a page
switch, when leaving a form and every two seconds, so it tracks edits without a
separate page.

When a form is taller than the page, a scrollbar appears on the right edge and
moves as keyboard focus moves between fields.

`F7` copies the complete command through `wl-copy`, `xclip`, `xsel`, `pbcopy` or
`clip`, falling back to the OSC 52 terminal clipboard. Long commands wrap; click
the panel and scroll if the visible rows are not enough, and F7 always copies the
full text.

### Starting

`启动 (F5)` starts the mode of the active page. Each mode page has its own
`启动方式` dropdown: `前台直通` starts the raw console, `后台会话` starts a
detached `--headless` session and returns. `后台启动` forces headless.

On POSIX the launcher replaces itself with `ttypal client` / `ttypal attach`, so
`Ctrl-]` returns to the shell exactly as if the client had been started by hand.
On Windows it waits for the client and returns its exit code.

Settings persist in `%APPDATA%\ttypal\launcher.json` (`~/.config/ttypal` on
POSIX), mode `0600`. Tokens and CA files are **not** stored in the form: the
launcher reads paired profiles from `connections.toml`. Use the 配对 page to
import one or more invites; the 远程连接 and Bridge 发布 pages then offer the
profiles in a dropdown.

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

### Attach shows `offline`, `busy` or `not_allowed`

- `offline`: no bridge is connected for that endpoint (check `bridge on`).
- `busy`: another client holds that endpoint's single client slot.
- `not_allowed`: the relay credential has no consume scope for that endpoint.
- `duplicate`: another bridge already owns that `(platform, endpoint)`.

### The browser console asks for a token

The token is printed once, in the `web console ready` line at startup (and as
`web=` for a headless session). It is not stored anywhere else. Restart the
session with `--web-token <value>` if the line scrolled away.

### The browser console is blank

- `--web 0.0.0.0:...` is required for another machine; a bare port is loopback.
- The page reconnects by itself after a dropped socket. A `session ended` banner
  means the session exited, not that the network is down.
- Nothing renders until the port opens; a busy or missing port shows an empty
  terminal and an error in the session log.

### The directory shows `unreachable` or asks for a token

- `unreachable` means the console's HTTP port did not answer within one second
  while the control API did. Check `ttypal ls` and `ttypal web-url -S <session>`;
  if the address is stale, restart the session with `--web`.
- The directory token is printed once in its `web directory ready` line. Restart
  with `ttypal web --token <value>` if it scrolled away.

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
