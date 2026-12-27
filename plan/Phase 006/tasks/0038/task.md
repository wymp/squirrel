# 0038 - Copies to a removable drive

**Status:** In progress (built and checked in containers; a real USB drive is the check left)  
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

## Progress (2026-12-26)
- **Where it runs:** on a backup target, from **Backups → Offline copy** (`/backups/copy`). It copies every
  repository the target keeps (every source's, revoked ones too, and the hub's own on a hub+target);
  choosing sets wasn't needed, since a copy is a whole repository and later copies are incremental.
- **The drive** (`internal/storage/copy.go`, helper op `copy.prepare`): erasing it needs the unit key's last
  characters, as for pool drives. LUKS2 with the unit's drive key and the label `squirrel-copy-<unit>`, ext4 inside,
  a `restic/` directory owned by `squirrel-maint`. The storage list shows it as a copy drive, never as one to add to
  the pool. The page remembers each copy drive's last copy, so an owner rotating two drives sees which is older.
- **The copy** (`internal/offcopy`, `squirrel-copy.service`, `squirrel-manager copy`): it requires
  `squirrel-copy-drive.service`, whose `squirrel-helper copy-attach` opens the drive named in the job and mounts it
  (a unit of its own: the copy's `PrivateDevices=` closes the devices even to its `+` commands); `restic copy
  --from-repo` copies each repository (`init --copy-chunker-params` the first time); when the copy stops, the drive unit is no longer needed
  (`StopWhenUnneeded=`) and its `copy-detach` unmounts and closes it, whatever happened. A drive that can't be opened
  is recorded as a failed copy. Status per repository, with its snapshot count on the drive, in
  `/var/lib/squirrel/copy/status.json`. An update waits for a running copy.
- **Reminders:** alert `copy` when the last copy failed, or 30 days after the last good one.
- **Checked:** with real restic, a second copy only adds the new snapshots and the copy opens on its own with the
  source's password (`TestCopyReal`, `TestRunJobReal`); `test/apt-e2e.sh` prepares a loop device from the page,
  copies twice, checks the drive is locked after each, and reads the hub's snapshots off it with the unit key.
  [docs/recovery.md](../../../../docs/recovery.md) says how to open a copy drive on another computer.
- **Left:** a real USB drive on a Pi (its speed, and unplugging it mid-copy).
