# ttypal desktop (prototype)

The desktop shell is one native window with tabs. The first tab is a launcher
with the same left-nav layout as the terminal launcher; starting a session turns
that tab into its browser console, and the plus button opens another launcher
tab. It talks to the core only through the documented CLI/JSON interfaces, so
the core stays pure Go and the native webview dependency (GTK/WebKit on Linux,
WebView2 on Windows) lives here.

This is the M4 prototype. Packaging, signing, self-update and tray residency are
deliberately out of scope; closing the main window quits the shell.

The shell is pre-1.0: its core contract, capabilities and the remote wire
protocol may change without notice. The capability checks and `protocol` match
are there to detect mixed shell/core builds and to hide unsupported pages; they
are not a compatibility promise. The compatibility policy starts at `1.0`.

## Requirements

- Go 1.26+
- Wails **v3.1.0** (pinned in `go.mod`)

Linux build (`make build`):

- no cgo, no GTK/WebKit development headers: the shell is built with Wails'
  purego backend (`-tags purego,gtk3`) and `CGO_ENABLED=0`, so it cross-compiles
  to arm64 as well
- at runtime it needs GTK 3 and WebKit2GTK 4.1 (`libgtk-3.so.0`,
  `libwebkit2gtk-4.1.so.0` — `gtk3` + `webkit2gtk-4.1` on Arch,
  `libgtk-3-0` + `libwebkit2gtk-4.1-0` on Debian/Ubuntu). Every distribution
  from Ubuntu 20.04 / Debian 11 / RHEL 9 onwards ships both.

The purego backend is the one Wails marks experimental; the build and runtime
library pair above is what the releases use. `make dev` builds the same backend
without stripping symbols.

Windows build:

- Windows 10/11 with the WebView2 Evergreen runtime (included in Windows 11;
  otherwise install the runtime once)
- no cgo, GTK or extra build tags: the default Wails Windows backend is pure Go
  and drives WebView2 directly

macOS build:

- `CGO_ENABLED=0 go build -tags purego` — the Cocoa/WebKit backend is pure Go
  too, so it cross-compiles from Linux to amd64 and arm64
- the shell has to run from a `.app` bundle to get a dock entry and keyboard
  focus; `scripts/build-macos-app.sh` (or `make macapp`) builds
  `build/macos/<arch>/ttypal.app` with both binaries in `Contents/MacOS/`, an
  `Info.plist`, and a release zip per architecture
- the release is unsigned, so a downloaded copy needs
  `xattr -dr com.apple.quarantine ttypal.app` before the first launch

## Build and run

From the repository root.

Linux, bundled layout
(`desktop/build/bin/ttypal` + `desktop/build/bin/ttypal-desktop`):

```bash
make -C desktop build   # release: purego, GTK3/WebKit2GTK 4.1, stripped
make -C desktop dev     # same backend, symbols kept

./desktop/build/bin/ttypal-desktop
```

Windows (PowerShell; the shell looks for `ttypal.exe` next to itself):

```powershell
cd desktop
mkdir build\bin -Force | Out-Null
go build -trimpath -ldflags "-H windowsgui" -o build\bin\ttypal-desktop.exe .
cd ..
go build -trimpath -o desktop\build\bin\ttypal.exe .\cmd\ttypal

.\desktop\build\bin\ttypal-desktop.exe
```

`-H windowsgui` links the shell as a GUI binary, so double-clicking it does not
open a console window. The shell also starts its short-lived `ttypal` helpers
with `CREATE_NO_WINDOW`, so they do not flash one either. Logging then goes
nowhere; use a terminal build (without the flag) when debugging.

The `desktop/Makefile` targets assume a POSIX shell and GTK; use the commands
above on Windows.

The shell finds its core in this order:

1. `TTYPAL_BIN`
2. `ttypal` (`ttypal.exe` on Windows) next to the shell binary (bundled release)
3. `ttypal` in `PATH`

The first candidate that answers `version --json` with `ls-json`, `web` and
`web-url` wins. A missing or too-old core still opens the window, with the
probing error in the banner instead of a crash.

```bash
# Use a checkout build while developing the shell
TTYPAL_BIN=/path/to/ttypal ./desktop/build/bin/ttypal-desktop

# Open a session console tab at startup
./desktop/build/bin/ttypal-desktop --open board
```

## Tests

From the repository root.

Linux:

```bash
make -C desktop test   # purego tags, no display needed
```

Windows:

```powershell
cd desktop
go test ./...
```

The fake-core unit tests write POSIX shell stubs and skip on Windows; start-line
parsing, core probing and loopback checks still run.

The opt-in hardware check (run from `desktop/`) starts a real session, lists it,
asks for its console URL and stops it:

```bash
# Linux / macOS
TTYPAL_BIN=/path/to/ttypal TTYPAL_TEST_PORT=/dev/ttyUSB3 TTYPAL_TEST_BAUD=1500000 \
  CGO_ENABLED=0 go test -tags purego,gtk3,integration -run TestLiveSession -v .
```

```powershell
# Windows
$env:TTYPAL_BIN = "$PWD\build\bin\ttypal.exe"
$env:TTYPAL_TEST_PORT = "COM5"
$env:TTYPAL_TEST_BAUD = "115200"
go test -tags integration -run TestLiveSession -v .
```

The Windows shell is verified on Windows 11 (amd64, Go 1.27.4, WebView2):
`go test ./...`, `TestLiveSession` on COM5 @ 115200, and the GUI start → console
window → stop → quit flow all pass.

