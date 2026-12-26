# 0025 - Replace or upgrade a drive, and move adopted data into the pool

**Status:** In progress (replacing and upgrading drives built, in [0058](<../0058/task.md>); moving adopted data waits on 0021)  
**Phase:** Phase 004 - Storage  
**Depends on:** [0058 - Add drives to the pool](<../0058/task.md>), [0021 - Adopt an existing drive](<../0021/task.md>), [0022 - Mount safety](<../0022/task.md>)

## Goal
Change drives without changing anything users or devices see (S28).

## Steps
- **Replace or upgrade:** add the new drive to the pool ([0058 - Add drives to the pool](<../0058/task.md>)), move the old drive's data onto it online
  (`pvmove`), remove the old drive from the volume group, and grow the filesystem if there's new space. Sync and
  backups keep running.
- **Move an adopted drive's data into the pool:** with a new drive in the pool, pause sync and backups, copy
  (`rsync -aHAX`), verify, switch Syncthing folders to the new paths, resume. Keep the old drive untouched until the
  owner confirms; it can then be wiped and added to the pool.

## Done when
On a test hub, a drive upgrade completes while Syncthing and backups keep running, and an adopted drive's data moves
into the pool without Syncthing re-transferring anything.

## Progress (2026-12-26)
- **Replace or upgrade:** built with the pool (task 0058's progress has the details): a linear pool's drive is moved
  off with `pvmove` under systemd and the volume grows into a bigger new drive; a mirror half is replaced through a
  third copy, or rebuilt when it's already gone; everything stays up throughout. Verified in unit tests and
  `test/apt-e2e.sh` (with Syncthing running).
- **Left:** moving an adopted drive's data into the pool (needs 0021, which the author's migration doesn't use), and
  the "done when" run on a test hub.
