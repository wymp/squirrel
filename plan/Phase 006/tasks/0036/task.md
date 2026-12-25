# 0036 - Hub and target on one unit

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0035 - Backup scheduler and runner](<../0035/task.md>)

## Goal
A unit with both capabilities (S01) backs its own sets up to its own target, and its target also serves other
sources.

## Steps
- The hub's own repository lives in the target's layout (`restic/<hub's source ID>/`) and is managed like any other
  source's: retention and checks by the target side.
- The hub writes to it locally (no network), but with the same append-only rules as a remote source.
- Space warnings using the time-to-full estimate ([0024 - Storage status and time-to-full](<../../../Phase 004/tasks/0024/task.md>)), counting other sources' repositories.

## Done when
Turning on the target capability on a hub creates its repository and includes it in the schedule; turning it off
asks before deleting anything; another source can back up to the same unit at the same time.
