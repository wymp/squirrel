# 0032 - Backup sets

**Status:** In progress (sets work end to end; the coverage view is left)  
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

## Progress (2026-12-25)
- **`internal/backup`:** `Set` (ID, name, directory, optional marker such as `.stfolder`, retention) and `Plan`,
  which checks the sets (absolute, distinct directories; valid policies) and gives each one its exclusions: the
  directories of the sets directly inside it, so every path belongs to the most specific set. Exclusions become
  anchored restic patterns with glob characters escaped (a folder named `[2024] *` means only itself). Snapshots are
  tagged `squirrel-set:<id>` and taken with the unit ID as their host.
- **Verified** (`SQUIRREL_RESTIC=… go test ./internal/backup`): nested sets (a folder, a path set in it, another in
  that, an oddly named one, and a sibling whose name starts like another's) back up every file exactly once per
  repository, checked with `restic ls` over all the sets' snapshots.
- **Configuration and dashboard (with 0035):** a set per Syncthing folder (from Syncthing's API, `.stfolder` as the
  marker; a folder can be skipped), path sets the owner adds on the Backups page, and the list of sets with their
  folders and policies. Overlapping sets (two on one directory) are refused.
- **Left:** a coverage view in the editor (which set each part of a folder belongs to), picking a path from the
  folder's tree rather than typing it.
