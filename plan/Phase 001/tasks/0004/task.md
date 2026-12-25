# 0004 - Spike: relaying a target through the hub

**Status:** In progress (design proven and decided, [result](RESULT.md); Pi 3 throughput waits for hardware)  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Prove S08: a target with no port forwarding keeps a tunnel open to the owner's hub, and the hub relays to the
target's rest-server at `/targets/<target ID>/`, both for the hub's own restic and for a restic client elsewhere on
the internet (open question O3).

## Options
- A WebSocket tunnel over the hub's existing HTTPS port (for example chisel or wstunnel, proxied by Caddy).
- WireGuard with the hub as server (needs a UDP port forwarded at the hub).

## Measure
Throughput and CPU use on a Pi 3 at both ends; reconnection after network drops; authentication and revocation per
target; that relayed clients still authenticate to rest-server end to end; behaviour behind a typical home router.

## Done when
A decision recorded in [`docs/decisions.md`](<../../../../docs/decisions.md>) (S08 accepted or replaced), with a
working configuration.
