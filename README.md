# ttypal

Serial console tool for humans and AI agents.

ttypal is a single Go binary that owns a serial port, keeps a bounded history
buffer, writes a rotating console log and serves a JSON control socket. Scripts
and agents can send commands and read output without touching the device. The
same binary also exposes a local port through a relay and attaches to a remote
device over TLS.

## Features

- Full-screen TUI, raw console and script-friendly follow mode
- Bounded RX history ring with gap markers
- Rotating console log with per-line timestamps
- JSON control API (Unix socket; loopback TCP with a per-session token on Windows)
- Session discovery for `send` / `tail` / `status` / `ctl`
- Remote serial: `relay` (server), `bridge` (tester PC), `attach` (developer PC)
- Clickable launcher that becomes the client TUI in the same window
- AI agent skill for serial debugging

## Install

Prebuilt archives are published on GitHub Releases for `linux/amd64`,
`linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`:

```bash
version=0.10.0
curl -LO "https://github.com/jpwong/ttypal-ai/releases/download/v${version}/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

```bash
# Or build from source (Go 1.22+):
go install github.com/jpwong/ttypal-ai/cmd/ttypal@latest

# Or from a checkout:
make build && sudo make install
```

Debian and RPM packages install `ttypal` to `/usr/bin`, example configs to
`/etc/ttypal/` and an (installed but disabled) `ttypal-relay.service`.

Platform notes: [Linux](docs/linux.md), [macOS](docs/macos.md),
[Windows via WSL](docs/windows-wsl.md). Windows binaries are not Authenticode
signed yet, so SmartScreen may warn.

## Quick start

```bash
# Interactive TUI on a local port
ttypal client --port /dev/ttyUSB0 --baud 115200

# Script-friendly follow mode; keeps running in the background
ttypal client --port /dev/ttyUSB0 --baud 115200 --no-tui --follow &

# Send a command and wait for the shell prompt
ttypal send -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'

# Read recent output
ttypal tail -S _dev_ttyUSB0 --last 4096
```

`ttypal --port ...` is shorthand for `ttypal client --port ...`. A session name
defaults to the sanitized port (`/dev/ttyUSB0` -> `_dev_ttyUSB0`); pass
`--session` to choose one.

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

The TUI writes diagnostics to a separate `client-<session>.debug.log` and never
draws them on screen.

## Control API

Every client session exposes one newline-delimited JSON request per connection.
The endpoint and token are written to `ttypal-<session>.session` in
`$XDG_RUNTIME_DIR` (or `/tmp`). On POSIX the socket is `chmod 0600`; on Windows
the loopback TCP endpoint requires the per-session token, which the CLI sends
automatically.

```bash
ttypal status -S _dev_ttyUSB0
ttypal send   -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'
ttypal ctl    -S _dev_ttyUSB0 bridge on --relay tls://relay:7443 \
  --device tester-01/sv15 --token "$TTYPAL_BRIDGE_TOKEN"
ttypal ctl    -S _dev_ttyUSB0 share ro
ttypal tail   -S _dev_ttyUSB0 --last 4096
```

Commands: `send`, `send_wait`, `expect_send`, `expect_send_wait`, `probe`,
`status`, `bridge on|off|status`, `share rw|ro`, `log`. Requests and responses
are documented in [docs/manual.md](docs/manual.md#control-api).

## Remote serial

```bash
# Relay host (Linux)
ttypal relay --config /etc/ttypal/relay.toml

# Tester PC: expose a local port outbound to the relay
ttypal bridge --config ttypal-bridge.toml

# Developer PC: attach through the relay
ttypal attach --relay tls://relay.example:7443 \
  --device tester-01/sv15 --token "$TTYPAL_REMOTE_TOKEN"
```

A bridge connects outbound, so the tester PC needs no inbound port. Attach opens
the usual local session, so the TUI, control API, `send` and `tail` work the
same way as for a local port. Design: [docs/remote-serial-design.md](docs/remote-serial-design.md).

## AI agent integration

Clone the repository and point the agent runtime at
[`.agents/skills/ttypal/`](.agents/skills/ttypal/). The skill describes session
discovery, serial permissions, `send`/`tail` usage and remote attach.

## Development

```bash
make test        # go vet + go test
make build       # dist/ttypal
make snapshot    # GoReleaser dry run
make release     # tagged, clean tree, uploads to GitHub Releases
```

Package layout and design decisions: [docs/architecture.md](docs/architecture.md).

## License

MIT
