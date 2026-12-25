# 0011 - Configuration document and reconciler framework

**Status:** In progress (framework done; reconcilers arrive with their tasks)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0007 - Manager project skeleton and a Pi 3 memory check](<../../../Phase 001/tasks/0007/task.md>)

## Goal
S11: the unit's whole configuration is one versioned, schema-checked document, applied by idempotent reconcilers.

## Requirements
- Lives on the SD card; written atomically; carries a schema version with migrations.
- A reconciler interface: read desired state, inspect actual state, converge, report status. Runs on change and on
  boot; safe to re-run.
- First reconcilers: hostname and identity, network, firewall. Later phases add storage, Syncthing, backups,
  certificates, capabilities, repositories and tunnels.
- Secrets are kept separate from the shareable configuration (needed for [0046 - Configuration backup and unit replacement](<../../../Phase 008/tasks/0046/task.md>)).

## Done when
Changing the document and re-running converges the system, and running twice in a row changes nothing.

## Progress (2026-12-25)
- `internal/config`: the document (schema 1: unit, capabilities, network, update settings), atomic writes,
  a revision per write with stale updates refused, validation (a set-up unit needs a capability), migrations by
  schema version (newer or unknown schemas refused), change subscribers, and a separate secrets store (0600).
- `internal/reconcile`: the runner (at start, on change, on an interval; failures and panics isolated).
- The manager opens the document and triggers a reconcile pass on every change; the helper's `firstboot` publishes
  the unit's public facts (`/var/lib/squirrel/unit.json`) for the unprivileged manager.
- Left: the first real reconcilers (hostname and identity, network, firewall), which need the helper's service
  (0012) and a Pi to test on.

