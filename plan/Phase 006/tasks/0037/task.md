# 0037 - Restore

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0035 - Backup scheduler and runner](<../0035/task.md>)

## Goal
Owners can get files back without a command line.

## Steps
Browse snapshots by set, date and path; restore files or folders to a restore folder (inside a Syncthing folder if
the owner wants it synced back); download single files. Writing over live files needs an explicit choice.

## Done when
A deleted folder is restored from the hub's own target and from an off-site target through the dashboard.
