# ttypal

Serial console tool for humans and AI agents.

ttypal is a single Go binary that owns a serial port, keeps a bounded history
buffer, writes a rotating console log and serves a JSON control socket. Scripts
and agents can send commands and read output without touching the device. The
same binary also exposes a local port through a relay and attaches to a remote
device over TLS.

## Features

- Raw console, detached headless sessions, and a session listing
- Bounded RX history ring with gap markers
- Rotating console log with per-line timestamps
- JSON control API (Unix socket; loopback TCP with a per-session token on Windows)
- Browser console (`--web`): xterm.js view of a live session, read-only unless
  `--web-write` adds a keyboard; token-protected and loopback-only by default.
  `ttypal web` serves a directory that links to every live console.
- Session discovery for `send` / `tail` / `status` / `ctl`
- Remote serial: `relay` (server), `bridge` (tester PC), `attach` (developer PC),
  platform/endpoint ids and pairing invites
- Mouse-driven launcher (`ttypal-launcher`) with a pairing page, profile
  dropdowns, mode help, a live session list and a copyable command preview
- Desktop shell prototype (`desktop/`, Wails v3): tabbed launcher and consoles in
  one window, start/stop; the release bundle embeds the core, the terminal
  launcher and the skill, extracts them on first launch and puts them on PATH
- AI agent skill for serial debugging, installed by `ttypal skill install`
  (the desktop bundle runs it on every launch)

## Install

The default download is the desktop bundle: one archive that carries the shell,
the core, the terminal launcher and the AI skill. The first launch extracts
`ttypal` and `ttypal-launcher` into a per-user directory and puts them on PATH,
so the command line works without a second download. Published for
`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`,
`windows/amd64` and `windows/arm64`.

```bash
version=0.10.0
curl -LO "https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v${version}/downloads/ttypal-desktop_${version}_linux_amd64.tar.gz"
tar xzf "ttypal-desktop_${version}_linux_amd64.tar.gz"
./ttypal-desktop
```

Command-line only (servers, CI, relay hosts) is still published, one archive
with both binaries:

```bash
curl -LO "https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v${version}/downloads/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal ttypal-launcher /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

The GitLab project is private: downloading a release or running `go install`
needs an account with access. `GOPRIVATE` keeps the module proxy from trying to
fetch it, and git uses the usual credentials (SSH key or `~/.netrc`).

```bash
# Or build from source (Go 1.22+):
GOPRIVATE=gitlab.gz.cvte.cn go install gitlab.gz.cvte.cn/lubo/system/ttypal/cmd/ttypal@latest

# Or from a checkout:
make build && sudo make install
```

Debian and RPM packages install `ttypal` to `/usr/bin`, example configs to
`/etc/ttypal/` and an (installed but disabled) `ttypal-relay.service`.

Platform notes: [Linux](docs/linux.md), [macOS](docs/macos.md). Windows binaries
run natively; they are not Authenticode signed yet, so SmartScreen may warn.

## Quick start

```bash
# Raw console on a local port (default in a terminal; Ctrl-] quits)
ttypal client --port /dev/ttyUSB0 --baud 115200

# Start a detached background session (returns immediately)
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --headless

# List every session, foreground or background
ttypal ls

# List detected serial ports (add --json for scripts)
ttypal ports

# Send a command and wait for the shell prompt
ttypal send -S board --wait --prompt '# ' 'uname -a'

# Read recent output
ttypal tail -S board --last 4096

# Stop a session
ttypal stop -S board
```

`ttypal --port ...` is shorthand for `ttypal client --port ...`. A session name
defaults to the sanitized port (`/dev/ttyUSB0` -> `_dev_ttyUSB0`); pass
`--session` to choose one. If the port disappears at runtime, the session
retries the reopen 5 times (500 ms to 5 s backoff) and then exits with an error;
replug within that window and it resumes automatically.

`--headless` detaches the process from the terminal (`setsid` on POSIX) and
returns as soon as the port is open, so the session keeps running after the
shell or terminal is closed. `ttypal ls` lists every live session, foreground or
headless; `ttypal stop -S <session>` ends one.

## Logging

Each session writes `<log-dir>/client-<session>.log`. Lines receive a timestamp
by default and the file rotates by size:

```bash
ttypal client --port /dev/ttyUSB0 \
  --log-dir ~/.local/state/ttypal/logs \
  --log-time-format '15:04:05.000' \
  --log-rotate-mb 10 --log-keep 5
```

- `--log-timestamps=false` writes the raw byte stream (no timestamps).
- `--log-rotate-mb 0` disables rotation.
- `--log-keep 0` keeps every rotated archive.
- Rotated files are named `client-<session>-<timestamp>.log`; `ttypal tail`
  follows the active file across rotations.
- Logs are created with mode `0600`. They can contain passwords typed at a root
  shell, so treat them as secrets.

## Control API

Every client session exposes one newline-delimited JSON request per connection.
The endpoint and token are written to `ttypal-<session>.session` in
`$XDG_RUNTIME_DIR` (or `/tmp`). On POSIX the socket is `chmod 0600`; on Windows
the loopback TCP endpoint requires the per-session token, which the CLI sends
automatically.

```bash
ttypal ls
ttypal status -S _dev_ttyUSB0
ttypal send   -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'
ttypal ctl    -S _dev_ttyUSB0 bridge on --relay tls://relay:7443 \
  --platform lab-pc --endpoint sv15 --token "$TTYPAL_BRIDGE_TOKEN"
