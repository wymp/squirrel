# 0034 - Backup safety guards

**Status:** Not started  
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
