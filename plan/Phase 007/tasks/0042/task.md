# 0042 - Repository maintenance on targets

**Status:** Not started  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0041 - Relaying a target through the hub](<../0041/task.md>), [0033 - Retention policies](<../../../Phase 006/tasks/0033/task.md>)

## Goal
Targets prune and check the repositories they store, since sources can only append (S04).

## Steps
- Retention (`restic forget --prune`) per source and set: hub sets use the policy the hub sent; restic clients use the
  policy set on the target.
- Periodic integrity checks (`restic check --read-data-subset`, rotating through the data).
- Maintenance runs directly on the drive, never through rest-server, and is locked against a source's backup.
- Results show on the target's dashboard, and are reported to the hubs that back up there.
- The target stores each repository's password (it holds them by design: S04, S17), protected like its other secrets.

## Done when
Retention matches each source's policy, check results show on the target and the hub, and a backup and a prune never
run on the same repository at once.
