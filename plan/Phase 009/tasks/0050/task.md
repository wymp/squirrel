# 0050 - Migration guide

**Status:** Not started  
**Phase:** Phase 009 - Migration support  
**Depends on:** [0049 - Import an existing Syncthing identity](<../0049/task.md>), [0044 - Seed a target from an existing copy](<../../../Phase 007/tasks/0044/task.md>)

## Goal
A step-by-step guide for moving from a hand-built Syncthing hub (plus snapshot backups, plus an off-site mirror) to a
squirrel hub+target and an off-site target.

## Content
- **Drives:** wipe into an encrypted pool and copy the files back from another full copy (the usual path, and the
  author's), or adopt as they are ([0021](<../../../Phase 004/tasks/0021/task.md>)).
- Import the identity ([0049 - Import an existing Syncthing identity](<../0049/task.md>)).
- Define backup sets.
- **Targets:** fill them on the hub's LAN before moving them to their sites, or seed from an old mirror
  ([0044 - Seed a target from an existing copy](<../../../Phase 007/tasks/0044/task.md>)).
- Restore-test before retiring the old backups.
- Keep the old SD card as a fallback.

## Done when
The guide has been followed for at least one real migration (the author's), and corrected from that experience.
