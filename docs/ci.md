# Continuous integration

GitLab (`gitlab.gz.cvte.cn/lubo/system/ttypal`) is the source of truth and the
only place that publishes releases. The GitHub repository is a manual mirror;
its workflow (`.github/workflows/test.yml`) only runs the tests: `go vet` and
`go test` at the root, then the same pair in `desktop/` with
`CGO_ENABLED=0` and `-tags purego,gtk3`, because Wails' buildguard rejects a
cgo-less build without the `purego` tag.

## Pipeline

`.gitlab-ci.yml` has two stages:

| Stage | When | What |
|-------|------|------|
| `test` | merge requests, pushes to `main` | `make test` and `make -C desktop test` |
| `release` | pushes to `main` | version + tag, `goreleaser release --clean`, then `scripts/publish-portal.sh` |

`main` is protected and only receives merge requests; every push to it is a
release. The version is `MAJOR.MINOR.<commits since the newest vMAJOR.MINOR
base tag>` (`scripts/version.sh`), so the release job creates the matching
`vX.Y.Z` tag at HEAD through the API before running goreleaser. Tag pipelines
are disabled in `workflow.rules` because CI creates those tags itself.

`GIT_DEPTH` is `0` so the version count, the changelog and the tag history are
complete. The release job uploads to the project's package registry
(`use_package_registry`) and attaches the desktop archives built by the `before`
hook (`scripts/build-desktop.sh`), so a release produces:

- `ttypal_<version>_{linux,darwin,windows}_{amd64,arm64}` archives
- `checksums.txt`
- `ttypal_<version>_linux_{amd64,arm64}.{deb,rpm}`
- `ttypal-desktop_<version>_{linux,darwin,windows}_{amd64,arm64}` archives
  (`ttypal.app` inside the darwin ones)

The same run then pushes the CLI and desktop archives to the invite portal:
`scripts/publish-portal.sh` writes them to the portal's `downloads` bucket and
upserts one `releases` row per product/os/arch, which is what `/download` and
the install scripts read. Nothing needs to be redeployed in the portal.

The release job needs these protected, masked CI/CD variables:

| Variable | Purpose |
|----------|---------|
| `GITLAB_TOKEN` | project access token (`api` scope) for the GitLab Release |
| `PORTAL_API_BASE` | portal data plane, e.g. `https://ttypal.infra.cvte.cn` |
| `PORTAL_API_KEY` | portal project API key (`ik_...`) |

`v*` tags are protected so tag pipelines can read protected variables.

To publish by hand without a tag:

```bash
make desktop
PORTAL_API_BASE=... PORTAL_API_KEY=... \
  scripts/publish-portal.sh --version 0.10.0 --require-all
```

`--dry-run` prints the upload plan without touching the portal.

## Runner

The runner is a shell executor on the RK3588 build host (`linux-arm64` tag).
Shell executor keeps the Go toolchain, module cache and build cache native, so
no container registry is involved.

The host needs Go 1.26 in `/usr/local/go`, `goreleaser`, `git`, `make` and
either `zip` or `python3` (the macOS bundle fallback). The runner runs as an
unprivileged `gitlab-runner` system user that owns the build disk:

```
/mnt/build/builds                      job checkouts
/mnt/build/cache/gitlab-runner         module and build caches
/mnt/build/run                         XDG_RUNTIME_DIR for unix-socket tests
/mnt/build/artifacts                   manual inspection
```

`/etc/gitlab-runner/config.toml`:

```toml
concurrent = 2

[[runners]]
  name = "rk3588-build-01"
  url = "https://gitlab.gz.cvte.cn"
  executor = "shell"
  builds_dir = "/mnt/build/builds"
  cache_dir = "/mnt/build/cache/gitlab-runner"
  environment = [
    "GOCACHE=/mnt/build/cache/gitlab-runner/gocache",
    "GOMODCACHE=/mnt/build/cache/gitlab-runner/gomodcache",
    "GOPATH=/mnt/build/cache/gitlab-runner/gopath",
    "XDG_RUNTIME_DIR=/mnt/build/run",
  ]
```

`XDG_RUNTIME_DIR` must point at a writable directory: the API tests bind unix
sockets there and reject session files that point outside it.

Delete `~gitlab-runner/.bash_logout` after creating the account: Debian's
`/etc/skel` version runs `clear_console`, which needs a tty and exits non-zero,
so the login shell wrapping each job fails in its prepare step
(`prepare environment: exit status 1`).

The runner watches the project on its own; registration is a one-time step:

```bash
sudo gitlab-runner register --non-interactive \
  --url https://gitlab.gz.cvte.cn \
  --token "$RUNNER_TOKEN" \
  --executor shell
```

Tags, description and "run untagged jobs" are set on the runner in GitLab, not
by the register command.
