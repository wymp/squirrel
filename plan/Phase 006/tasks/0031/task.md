# 0031 - restic on the hub

**Status:** Not started  
**Phase:** Phase 006 - Backups  
**Depends on:** [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>), [0012 - Privileged helper](<../../../Phase 002/tasks/0012/task.md>)

## Steps
- Bundle a pinned restic version.
- Create repositories, and generate their passwords on the hub.
- Store the passwords on the hub; each is also sent to the target that holds the repository (S04), and goes into the owner's recovery kit ([0047 - Passwords, secrets and the recovery kit](<../../../Phase 008/tasks/0047/task.md>)).

## Done when
The hub can create a repository on its own drive and on a test rest-server, and both pass `restic check`.
