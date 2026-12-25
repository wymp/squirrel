# 0038 - Copies to a removable drive

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0036 - Hub and target on one unit](<../0036/task.md>)

## Goal
An offline copy at home (S04): plug a USB drive into the hub and copy the history to it.

## Steps
Create the removable repository with the same chunking settings as the source (`restic init
--copy-chunker-params`), so copies are incremental. Copy with `restic copy`, optionally only selected sets. Remind the
owner when the copy is overdue ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).

## Done when
A second copy only transfers what changed since the first, and the drive can be restored from on its own.
