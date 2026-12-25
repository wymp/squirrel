# 0007 - Manager project skeleton and a Pi 3 memory check

**Status:** In progress (skeleton done; the Pi 3 measurement waits for hardware)  
**Phase:** Phase 001 - Foundations and spikes

## Goal
The language is decided: Go (S24, resolving O1). Set up the manager's project and confirm it fits the smallest
supported unit.

## Steps
- The Go module and layout from [0001 - Initialize the repository](<../0001/task.md>), with formatting, `go vet`, a linter, tests and a dev server.
- A minimal web app with a reconciler loop, cross-compiled for arm64.
- Measure its memory and start-up time on a Pi 3 (1 GB) alongside Syncthing and a running restic backup.

## Done when
The skeleton builds and tests in CI, and the Pi 3 measurement is recorded here (expected: tens of megabytes).

## Progress (2026-12-25)
- `cmd/squirrel-manager`: HTTP server with `GET /healthz` (version and each reconciler's latest result) and the
  reconciler runner from `internal/reconcile` (runs at start, on trigger and on an interval; isolates failures and
  panics). Builds for linux/arm64 as a ~6 MB static binary.
- Left: measure memory and start-up on a Pi 3 alongside Syncthing and a restic backup.
