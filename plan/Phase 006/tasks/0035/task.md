# 0035 - Backup scheduler and runner

**Status:** Not started  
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
