# 0047 - Passwords, secrets and the recovery kit

**Status:** Not started  
**Phase:** Phase 008 - Operations  
**Depends on:** [0031 - restic on the hub](<../../../Phase 006/tasks/0031/task.md>), [0018 - Recovery and factory reset](<../../../Phase 003/tasks/0018/task.md>)

## Steps
- Change the admin password and rotate internal secrets.
- A printable **recovery kit**: the unit card (S25), admin recovery steps, and every restic repository password.
- **Rotate the unit key:** a new card, re-keyed drives ([0023](<../../../Phase 004/tasks/0023/task.md>)) and
  configuration backup; the Syncthing identity is unchanged.
- Warn until the owner confirms they've stored it.

## Done when
A full restore of a repository is possible using only the recovery kit and a computer with restic.
