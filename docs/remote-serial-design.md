# Remote serial design

Remote serial lets a developer use a board attached to another machine as if the
port were local. One Go binary provides all three roles.

## Roles

| Role | Command | Runs on | Job |
|---|---|---|---|
| relay | `ttypal relay` | Linux server | authenticates, authorizes, forwards |
| bridge | `ttypal bridge` | tester PC | owns a serial port, dials out |
| attach | `ttypal attach` | developer PC | consumes an endpoint as a local session |

```text
 board ── serial ── bridge ── outbound TLS ──► relay ◄── TLS ── attach
```

The bridge connects **outbound**, so the tester PC needs no inbound firewall
rule.

## Identifiers

An endpoint is addressed by two explicit fields:

```text
platform_id = lab-pc          # the machine that owns the serial port
endpoint_id = sv15            # one serial channel on that machine
canonical   = lab-pc/sv15     # display and CLI shorthand
```

- One endpoint = one relay connection = one process.
- One bridge host can publish several endpoints by running one `ttypal bridge`
  process per endpoint.
- One developer can attach several endpoints by running one `ttypal attach`
  process per endpoint.
- Multiplexing several endpoints over one relay connection is not implemented.

The CLI accepts `lab-pc/sv15` and splits at the first `/`. `platform_id` and
`endpoint_id` must be non-empty, at most 64 bytes, contain no `/`, and contain no
whitespace or control characters. Endpoint names are otherwise free-form.

## History and sequencing

Every RX byte read by the bridge is appended to a bounded ring and assigned a
monotonically increasing sequence number starting at 0 for the process.

- `boot_id` changes when the bridge restarts.
- `history_bytes` sets the ring size (default 8 MiB).
- Overflow drops the oldest bytes and increments `lost_bytes`.
- `DATA` payloads carry `seq:u64` (big-endian) followed by bytes.
- Replay frames set `flags & 0x01`.

A client replays from `from_seq` or the last `last_n` bytes, then switches to
live data. On reconnect it sends the last sequence it saw and the `boot_id`. If
`boot_id` differs, the client resets its view and replays from the oldest
buffered byte, so a bridge restart is never mistaken for continuous history.

## Wire format

Every frame is a 6-byte header plus a payload:

```text
+--------+--------+-----------------------------------+
| type   | flags  | length (u32, big-endian)          |
+--------+--------+-----------------------------------+
| payload (length bytes)                              |
+--------+--------+-----------------------------------+
```

Control payloads are UTF-8 JSON. `DATA` payloads are binary. Maximum payload is
65536 bytes; the relay enforces its own `limits.max_frame`.

Frame types:

| Group | Types |
|---|---|
| handshake | `HELLO`, `HELLO_ACK`, `HELLO_ERR`, `ATTACH`, `ATTACH_ACK`, `ATTACH_ERR`, `DETACH` |
| data | `DATA`, `TX`, `TX_ACK`, `STATUS`, `GAP` |
| replay | `REPLAY_REQ`, `STREAM_START`, `STREAM_STOP` |
| liveness | `HEARTBEAT`, `HEARTBEAT_ACK` |
| control | `LIST_REQ`, `LIST_RESP`, `ERROR`, `BYE` |

## Handshake

1. The bridge dials the relay with TLS and sends `HELLO` containing
   `platform_id`, `endpoint_id`, the credential token, protocol version and ring
   stats.
2. The relay validates the token, checks that the credential may publish this
   endpoint, rejects a duplicate `(platform, endpoint)`, and records the bridge.
3. A client connects and sends `ATTACH` with `platform_id`, `endpoint_id`, the
   token and mode (`rw` or `ro`).
4. The relay checks that the credential may consume this endpoint with the
   requested mode. Unknown endpoints return `offline` (endpoint names are free,
   so a typo is indistinguishable from an offline port); a device with an active
   client returns `busy`.
5. The relay drives `REPLAY_REQ`, forwards the bridge's replay `DATA` frames,
   then sends `STREAM_START` to the client and switches to live forwarding.

There is no `device_id` field: platform and endpoint are separate on the wire.

## Credentials and permissions

The relay owns all permissions. `tokens.toml` contains one or more credentials;
each credential may publish endpoints, consume endpoints, or both:

