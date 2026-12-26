# 0034 - Backup safety guards

**Status:** In progress (the guards work; alerts wait on 0045)  
**Phase:** Phase 006 - Backups  
**Depends on:** [0032 - Backup sets](<../0032/task.md>)

## Goal
S07, invariant 3: never back up suspicious input.

## Steps
- Refuse when a set's marker is missing.
- Refuse when the file count or total size dropped by more than a configurable threshold since the set's last
  snapshot.
- Allow an explicit, logged override.
- Never create a snapshot on failure; always alert ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).

## Done when
Simulated missing-marker and mass-deletion cases are refused without creating a snapshot, and alerts fire.

## Progress (2026-12-25)
- **Marker:** a set with a marker (`.stfolder` for a folder set) is refused when it's missing.
- **Shrink:** before each run, the set is measured (files and bytes, skipping nested sets) and compared with its last
  snapshot on that destination: refused if more than 30% smaller in files (and at least 10 files gone) or in bytes
  (and at least 100 MiB gone; files emptied in place keep their count). Configurable.
- **Override:** a run can override the shrink guard for named sets; the result records it and the log says so.
- A refused run makes no snapshot and is recorded as refused, with the reason.
- **Verified** against the real restic: a missing marker and a mass deletion refused with no new snapshot; the
  override then makes one.
- **Left:** alerts (0045) and the override button in the dashboard (with 0035).
