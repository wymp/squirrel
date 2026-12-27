# 0047 - Passwords, secrets and the recovery kit

**Status:** In progress (the recovery kit, its reminder, the password reset and source passwords built; the unit key left)  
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

## Progress (2026-12-26)
- **Settings → Recovery kit**, a page made to print (the dashboard's chrome and buttons are hidden in print; no
  script, which the dashboard's CSP forbids anyway): the unit ID and date; what the unit card is for (the unit key
  opens the drive, per [docs/recovery.md](../../../../docs/recovery.md); the setup code resets the admin password);
  and for each target the hub backs up to, the repository, its account and password, the repository password, and
  the restic commands (`RESTIC_REPOSITORY` with the credentials escaped, `restic snapshots`, `restic restore`). A
  relayed target's repository is given at its own `.local` address, since the hub's tunnel isn't there when the hub
  is gone. A target's own page notes that its sources hold their passwords. The unit key itself isn't on it: the
  manager never sees it (S25), and the card has it.
- **"I've kept it"** records the date and the destinations the kit had (`recovery_kit` in the configuration). Until
  then, and again once a target is added, the owner is reminded: a "Keep your recovery kit" problem in the
  dashboard and notifications.
- **Admin recovery:** the setup code resets the admin password (task 0018).
- **Verified:** web tests (the page's contents, credential escaping, a relayed target, keeping it), and alert tests
  (no targets, never kept, kept, a target added after).
- **Rotation, what's built:** changing the admin password ends every other session. A computer backing up to a
  target can get a new rest-server password from its page on the target (**Give it a new password**, for settings
  that leaked): the reconciler rewrites rest-server's accounts at once and the old settings stop working, while the
  repository password stays, so its backups and the kit still open them. The source records when
  (`password_changed`).
- **Not rotated, on purpose:** the tunnel keys (targets pin the hub's host key; revoking and pairing again replaces
  them), a hub's account on a target (pairing again), and the owner's own tokens (DuckDNS, ntfy, email), which they
  change at the service and paste in. The Syncthing API key never leaves the unit (Caddy adds it).
- **Left:** rotating the unit key (a new card, re-keyed drives; decided 2026-12-27: the helper writes the new card to the boot
  partition, as first boot does, and removes it once the owner confirms they printed it), and the "done when" (a full
  restore with only the kit and restic).