```toml
[credentials.lab-pc]
token = "PLATFORM_TOKEN"

[[credentials.lab-pc.publish]]
platform = "lab-pc"
endpoints = ["*"]

[[credentials.lab-pc.consume]]
platform = "lab-pc"
endpoints = ["*"]
mode = "rw"
```

- `platform` is matched exactly.
- `endpoints` supports `"*"`, path patterns (`"sv*"`) and exact names.
- A publish scope authorises `HELLO` for matching endpoints.
- A consume scope authorises `ATTACH`; `mode = "rw"` is required for writes.
  A consume scope without `mode` is read-only.
- One credential can be used by both bridge and attach; the relay checks the
  requested operation, not a role field.
- Invites and `connections.toml` carry no permissions. The relay re-checks every
  handshake.

## Credential sources and reload

Credentials come from two optional sources, merged at load time:

| Source | Shape | Use |
|---|---|---|
| `auth.tokens_file` | one table with many `[credentials.<name>]` | bootstrap / lab credentials |
| `auth.credentials_dir` | one TOML file per credential, same schema | issued credentials |

At least one source is required. Names and tokens must be unique across both;
a duplicate fails the whole load rather than silently picking one. The directory
ignores dotfiles and `*.tmp`, rejects symlinks and non-regular files, caps each
file at 1 MiB and the merged table at 4096 credentials. A file readable by
group/other produces a warning but is still loaded, matching `tokens.toml`.

The relay loads the merged table once at startup and keeps it in an immutable
snapshot behind an atomic pointer. `SIGHUP` re-reads both sources, validates
them, and swaps the snapshot; a malformed file leaves the previous table in
place and the process keeps serving. `SIGTERM`/`SIGINT` still stop the relay.

```bash
systemctl reload ttypal-relay
# or, without systemd:
ttypal relay reload --config /etc/ttypal/relay.toml
```

Reload never re-authenticates an established connection:

| Change | New handshakes | Existing bridge/attach |
|---|---|---|
| add | accepted immediately | unaffected |
| narrow a scope | new ACL | keeps the old permission until disconnect |
| revoke | rejected | keeps running until disconnect |
| token rotation | old token rejected | keeps running until disconnect |

Deleting a connection forced by a revoke is not implemented yet; an operator
who needs it restarts the relay or uses the credential's scope to stop new
handshakes.

`ttypal relay credential` edits the directory and signals the relay:

```bash
# token is generated and printed once; existing sessions are unaffected
ttypal relay credential add --config /etc/ttypal/relay.toml \
  --name alice --consume 'lab-pc/*@ro'

ttypal relay credential list --config /etc/ttypal/relay.toml --json
ttypal relay credential revoke --config /etc/ttypal/relay.toml --name alice
```

`--publish` and `--consume` take `platform/endpoint[,endpoint]`; a consume
scope accepts a trailing `@rw` or `@ro` and defaults to read-only. `--no-reload`
writes the file without signalling, for batching. `relay invite` reads the same
merged sources, so a credential added to the directory can mint a pairing URL
immediately.

The relay writes `[server].pid_file` (for example `/run/ttypal/relay.pid`) so
the commands can SIGHUP it without systemd. Run credential commands as the
relay user (`ttypal`), otherwise the files are owned by the caller and the
relay cannot read them.

For an invite-code service, the provisioning side writes one file per approved
credential and then reloads (or calls `ttypal relay credential add` on the relay
host). The relay does not call out to a control plane and exposes no
credential-management network port.

## Write lease

Only one client may write at a time. `rw` acquires a write lease with an
expiry. The lease is renewed by activity and renewed or dropped explicitly:

- expiry produces `lease_expired`;
- an ACL without an explicit mode is read-only;
- a revoked lease downgrades the attachment to read-only with a visible marker;
- `STREAM_STOP` is ordered before the next client's `STREAM_START`, so a
  detaching writer cannot interleave with its successor.

Fan-out to multiple clients is not implemented:
`limits.max_clients_per_device` must be 1. It applies per endpoint, so different
endpoints on the same platform can be attached at the same time.

## Queueing and liveness

Control frames use a separate queue that is never dropped. `DATA` frames are
dropped oldest-first inside `limits.client_queue_bytes`, and the relay reports
the lost byte count with `GAP`.

