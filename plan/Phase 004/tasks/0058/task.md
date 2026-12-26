# 0058 - Add drives to the pool

**Status:** In progress (space and mirror work in containers; replacing a drive, SMART and the hardware run are left)  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>), [0022 - Mount safety](<../0022/task.md>)

## Goal
S28: owners grow a unit's storage by adding drives to its pool.

## Steps
- Detect a new drive; check its SMART health; warn about power (a second drive needs its own supply or a powered hub).
- Ask: **more space** (linear; say plainly that losing any drive then loses the pool, and backups are the
  protection) or **protect against a drive failure** (an LVM RAID1 mirror; the new drive must be at least as big).
- Encrypt it (S26), add it to the volume group, grow the logical volume and the filesystem online.
- Convert a linear volume to a mirror later, when a suitable drive is added.
- Show each drive's role and health in the dashboard.

## Done when
On a test unit, a second drive adds space online, a third turns the volume into a mirror, and pulling one half of the
mirror alerts without losing data.

**History:**
- 2026-12-25: moved from the backlog ("Hubs with more than one data drive"); pooling replaces one folder per drive.

## Progress (2026-12-26)
- **`storage.add`** (exclusive; the unit key's last characters again, since it erases a drive): the drive is
  encrypted with the same key, made a physical volume and added to the volume group, then:
  - **More space:** the volume grows onto the new drive only (`lvextend … <its PV>`), and the filesystem grows
    online with `resize2fs`, run in the system's mount namespace (`nsenter -t 1 -m`) where the volume is mounted;
    from the helper's own namespace resize2fs would take it for unmounted. Nothing stops.
  - **Mirror:** `lvconvert --type raid1 --mirrors 1` with the copy on the new drive, which must hold the whole volume
    (checked before erasing it). It syncs in the background; the Storage page shows how far.
  - **One extent per drive is kept free** (the first drive's volume is created one extent short, and each added
    drive keeps one): converting to RAID1 needs an extent beside the data for its metadata.
  - A mirror isn't grown by adding one drive (refused, with why); a failure after the drive joined takes it back out
    and closes it.
- **Half a mirror missing** (S28): `squirrel-storage.service` still refuses (complete activation only), the Storage
  page offers **Start without it** behind a confirmation, and `storage.allow-degraded` records the permission and
  restarts the pool with `--activationmode degraded`. When every drive is back, it refreshes the volume (the mirror
  catches up) and the permission ends. A linear pool never runs with a drive missing.
- **Alerts:** "A data drive is missing" while a mirror runs on one drive; "Data drive offline" when the volume is
  down.
- **Verified:** unit tests (the exact commands for space and mirror, the size check, refusals, rollback, degraded
  start and recovery, the dashboard); `test/apt-e2e.sh`: a second loop device adds space with Syncthing running, a
  third makes a mirror that syncs, and with that half pulled nothing starts until the owner agrees, then the data is
  there on one drive.
- **Left:** replacing a failed or old drive (`pvmove`, `vgreduce --removemissing`, `lvconvert --repair`), noticing a
  drive pulled while running (0022), SMART health and the power warning on real hardware, and the "done when" run.
