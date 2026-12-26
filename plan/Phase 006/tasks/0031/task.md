# 0031 - restic on the hub

**Status:** Done  
**Phase:** Phase 006 - Backups  
**Depends on:** [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>), [0012 - Privileged helper](<../../../Phase 002/tasks/0012/task.md>)

## Steps
- Bundle a pinned restic version.
- Create repositories, and generate their passwords on the hub.
- Store the passwords on the hub; each is also sent to the target that holds the repository (S04), and goes into the owner's recovery kit ([0047 - Passwords, secrets and the recovery kit](<../../../Phase 008/tasks/0047/task.md>)).

## Done when
The hub can create a repository on its own drive and on a test rest-server, and both pass `restic check`.

## Progress (2026-12-25)
- **Bundled:** `squirrel-restic` (restic 0.20.0, verified against its signed checksums) in `/usr/libexec/squirrel/`.
- **`internal/restic`:** init, exists, backup (restic's JSON summary), snapshots, forget with a set's tags and a
  time-based policy (S06; yearly forever is restic's `unlimited`), check with a data subset, stats, and a quick
  reachability check before runs (spike 0004: restic otherwise retries a dead backend for minutes).
  - **Secrets stay off command lines:** the repository password goes through an inherited pipe
    (`RESTIC_PASSWORD_FILE=/dev/fd/3`), rest-server credentials through the environment; restic gets a minimal
    environment, not the caller's.
  - **Exit codes become errors** the runner can act on: no repository (10), locked (11), wrong password (12), some
    files unreadable (3, the snapshot exists).
  - `forget` refuses to run without a set's tags, so one set's policy never touches another's snapshots.
  - `NewPassword` makes a repository password (256 bits).
- **Verified:** unit tests with a stand-in binary (arguments, environment, password channel, exit codes); against
  the real restic and rest-server (`SQUIRREL_RESTIC=… SQUIRREL_REST_SERVER=… go test ./internal/restic`): a
  repository on the drive and one on an append-only, private-repos rest-server, both backed up and passing
  `restic check` (all data read); a wrong password recognised; another account refused; forget through rest-server
  refused with the snapshots intact; a dead target reported unreachable in seconds.
- **Where the rest lands:** the hub stores each repository's password in its secrets and sends it to the target at
  pairing (0040); the recovery kit lists them (0047); the runner (0035) drives backups.
