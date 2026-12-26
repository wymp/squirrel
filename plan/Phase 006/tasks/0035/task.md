# 0035 - Backup scheduler and runner

**Status:** In progress (the runner works; the service, schedule and dashboard are next)  
**Phase:** Phase 006 - Backups  
**Depends on:** [0033 - Retention policies](<../0033/task.md>), [0034 - Backup safety guards](<../0034/task.md>)

## Steps
- A schedule per repository (default daily).
- Independent runs per set per repository; locking so runs never overlap.
- Resource limits (nice, ionice) so sync and the dashboard stay responsive on a Pi 3.
- Run history with logs.

## Done when
A week of scheduled runs on a test hub completes with history visible in the dashboard.

## From spike 0004
restic retries a failing backend for minutes. Check that a target is reachable before each run, bound each run's
time, and report "target unreachable" rather than hanging ([result](<../../../Phase 001/tasks/0004/RESULT.md>)).

## Progress (2026-12-25)
- **`internal/backup.Runner`:** each set to each destination, independently (one failing never stops the others);
  before each, a quick reachability check (spike 0004), creating the repository if it isn't there, and the guards;
  each run bounded (12 hours by default). Results (snapshot, files, bytes, data added, refused, error, incomplete,
  override) go to a JSON-lines history.
- **Verified** against the real restic, including an unreachable destination reported in seconds while the others
  complete.
- **Left:** the backup service (its own user with read access to the folders, nice and idle I/O), the schedule, the
  configuration (destinations, sets, policies) and the dashboard's history.
