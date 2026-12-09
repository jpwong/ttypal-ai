# ttypal desktop (prototype)

The desktop shell lists the running ttypal sessions, starts and stops them, and
opens each session's browser console in a native window. It talks to the core
only through the documented CLI/JSON interfaces, so the core stays pure Go and
the native webview dependency (GTK/WebKit on Linux, WebView2 on Windows) lives
here.

This is the M4 prototype. Packaging, signing, self-update and tray residency are
deliberately out of scope; closing the list window quits the shell.

## Requirements

- Go 1.26+
- Wails **v3.1.0** (pinned in `go.mod`)

Release build (`make build`):

- GTK 4 and WebKitGTK 6.0 development headers (`gtk4`, `webkitgtk-6.0` on Arch,
  `libgtk-4-dev` and `libwebkitgtk-6.0-dev` on Ubuntu 24.04)
- `CGO_ENABLED=1`

The cgo GTK4 build is verified on Ubuntu 24.04 (GTK 4.14, WebKitGTK 2.52,
Go 1.27, Wails v3.1.0).

Local build (`make dev`) uses Wails' purego backend with GTK3 + WebKit2GTK 4.1
and needs no cgo or development headers, only the runtime libraries. It is for
development on older hosts; releases use GTK4.

Windows build:

- Windows 10/11 with the WebView2 Evergreen runtime (included in Windows 11;
  otherwise install the runtime once)
- no cgo, GTK or extra build tags: the default Wails Windows backend is pure Go
  and drives WebView2 directly

## Build and run

From the repository root.

Linux, bundled layout
(`desktop/build/bin/ttypal` + `desktop/build/bin/ttypal-desktop`):

```bash
make -C desktop build   # release: cgo, GTK4/WebKitGTK 6.0
make -C desktop dev     # local: purego, GTK3/WebKit2GTK 4.1

./desktop/build/bin/ttypal-desktop
```

Windows (PowerShell; the shell looks for `ttypal.exe` next to itself):

```powershell
cd desktop
mkdir build\bin -Force | Out-Null
go build -o build\bin\ttypal-desktop.exe .
cd ..
go build -trimpath -o desktop\build\bin\ttypal.exe .\cmd\ttypal

.\desktop\build\bin\ttypal-desktop.exe
```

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

# Open a console directly (the list window is still shown)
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

- The list refreshes from `ttypal ls --json` every 2 seconds.
- `start` runs `ttypal client --headless --web 127.0.0.1:0` and reads the
  `web=` line, so the shell never guesses a port or a token.
- Consoles are remote-URL Wails windows: the page keeps its own origin,
  WebSocket and cookie. `open` asks `ttypal web-url` for a tokenized URL and
  refuses anything that is not loopback.
- New sessions are read-only unless **allow typing** is checked; that flag maps
  to `--web-write` and needs a core with the `web-write` capability.
- Closing the list window quits the shell. If sessions started here are still
  running, a dialog offers *keep sessions & quit*, *stop sessions & quit* or
  *cancel*.
- Closing a console window only closes that view; the session keeps running.

Sessions started before the shell (or by `ttypal` directly) are listed but not
marked as owned, and the quit dialog does not stop them.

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
  main.go        application, list window, --open
  core.go        core discovery, capability probe, CLI calls
  manager.go     session ownership, windows, quit flow, JS service
  frontend/      embedded list page (plain HTML/CSS/JS)
  Makefile       bundled build targets
```
