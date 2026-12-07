# Remote serial design

Remote serial lets a developer use a board attached to another machine as if the
port were local. One Go binary provides all three roles.

## Roles

| Role | Command | Runs on | Job |
|---|---|---|---|
| relay | `ttypal relay` | Linux server | authenticates, authorizes, forwards |
| bridge | `ttypal bridge` | tester PC | owns the serial port, dials out |
| attach | `ttypal attach` | developer PC | consumes a device as a local session |

```text
 board ── serial ── bridge ── outbound TLS ──► relay ◄── TLS ── attach
```

The bridge connects **outbound**, so the tester PC needs no inbound firewall
rule. A device id names the bridge (`tester-01/sv15`); a client attaches to that
id.

## History and sequencing

Every RX byte read by the bridge is appended to a bounded ring and assigned a
monotonically increasing sequence number starting at 0 for the process.

- `boot_id` changes when the bridge restarts.
- `history_bytes` sets the ring size (default 8 MiB).
- Overflow drops the oldest bytes and increments `lost_bytes`.
- `DATA` payloads carry `seq:u64` (big-endian) followed by bytes.
- Replay frames set `flags & 0x01`.

A client replays from `from_seq` or the last `last_n` bytes, then switches to
live data. On reconnect it sends the last sequence it saw and the `boot_id`.
If `boot_id` differs, the client resets its view and replays from the oldest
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

1. The bridge dials the relay with TLS and sends `HELLO` containing the device
   id, device token, protocol version and ring stats.
2. The relay validates the token and rejects duplicate device ids.
3. A client connects, sends `ATTACH` with a client token, device id and mode
   (`rw` or `ro`).
4. The relay checks the ACL and the device allowlist. Unknown device ids return
   `not_found` (a typo fails fast); a device without a connected bridge returns
   `offline`; a device with an active client returns `busy`.
5. The relay drives `REPLAY_REQ`, forwards the bridge's replay `DATA` frames,
   then sends `STREAM_START` to the client and switches to live forwarding.

## Write lease

Only one client may write at a time. `rw` acquires a write lease with an
expiry. The lease is renewed by activity and renewed or dropped explicitly:

- expiry produces `lease_expired`;
- an ACL without an explicit mode is read-only;
- a revoked lease downgrades the attachment to read-only with a visible marker;
- `STREAM_STOP` is ordered before the next client's `STREAM_START`, so a
  detaching writer cannot interleave with its successor.

Fan-out to multiple clients is not implemented:
`limits.max_clients_per_device` must be 1.

## Queueing and liveness

Control frames use a separate queue that is never dropped. `DATA` frames are
dropped oldest-first inside `limits.client_queue_bytes`, and the relay reports
the lost byte count with `GAP`.

Heartbeats run every `heartbeat_s`; a peer that misses
`heartbeat_timeout_s` is disconnected. The bridge reconnects with exponential
backoff between `min_delay_ms` and `max_delay_ms`. The ring keeps reading the
port while disconnected, so history survives an outage.

## Security

- TLS is mandatory. Bridges and clients verify the relay certificate or pin a
  CA with `relay.ca_file`.
- Tokens are per-device and per-client, stored plaintext in `tokens.toml` with
  mode `0600`. The relay warns when the file is group/other readable.
- `insecure` exists for testing only and is logged as a warning.
- Audit events are metadata-only (device, client, action, result) and are
  written when `log.audit = true`.
- A read-only attach cannot be re-shared as a writable bridge device.

## Local integration

`attach` runs the same session hub as a local client. It creates the history
ring, log, control API and raw console. Therefore `send`, `tail`, `status`,
`ctl` and the raw console behave identically for local and remote sessions.

Gap, serial-status and relay-error markers are written into the session log and
the raw console. A revoked lease or a bridge restart produces a visible marker
rather than silent truncation.

## Configuration

`relay.toml.example`, `tokens.toml.example` and `ttypal-bridge.toml.example`
describe the supported keys. Important groups:

```toml
# relay.toml
[server]
listen = ":7443"
cert_file = "/etc/ttypal/server.crt"
key_file = "/etc/ttypal/server.key"

[limits]
max_connections = 64
max_frame = 65536
client_queue_bytes = 262144
max_clients_per_device = 1

[log]
audit = true
file = "/var/log/ttypal/relay.log"
```

```toml
# ttypal-bridge.toml
[relay]
url = "tls://relay.example:7443"
token = "..."
device_id = "tester-01/sv15"
ca_file = "/etc/ttypal/ca.crt"

[serial]
port = "COM5"
baud = 1500000

[buffer]
history_bytes = 8388608

[reconnect]
min_delay_ms = 500
max_delay_ms = 30000
heartbeat_s = 5
heartbeat_timeout_s = 15
```

`--diagnose` resolves the config, lists serial ports and auto-selection without
connecting, and exits non-zero when the configuration is unusable.

## Testing

- `internal/protocol` — frame round-trip, size limits, partial reads
- `internal/ringbuf` — wraparound, lost-byte accounting, snapshot ranges
- `internal/link` — fake-relay TLS handshake, heartbeat, reconnect
- `internal/relay` — token/ACL, lease, replay, queue drop and GAP
- `internal/bridge` — replay/live stream, TX, STATUS
- `internal/remote` — attach, reconnect resume, read-only downgrade

Hardware verification (actual serial ports and a relay) is tracked in
[manual-test-cases.md](manual-test-cases.md).

## Known limitations

- One client per device; no fan-out.
- Sustained 1.5 Mbaud transfers on FTDI VCP hosts can lose bytes. The ring and
  `GAP` markers make the loss visible; use an adapter with a larger FIFO or a
  different transport for lossless sustained capture.
- Windows binaries are not Authenticode-signed yet.
