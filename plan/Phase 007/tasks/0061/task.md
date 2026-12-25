# 0061 - Back up restic clients to a target

**Status:** Not started  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0039 - Backup-target capability](<../0039/task.md>), [0042 - Repository maintenance on targets](<../0042/task.md>)

## Goal
S18: any computer running restic backs up to a target, with no squirrel software on it.

## Steps
- **Add a computer** on the target (or on the owner's hub, for a relayed target): creates the client's repository,
  password and rest-server account.
- Show a ready-to-use connection: an environment file (`RESTIC_REPOSITORY`, `RESTIC_PASSWORD`, REST credentials) and
  example schedules for Linux (systemd timer), macOS (launchd) and Windows (Task Scheduler), plus a suggested exclude
  list.
- Track each client's last snapshot, flag a sudden shrink, and alert when it stops backing up ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).
- Retention per client, set on the target ([0042 - Repository maintenance on targets](<../0042/task.md>)). Revoke disables access and keeps the repository until the owner
  deletes it.
- The password goes into the target's recovery kit ([0047 - Passwords, secrets and the recovery kit](<../../../Phase 008/tasks/0047/task.md>)).

## Done when
A Linux laptop and a Windows or macOS machine back up through the target's instructions alone, one of them through a
relayed target, and restores work from the target's dashboard.