## Behaviour

- The shell is one native window with a tab strip. The first tab is the
  launcher; **+** opens another launcher tab. `Ctrl+T` opens a tab, `Ctrl+W`
  closes the active one and `Ctrl+Tab` cycles.
- The launcher mirrors the terminal launcher: a left nav with **Local serial**,
  **Advanced** and **Sessions**, and the form on the right. Starting a session
  converts the current tab into that session's console tab. Opening a live
  session from the Sessions page adds or focuses a session tab.
- The port is a dropdown filled from `ttypal ports --json` (with a refresh
  button and a free-text **custom…** fallback), and baud is a dropdown of common
  rates (1200–3000000) with a **custom…** entry. The initial selection is a
  concrete detected port, not the opaque `auto`: a unique auto match is used
  directly, otherwise the first USB port is selected and the hint explains the
  ambiguity. The `auto` entry stays available and its label shows the resolved
  port or why it cannot resolve. If the bundled core lacks the `ports-json`
  capability, the port falls back to a free-text field.
- The Advanced page fills **Log directory** with the real path from
  `ttypal defaults --json`, so it can be copied into a file browser; clearing
  it keeps the core default. If the capability is missing the field stays
  empty.
- **Remote** lists relay profiles from `ttypal connections --json`, asks the
  relay for `ttypal endpoints --json`, keeps only online and idle endpoints, and
  starts `ttypal attach --headless --web 127.0.0.1:0`.
- **Bridge** lists the profile's publish platforms, takes an endpoint name (the
  allowed patterns appear as a placeholder), and starts
  `ttypal client --bridge --headless --web 127.0.0.1:0` with the serial port and
  baud selected on **Local serial**.
- **Pair** imports a `ttypal://pair/...` invite with `ttypal pair --json` and
  refreshes the connection dropdowns. The invite field is a multi-line
  textarea, so long invites are visible in full.
- `connections-json`, `endpoints-json` and `pair-json` are optional like
  `ports-json`: without them the relay pages show an actionable message and
  local sessions keep working.
- Optional **Advanced** fields map to the `client` flags for auto-selection
  (`--vid`, `--pid`, `--serial`), logging (`--log-*`, `--last-n`) and runtime
  (`--duration`, `--no-api`). Blank fields keep the core defaults.
- The Sessions page refreshes from `ttypal ls --json` every 2 seconds.
- `start` runs `ttypal client --headless --web 127.0.0.1:0` and reads the
  `web=` line, so the shell never guesses a port or a token.
- A console is embedded in its tab as an iframe pointing at the session's
  browser console. The page keeps its own origin and WebSocket; `Console` asks
  `ttypal web-url` for a tokenized URL and refuses anything that is not
  loopback. The iframe is cross-site to the shell, so the console keeps that
  token on its URL and uses it for its assets and WebSocket instead of relying
  on a SameSite cookie the browser would withhold.
- The native window title follows the active tab (`<name> — ttypal desktop`,
  or `New session — ttypal desktop` for a launcher), including when a launcher
  tab turns into a just-started session.
- New sessions are read-only unless **allow typing** is checked; that flag maps
  to `--web-write` and needs a core with the `web-write` capability.
- Closing a session tab only closes that view; the session keeps running. If
  the last tab is closed, a fresh launcher tab takes its place.
- **reload** re-queries `web-url` and reloads the iframe, so it reconnects while
  the session process is alive (including after a console/WebSocket drop or a
  session restart with the same name). If the session was stopped, reload shows
  `Session ended` and cannot revive it; start a new session from a launcher tab.
- Closing the main window quits the shell. If sessions started here are still
  running, a dialog offers *keep sessions & quit*, *stop sessions & quit* or
  *cancel*.

Sessions started before the shell (or by `ttypal` directly) are listed but not
marked as owned, and the quit dialog does not stop them. A session started
without `--web` has no browser console: the Sessions row shows `no console` and
`open` is disabled. The shell cannot attach to an existing raw console; stop the
session and restart it from the shell, or use `ttypal tail` / `ttypal send`.

## Packaging

Every release channel (archives, deb/rpm, AppImage, Windows installer) must offer
an explicit **install for AI / command line** option. Without it an agent only
sees the GUI and cannot run `ttypal ls/send/tail/ctl`.

- Install the bundled `ttypal` to a stable PATH location: `/usr/bin/ttypal` for
  deb/rpm, a copy in `~/.local/bin` for AppImage (never a symlink into the
  temporary AppImage mount), `%LOCALAPPDATA%\ttypal\bin` plus the user PATH on
  Windows.
- Install/refresh the matching `SKILL.md` to a stable directory and print its
  path; do not overwrite a user-modified skill without confirmation.
- Run `ttypal version --json` after installation and report the capability list,
  so the CLI and shell cannot silently drift.
- Record an install manifest so uninstall removes only what the installer added.
- Planned headless entry point:
  `ttypal-desktop --install-cli [--prefix DIR] [--skill-dir DIR] [--yes]` and
  `--uninstall-cli`.

## Layout

```text
desktop/
  main.go        application, main window, --open
  core.go        core discovery, capability probe, CLI calls
  manager.go     session ownership, console URLs, quit flow, JS service
  frontend/      embedded tabbed page (launcher + console tabs, plain HTML/CSS/JS)
  Makefile       bundled build targets
```
