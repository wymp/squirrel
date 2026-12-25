# 0022 - Mount safety

**Status:** Not started  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>)

## Goal
S07, invariants 1 and 2: nothing ever treats a missing drive as an empty folder.

## Steps
- Hard dependencies on the mount (`RequiresMountsFor=/srv/squirrel/data`) for Syncthing and the backup and
  maintenance jobs.
- Marker checks before use.
- LVM: never activate the volume with a drive missing; a mirror runs degraded only after the owner confirms (S28).
- A dashboard alert and a notification when the drive is missing.
- Never create Syncthing folders or repositories on the SD card when the drive is absent.

## Done when
Unplugging a drive (the only one, or one of a pool) on a running hub stops Syncthing and backups, raises an alert, and no deletions spread to other
devices.
