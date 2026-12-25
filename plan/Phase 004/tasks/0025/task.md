# 0025 - Replace or upgrade a drive, and move adopted data into the pool

**Status:** Not started  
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
