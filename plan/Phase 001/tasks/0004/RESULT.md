# Spike 0004 result: relaying a target through the hub (2026-12-25)

**Verdict: S08's design works; run the tunnel inside squirrel's own Go code, not as chisel.** A target with no inbound
access keeps an SSH-over-WebSocket tunnel (chisel 1.13.1) open to the hub through Caddy's HTTPS port. The hub
exposes it at `/targets/<id>/`, and restic clients anywhere back up through it, with rest-server authenticating
them end to end. Chisel itself has two behaviours that rule it out as a component (below). Tested in containers on
a dev laptop; the Pi 3 measurements are still to do. Configuration in [`spike/`](spike/).

## Setup

Two networks: an "internet" (the hub's Caddy, the hub's chisel server, a restic client) and the target's LAN
(rest-server 0.15.0 with `--append-only --private-repos`, unreachable from the hub). The target's chisel client sits
on both and dials out to `wss://hub/tunnel/` through Caddy, pinning the hub's SSH key fingerprint and trusting the
hub's certificate. The hub's Caddy proxies `/targets/t1/` to the tunnel's listener.

## Results

| Check | Result |
|---|---|
| Tunnel through Caddy's HTTPS port at a path (`/tunnel/`), fingerprint pinned | Connects in under a millisecond on the LAN |
| restic 0.20.0 init, backup and restore through `https://hub/targets/t1/<user>/` | Works; restored file identical |
| rest-server authentication end to end (`--private-repos`) | The laptop's account can't reach the hub's repository (401) |
| Append-only through the relay | Deleting a snapshot is refused (403); history intact |
| Throughput, 300 MB of random data (x86, no network limits) | Relay 1.72 s vs direct on the target's LAN 1.68 s: the relay adds almost nothing. **Pi 3 numbers still needed** |
| Target cut off for 45 s, then reconnected | The hub answers 502 immediately during the outage; the tunnel recovers on its own within 33 s (`--max-retry-interval 30s`) |
| Revoking a target: edit chisel's auth file | **Not applied**: the file wasn't reloaded; the session and reconnects continued until the server restarted |
| An empty auth file (`{}`) | **Authentication silently disabled**: an anonymous client opened a tunnel |

## Why not chisel as-is

- **An empty user list means no authentication.** A hub whose last target is removed would accept anyone's tunnel.
  Squirrel could work around it with a permanent placeholder user, but a fail-open default in a security boundary
  is a bad foundation.
- **Revocation needs a restart,** and chisel has no way to close one user's session.
- **One more binary** to package and update (S23), configured through files the manager would have to rewrite.

## Recommendation (O3)

Build the tunnel into squirrel (manager or helper) in Go, with chisel's proven design and nothing more:
- **SSH over WebSocket** through Caddy's existing HTTPS port (`golang.org/x/crypto/ssh` over a WebSocket
  connection): no extra port forward at the hub, which WireGuard would need.
- **Per-target SSH keys** made at pairing (task 0040); the hub accepts only keys in its configuration (empty means
  nobody), and closes a target's session the moment it's revoked.
- **The target pins the hub's host key** from pairing, as chisel's fingerprint does.
- **Each target gets a hub-local listener** (a Unix socket or loopback port) that Caddy proxies at
  `/targets/<id>/`; the hub's own backups use the same path.
- **Reconnect with capped exponential backoff** (30 s cap was fine) and SSH keepalives (25 s).

## Other findings

- **restic retries a failing backend for minutes** (the outage probe hung until killed). The backup runner (task
  0035) must check that a target is reachable before a run (a quick request for the repository's `config`), bound
  each run's time, and report "target unreachable" instead of a hang.
- **The hub sees rest-server's credentials** in the relayed HTTP (restic's data stays encrypted). Acceptable, since
  a target has one owner and the hub is theirs (S17). Running rest-server with TLS on the target would hide them too,
  if ever needed.

## Reproducing

`spike/setup.sh` (makes credentials, 300 MB of test data, and starts the stack); the checks are in this task's
history (restic through `rest:https://<user>:<pass>@hub.test/targets/t1/<user>/` from the `remote-client` service).
