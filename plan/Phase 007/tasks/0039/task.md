# 0039 - Backup-target capability

**Status:** Not started  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0020 - Prepare a new drive](<../../../Phase 004/tasks/0020/task.md>), [0016 - Setup wizard](<../../../Phase 003/tasks/0016/task.md>)

## Goal
A unit with the backup-target capability stores backups for its owner's sources (S04, S17, S20).

## Steps
- `rest-server --append-only --private-repos` on the data drive, one repository per source at
  `restic/<source ID>/`, each source with its own account.
- Reached on the LAN, at the unit's public name if it has one, or relayed through the owner's hub ([0041 - Relaying a target through the hub](<../0041/task.md>)).
- No Syncthing unless the unit is also a hub.
- The target's dashboard: storage, sources, last backup and size per source.

## Done when
A target set up through the wizard serves append-only repositories to two sources: each reaches only its own,
adding snapshots works, and delete or forget requests are refused.
