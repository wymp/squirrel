# 0041 - Relaying a target through the hub

**Status:** In progress (relaying works end to end in containers; the hardware run, Pi 3 throughput and bandwidth windows are left)  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0004 - Spike: relaying a target through the hub](<../../../Phase 001/tasks/0004/task.md>), [0040 - Pairing a hub with a target](<../0040/task.md>)

## Goal
Implement the outcome of [0004 - Spike: relaying a target through the hub](<../../../Phase 001/tasks/0004/task.md>): a target without a public address keeps an outbound tunnel to the owner's hub,
which relays to it at `/targets/<target ID>/` for the hub's own backups and for restic clients anywhere (S08).

## Steps
Automatic reconnection, health reporting, per-target credentials, and optional bandwidth limits or time windows.

## Done when
A target behind a home router with no port forwarding receives the hub's backups and a remote laptop's backups, and
reconnects after its internet drops.

## From spike 0004
Implement the tunnel as the spike recommends ([result](<../../../Phase 001/tasks/0004/RESULT.md>)): SSH over WebSocket
in squirrel's Go code, per-target keys from pairing (0040), host-key pinning, fail-closed authentication (no keys
means no access), immediate revocation, capped backoff and keepalives, and a hub-local listener per target behind
Caddy.
- **Prototype (2026-12-25):** `internal/tunnel` implements the core (SSH over WebSocket with `golang.org/x/crypto/ssh`
  and `github.com/coder/websocket`), with tests for relaying, failing closed with no keys, unknown keys, a wrong
  host key, immediate revocation and reconnecting. Left: pairing (0040), Caddy routes from the reconciler, the
  hub-local listener as a Unix socket, metrics, and the Pi 3 throughput measurement.

## Progress (2026-12-26)
- **Pairing a target with no public address** (with 0040): the target sends the hub its tunnel key (an SSH public
  key, made on first use and kept in the manager's secrets) in place of a URL. The hub keeps it as a relayed target
  (`backups.relayed`), adds the destination at its own relay (`rest:http://127.0.0.1:8080/targets/<target ID>/restic/<account>/`,
  marked `relay`), and answers with its SSH host key and public address, all sealed with the code. The target keeps
  them as `target.relay` and opens the tunnel to `wss://<the address the owner typed>/tunnel/`.
- **Simpler than the spike's plan:** no hub-local listener and no Caddy routes per target. The manager serves both
  `/tunnel/` and `/targets/` itself (Caddy's catch-all already sends them there, WebSocket included); a request at
  `/targets/<id>/restic/<path>` opens an SSH channel on that target's tunnel to its rest-server (reverse proxy,
  cookies dropped, streaming, 502 when the target isn't connected, 404 outside `restic/`). The relay needs no
  dashboard login (rest-server's accounts protect each repository) and is exempt from the cross-site check.
- **The `relay` reconciler** authorizes exactly the configured targets' keys on a hub (removing the last destination
  for a target drops it, and the tunnel closes at once), and on a target runs the tunnel client, restarting it when
  its settings change. The hub's host key is pinned; its certificate isn't checked.
- **Remote computers of a relayed target** get the hub's public address in their settings file:
  `rest:https://<hub>/targets/<target ID>/restic/<source>/`.
- **Dashboard:** the hub's Targets list shows a relayed target as connected or not; the target's **Pair with a hub**
  card shows its tunnel's state.
- **Verified:** unit tests (tunnel: relaying, failing closed, unknown keys, wrong host key, revocation, reconnecting,
  the relay handler; web: pairing in relay mode through the real handlers, the tunnel coming up, a POST through the
  relay without a login, both pages' status, removal revoking the key); `test/apt-e2e.sh`: the unit pairs with itself
  in relay mode through Caddy, the tunnel comes up, and the hub's backup reaches the target through it.
- **Left:** the "done when" run on hardware behind a real router, the Pi 3 throughput measurement (S08), metrics,
  and optional bandwidth limits or time windows.
