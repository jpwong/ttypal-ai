# ttypal-ai

PyPI: `ttypal-ai` | CLI: `ttypal`, `ttypal-send`, `ttypal-tail`, `ttypal-daemon`, `ttypal-xfer`

## Development

| Command | Description |
|---------|-------------|
| `make test` | Run all automated tests (Python + Go) |
| `make test-unit` | Unit tests only (fast, no subprocess/CLI tests) |
| `make test-e2e` | CLI e2e tests only |
| `make test-go` | Go components only (`go vet` + `go test` in `go/`) |
| `make install` | Editable install in venv |
| `make build` | Build distribution packages (sdist + wheel) |
| `make release` | Full release: version check → clean dist → build → PyPI upload → conditional cskills publish |
| `make version` | Print current version |

### Testing Workflow (MANDATORY before any commit)

1. **`make test`** — all tests must pass
2. **Real machine regression** — ask user if hardware testing is possible; if yes, run relevant cases from @docs/manual-test-cases.md
3. **Record new test cases** — when bugs or edge cases are discovered, add them to @docs/test-cases.md or @docs/manual-test-cases.md

### Release Workflow

1. Bump version in three places:
   - `ttypal/__init__.py` — `__version__ = "X.Y.Z"`
   - `pyproject.toml` — `version = "X.Y.Z"`
   - This file — Current Version section below
2. `make test` — all tests pass
3. `git add -A && git commit -m "chore: bump version to X.Y.Z"`
4. `make release` — build, upload to PyPI, publish cskills only if the skill changed
5. `git tag vX.Y.Z && git push --tags`
6. Go binaries (bridge / relay / client): the same tag triggers the `release-go`
   workflow, which runs `go vet`/`go test` and publishes the archives, checksums
   and deb/rpm packages to GitHub Releases. The Go version is injected from the
   tag (`-X …/internal/version.Version`), so there is no Go source version to
   bump. Dry run locally with `make snapshot-go`; release by hand with
   `make release-go` (requires a clean, tagged tree).

## Conventions

### Git Commits

Conventional Commits format: `type(scope): subject`

- **type**: feat, fix, refactor, docs, style, perf, test, chore, ci
- **scope**: serial, config, socket, cli, logger, record, test, xfer, session, macro

### Documentation Maintenance

Every feature change MUST include a documentation scan:

1. Scan repo for docs referencing the changed functionality
2. Update all affected: README.md, AGENTS.md, `.agents/skills/ttypal/SKILL.md`, `docs/*.md`
3. New test cases → update @docs/test-cases.md
4. New manual test scenarios → update @docs/manual-test-cases.md

## Documentation Index

- @docs/architecture.md — project structure, design decisions, known issues
- @docs/remote-serial-design.md — 远程串口设计（Go bridge/relay/client）
- @go/README.md — Go 组件（bridge / relay / client / TUI / launcher）使用与状态
- @docs/go-manual.md — Go 版使用手册（安装、会话、TUI、远程串口、排错、迁移）
- @docs/test-cases.md — automated test case descriptions
- @docs/manual-test-cases.md — real machine test cases for regression
- @docs/zmodem-bench.md — ZMODEM performance report
- @docs/linux.md — Linux installation guide
- @docs/macos.md — macOS installation guide
- @.agents/skills/ttypal/SKILL.md — AI skill definition for serial port operations

## Current Version

v0.9.4
