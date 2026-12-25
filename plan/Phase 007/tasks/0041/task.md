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
