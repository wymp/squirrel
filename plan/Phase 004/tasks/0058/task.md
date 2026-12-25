# 0058 - Add drives to the pool

**Status:** Not started  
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