Heartbeats run every `heartbeat_s`; a peer that misses
`heartbeat_timeout_s` is disconnected. The bridge reconnects with exponential
backoff between `min_delay_ms` and `max_delay_ms`. The ring keeps reading the
port while disconnected, so history survives an outage.

## Security

- TLS is mandatory. Bridges and clients verify the relay certificate, pin a CA
  with `relay.ca_file`, or use an inline `ca_pem`.
- Tokens are stored plaintext in `tokens.toml` with mode `0600`. The relay warns
  when the file is group/other readable.
- A credential with both publish and consume permissions can register and
  consume endpoints; scope it deliberately.
- `insecure` exists for testing only and is logged as a warning.
- Audit events are metadata-only (credential, platform, endpoint, action,
  result) and are written when `log.audit = true`.
- A read-only attach cannot be re-shared as a writable bridge device.

## Pairing

`ttypal relay invite` reads `relay.toml`, the merged credential sources and the
TLS certificate and prints one URL:

```json
{
  "v": 1,
  "name": "lab-pc",
  "relay": "tls://relay.example:7443",
  "ca_pem": "-----BEGIN CERTIFICATE-----...",
  "token": "..."
}
```

`ttypal pair` writes it to `connections.toml` (`0600`) and stores the CA under
the config directory. There is no role, endpoint list or permission in the
invite.

## List

`LIST_REQ` authenticates with the same token and returns endpoints grouped by
platform. The response also includes the credential's publish/consume scopes so
clients can show capabilities; this is advisory only.

Endpoints that have never connected to this relay process are not listed,
because names are free-form and the relay has no pre-registration list.

## Local integration

`attach` runs the same session hub as a local client. It creates the history
ring, log, control API and raw console. Therefore `send`, `tail`, `status`,
`ctl` and the raw console behave identically for local and remote sessions.

Gap, serial-status and relay-error markers are written into the session log and
the raw console. A revoked lease or a bridge restart produces a visible marker
rather than silent truncation.

## Configuration

`relay.toml.example`, `tokens.toml.example`, `ttypal-bridge.toml.example` and
`connections.toml.example` describe the supported keys.

```toml
# relay.toml
[listen]
host = "0.0.0.0"
port = 7443
tls_cert = "/etc/ttypal/server.crt"
tls_key = "/etc/ttypal/server.key"

[server]
public_url = "tls://relay.example:7443"
ca_file = "/etc/ttypal/ca.pem"

[auth]
tokens_file = "/etc/ttypal/tokens.toml"
# optional; one file per credential, same schema
credentials_dir = "/var/lib/ttypal/credentials.d"
```

```toml
# ttypal-bridge.toml
[platform]
id = "lab-pc"

[endpoint]
id = "sv15"

[relay]
url = "tls://relay.example:7443"
token = "..."
ca_file = "/etc/ttypal/ca.crt"

[serial]
port = "COM5"
baud = 1500000
```

`--diagnose` resolves the config, lists serial ports and auto-selection without
connecting, and exits non-zero when the configuration is unusable.

## Testing

- `internal/protocol` — frame round-trip, size limits, partial reads, payloads
- `internal/ringbuf` — wraparound, lost-byte accounting, snapshot ranges
- `internal/link` — fake-relay TLS handshake, heartbeat, reconnect
- `internal/relay` — credential scopes, duplicate/busy per endpoint, replay,
  queue drop and GAP, LIST grouping, source merging and SIGHUP reload
- `internal/bridge` — replay/live stream, TX, STATUS
- `internal/remote` — attach, reconnect resume, read-only downgrade
- `internal/connections` — profiles, token precedence, invite round-trip

Hardware verification (actual serial ports and a relay) is tracked in
[manual-test-cases.md](manual-test-cases.md).

## Known limitations

- One client per endpoint; no fan-out.
- No endpoint multiplexing: one bridge process and one relay connection per
  endpoint.
- Revoking a credential stops new handshakes but does not close an established
  connection; restart the relay (or tighten the scope ahead of time) to force
  it.
- Sustained 1.5 Mbaud transfers on FTDI VCP hosts can lose bytes. The ring and
  `GAP` markers make the loss visible; use an adapter with a larger FIFO or a
  different transport for lossless sustained capture.
- Windows binaries are not Authenticode-signed yet.
