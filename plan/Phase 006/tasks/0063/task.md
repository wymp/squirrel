# 0063 - Offline copy from any computer

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0039 - Backup-target capability](<../../../Phase 007/tasks/0039/task.md>)

## Goal
An owner with no squirrel unit at home can still make an offline copy: plug a USB drive into any computer and copy a
repository onto it with plain restic.

## Steps
- The target issues a time-limited **read** access for one repository (rest-server allows reading for append-only
  accounts).
- The dashboard shows the commands: `restic init --copy-chunker-params --from-repo …` once, then `restic copy`, so
  later copies only transfer what changed.
- Remind the owner when the copy is overdue ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).

## Done when
A second copy from a laptop transfers only what changed, and the USB drive can be restored from on its own with the
recovery-kit password.
