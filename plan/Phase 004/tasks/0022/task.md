# 0022 - Mount safety

**Status:** In progress (the services stop with a drive missing, at boot or while running; alerts work; the hardware run is left)  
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

## Progress (2026-12-26)
- **`squirrel-storage.service`** brings the pool up: it unlocks every drive, activates the volume group only if all
  of them are there (`--activationmode complete`), checks the marker against the recorded unit and volume, and mounts
  it. With a drive missing it fails. It's skipped on a unit with no pool yet (`ConditionPathExists` on the record).
- **Syncthing, rest-server, backups and maintenance `Require` it** (as well as `RequiresMountsFor`): with no pool they
  run as before; with a pool whose drive is missing they don't start at all, so nothing is written to the SD card and
  no folder looks empty. The unit has no `ExecStop`: stopping it stops them and leaves the volume mounted.
- **Alert:** `storage.status` reports missing drives and an unmounted volume; the alerts reconciler raises "Data drive
  offline" after a minute, and the Storage page shows which drive is missing.
- **Verified:** `test/apt-e2e.sh` pulls the drive (detaches the loop device): Syncthing refuses to start, the storage
  service says which drive is missing, nothing appears in the empty data directory; plugged back in, it unlocks and
  everything starts.
- **A drive pulled from a running unit:** the manager's `storage` reconciler runs first in each pass and on its own
  every 30 seconds. If a linear pool's drive is gone, it takes the volume down (`storage.stop`: stop
  `squirrel-storage.service` and so the services, unmount in the system's namespace, deactivate, close the drives),
  rather than leaving the services to fail on their next write. When every drive is back it brings the volume up
  (`storage.start`), and the other reconcilers start their services. A mirror carries on by itself (0058).
- **Left:** a hot-pull test (a loop device can't be detached while it's open, so the e2e pulls drives with the volume
  down; the reconciler's logic has unit tests), a udev rule to notice at once instead of within 30 seconds, and the
  "done when" run on hardware.