ttypal ctl    -S _dev_ttyUSB0 share ro
ttypal tail   -S _dev_ttyUSB0 --last 4096
ttypal stop   -S _dev_ttyUSB0
```

Commands: `send`, `send_wait`, `expect_send`, `expect_send_wait`, `probe`,
`status`, `bridge on|off|status`, `share rw|ro`, `log`. Requests and responses
are documented in [docs/manual.md](docs/manual.md#control-api).

## Browser console

`--web` serves a console for the session it belongs to; it is read-only unless
`--web-write` adds a keyboard. The page is
embedded in the binary and renders with xterm.js; the gateway reads the same
session hub as the raw console instead of scraping the log, so it replays
history from the ring and reconnects from an exact RX sequence number.

```bash
ttypal client --port /dev/ttyUSB0 --baud 115200 --web 127.0.0.1:7681
# web console ready url=http://127.0.0.1:7681/?token=...
```

- A bare port (`--web 7681`) binds loopback; writing out `0.0.0.0:7681` is the
  only way to listen on every interface.
- `--web 0` picks a free port; `--web-ready-fd 3` writes
  `{"url":...,"token":...}` to an inherited descriptor for desktop shells.
- Every request needs the token from the startup line. A directly opened page
  accepts it once in the URL, then keeps it in an HttpOnly, SameSite=Strict
  cookie and drops it from the address bar. A page embedded in a cross-site
  iframe (the desktop shell's session tab) keeps the token on the iframe URL
  and carries it to its assets and WebSocket, because browsers do not send that
  cookie from a third-party frame. Host and Origin are validated, so a foreign
  page cannot open the socket.
- `--headless` prints the same URL as a `web=` line; `ttypal attach --web ...`
  gives a browser console to a remote endpoint.
- `ttypal web-url -S <session>` prints the address of a console that is already
  running, so a shell or script never has to parse the startup log.
- `ttypal web --listen 127.0.0.1:7680` serves a directory of every live session
  and links each row to that session's own console, so there is no need to
  collect ports and tokens by hand.
- Lost bytes during replay or a slow tab appear as a `[ttypal] gap` marker, the
  same way the console log reports them.

Typing is opt-in: `--web-write` adds a keyboard, and only one browser tab can
type at a time (the others show `OTHER TAB WRITES` and a `take over` button).
Without the flag the server refuses keyboard frames, so an accidental click
cannot disturb a board. See [docs/manual.md](docs/manual.md#browser-console).

## Desktop shell (prototype)

`desktop/` is a Wails v3 shell around the same binary contract: one window with
tabs, where the first tab is a launcher and starting a session turns it into the
session's browser console. The plus button opens another launcher tab, so
several sessions can be open side by side without extra windows. The launcher
has Local serial, Remote attach, Bridge publish, Pair, Advanced and Sessions
pages; relay profiles and endpoint catalogs come from `connections --json` and
`endpoints --json`, and pairing uses `pair --json`. It imports
nothing from the core; it runs its own extracted `ttypal` copy (or `TTYPAL_BIN`
while developing) and checks `version --json` capabilities at startup.

Linux:

```bash
make -C desktop dev     # local: purego + GTK3, no dev headers
make -C desktop build   # release: GTK4 + WebKitGTK 6.0
./desktop/build/bin/ttypal-desktop
```

Windows (PowerShell, WebView2 runtime, no cgo/GTK):

```powershell
cd desktop
mkdir build\bin -Force | Out-Null
go build -trimpath -ldflags "-H windowsgui" -o build\bin\ttypal-desktop.exe .
cd ..
go build -trimpath -o desktop\build\bin\ttypal.exe .\cmd\ttypal
.\desktop\build\bin\ttypal-desktop.exe
```

The prototype is verified on Linux (GTK4) and Windows (WebView2). Closing the
main window lists every live session (including ones started elsewhere) and asks
whether to stop all of them, keep them running, or cancel. Signing, self-update and tray residency are not implemented
yet. The release bundle is the **install for AI / command line**: it extracts
both binaries into a per-user directory, links them into PATH and installs the
AI skill. Details: [desktop/README.md](desktop/README.md).

## Remote serial

```bash
# Relay host (Linux)
ttypal relay --config /etc/ttypal/relay.toml

# Admin: mint a pairing invite for a credential
ttypal relay invite --config /etc/ttypal/relay.toml --credential lab-pc

# Admin: add/revoke a credential without restarting the relay
ttypal relay credential add --config /etc/ttypal/relay.toml \
  --name alice --consume 'lab-pc/*@ro'
ttypal relay credential revoke --config /etc/ttypal/relay.toml --name alice

# Tester/developer PC: import the invite once
ttypal pair 'ttypal://pair/...'

# Tester PC: expose one endpoint outbound to the relay
ttypal bridge lab-pc --endpoint sv15

# Developer PC: attach to a remote endpoint
ttypal attach lab-pc/sv15
```

A relay address is `platform_id/endpoint_id`; one endpoint is one bridge
process and one connection. A bridge connects outbound, so the tester PC needs
no inbound port. Attach opens the usual local session, so the raw console,
control API, `send` and `tail` work the same way as for a local port. Design:
[docs/remote-serial-design.md](docs/remote-serial-design.md).

## AI agent integration

Clone the repository and point the agent runtime at
[`.agents/skills/ttypal/`](.agents/skills/ttypal/). The skill describes session
discovery, serial permissions, `send`/`tail` usage and remote attach.

## Development

```bash
make test        # go vet + go test
make version     # MAJOR.MINOR.<commits since the base tag>
make build       # dist/ttypal
make macapp      # build/macos/<arch>/ttypal.app
make desktop     # build/desktop: desktop bundles for every platform
make snapshot    # GoReleaser dry run
make release     # tagged, clean tree, uploads to GitLab Releases
```

Package layout and design decisions: [docs/architecture.md](docs/architecture.md).

## License

MIT
