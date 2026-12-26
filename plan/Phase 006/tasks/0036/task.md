# 0036 - Hub and target on one unit

**Status:** In progress (the unit backs itself up to its own target; space warnings are left)  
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

## Progress (2026-12-26)
- **The unit's own source:** while a unit is both a hub and a target, the configuration has an implied source,
  `this-unit` (a reserved ID), kind hub: rest-server serves it an account and the target reconciler creates its
  repository like any other source's (`config.Document.ServedSources`/`KeptSources`), and maintenance keeps it. Turning
  either capability off removes the account and the destination; the repository stays (nothing is deleted).
- **The hub's side:** the backup job gets a destination "This unit", `rest:http://127.0.0.1:8085/this-unit/`, with
  the source's secrets (the target reconciler runs first and makes them): local, through rest-server, so the same
  append-only rules apply as for any source.
- **Dashboard:** the hub's Targets list says the unit keeps its own backups (and that a copy on the same unit isn't
  enough on its own); the source has a page with its maintenance, and can't be revoked.
- **Verified:** unit tests (the implied source and reserved ID, the destination appearing once the secrets exist and
  going with the capability, the pages); `test/apt-e2e.sh`: on a hub that's also a target, "Back up now" backs a
  Syncthing folder up to its own target with no setup, and maintenance prunes that repository.
- **Left:** space warnings with the time-to-full estimate (0024).
