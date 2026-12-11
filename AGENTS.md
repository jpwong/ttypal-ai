# ttypal

Serial console tool for humans and AI agents. One Go binary (`ttypal`) covers
local serial sessions, a JSON control API, remote serial (bridge / relay /
attach) and a mouse-driven launcher (`ttypal-launcher`).

## Development

| Command | Description |
|---------|-------------|
| `make test` | `go vet ./...` + `go test ./...` |
| `make test-race` | `go test -race ./...` |
| `make build` | build `dist/ttypal` with the version from the git tag |
| `make install` | install to `$(PREFIX)/bin` (default `/usr/local`) |
| `make snapshot` | local GoReleaser dry run, no upload |
| `make release` | tagged + clean tree, publishes to GitHub Releases |
| `make version` | print the version derived from the git tag |

### Testing workflow (mandatory before any commit)

1. **`make test`** — vet and all unit tests must pass.
2. **Hardware regression** — ask the user whether a board is available; if so,
   run the relevant cases from [docs/manual-test-cases.md](docs/manual-test-cases.md).
3. **Record new cases** — add discovered edge cases to
   [docs/test-cases.md](docs/test-cases.md) or
   [docs/manual-test-cases.md](docs/manual-test-cases.md).

The test packages mirror the code:

- `internal/logging` — timestamps, rotation, raw mode, concurrent writes
- `internal/session` / `internal/ringbuf` / `internal/pump` — history and fan-out
- `internal/api` — control protocol, prompt matching, token checks
- `internal/app` — raw console, control CLI, headless hand-off
- `internal/launchui` — tview launcher UI (separate binary, no CLI dependency)
- `internal/launcher` — persisted launcher settings and argv builder
- `internal/sessions` — session discovery, liveness probing and stop
- `internal/bridge` / `internal/relay` / `internal/remote` / `internal/link` — remote path
- `internal/web` — read-only browser console (HTTP + WebSocket, embedded xterm.js)

## Versioning and release

The version is **not** stored in the source tree. The first two components are
manual: a base tag `vMAJOR.MINOR` marks the commit where that minor starts. The
third component is the number of commits since that tag, so the tagged commit is
`X.Y.0` and every later commit bumps it. `scripts/version.sh` (also
`make version`) prints it, and `-X .../internal/version.Version` injects the same
value into the binaries.

`main` is protected: develop on a branch and open a merge request; direct pushes
are rejected. Merge commits are fine, so the patch component can jump by the
number of commits in the merged branch.

Every push to main is a release:

1. `test` runs `make test` and `make -C desktop test`.
2. `release` computes the version, creates `vX.Y.Z` at HEAD through the API,
   runs `goreleaser release` and `scripts/publish-portal.sh`, so the GitLab
   Release and the invite portal both serve the new version.
3. To start a new minor, tag the first commit of that minor and push the tag:
   `git tag v0.11 && git push gitlab v0.11`.

The GitHub repository is a manual mirror and its workflow only runs tests.

## Conventions

### Git commits

Conventional Commits: `type(scope): subject`

- **type**: feat, fix, refactor, docs, style, perf, test, chore, ci
- **scope**: serial, config, socket, cli, logging, session, api, console,
  launcher, remote, relay, bridge, docs

### Desktop shell

`desktop/` is a separate Go 1.26 module pinned to Wails v3.1.0. The root
`go test ./...` does not include it; run `make -C desktop test` and
`make -C desktop build`. The Linux shell is built with Wails' purego backend
(`-tags purego,gtk3`, `CGO_ENABLED=0`), so it needs no GTK development headers
and cross-compiles to arm64; at runtime it wants GTK 3 + WebKit2GTK 4.1. On Windows use plain
`go test ./...` in `desktop/`, and build the shell with
`go build -ldflags "-H windowsgui"` so it runs as a GUI binary without a console
window (WebView2 backend, no tags or cgo). The macOS shell is pure Go too, so
`make macapp` (or `scripts/build-macos-app.sh`) cross-compiles `ttypal.app` for
amd64 and arm64 from any host.

`scripts/build-desktop.sh` produces the release bundle: it builds `ttypal` and
`ttypal-launcher` per target, drops them into `desktop/assets/` and compiles the
shell with `-tags embedcore`, so the download is one executable. On first launch
the shell extracts both tools into the per-user data directory, links them into
`PATH`, and runs `ttypal skill install`. `make -C desktop build` keeps the
development layout (core next to the shell, nothing embedded). The desktop
bundle is the default download; the standalone CLI archives remain for servers,
CI and relay hosts. See [desktop/README.md](desktop/README.md).

### Documentation maintenance

Every feature change includes a documentation scan:

1. Scan the repo for docs describing the changed behaviour.
2. Update `README.md`, this file, `docs/*.md` and
   `.agents/skills/ttypal/SKILL.md` as needed.
3. New automated cases -> [docs/test-cases.md](docs/test-cases.md).
4. New hardware scenarios -> [docs/manual-test-cases.md](docs/manual-test-cases.md).

Keep documentation in the present tense and describe the current Go
implementation only.

## Documentation index

- [docs/architecture.md](docs/architecture.md) — package layout and design decisions
- [docs/ci.md](docs/ci.md) — GitLab pipeline and build-runner layout
- [docs/manual.md](docs/manual.md) — user manual (install, sessions, raw console, API, remote)
- [docs/remote-serial-design.md](docs/remote-serial-design.md) — relay/bridge/attach design
- [docs/linux.md](docs/linux.md), [docs/macos.md](docs/macos.md) — platform setup
- [docs/test-cases.md](docs/test-cases.md) — automated test inventory
- [docs/manual-test-cases.md](docs/manual-test-cases.md) — hardware regression cases
- [.agents/skills/ttypal/SKILL.md](.agents/skills/ttypal/SKILL.md) — AI skill definition
- [desktop/README.md](desktop/README.md) — desktop shell prototype (Wails v3, bundled core, tests)
- [docs/plan-web-desktop.md](docs/plan-web-desktop.md) — web console and desktop shell milestones

## Current version

The release version is derived from the git tag. The next release is `v0.10.0`;
`internal/version` only holds the `0.1.0-dev` development fallback.
