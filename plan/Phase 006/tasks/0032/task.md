# 0032 - Backup sets

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0031 - restic on the hub](<../0031/task.md>), [0029 - Syncthing on the hub](<../../../Phase 005/tasks/0029/task.md>)

## Goal
S05: what gets backed up, as named sets with derived exclusions.

## Steps
- Default: one set per Syncthing folder (`.stfolder` as the marker).
- Path sets inside folders, with their own retention.
- **Most-specific match:** every path belongs to the most specific matching set, and each set's exclusions are computed
  from the sets inside it.
- A dashboard editor that shows the resulting coverage, so nothing falls through the cracks.

## Done when
A hub with nested sets backs up every file exactly once per repository (verified with `restic ls` across sets).
