# 0041 - Relaying a target through the hub

**Status:** Not started  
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

