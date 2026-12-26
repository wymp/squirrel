# 0039 - Backup-target capability

**Status:** In progress (rest-server, sources and the dashboard work; the wizard, hub pairing and sizes are left)  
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

## Progress (2026-12-25)
- **Service:** `squirrel-rest-server.service` runs the bundled rest-server as `squirrel-restic`:
  `--append-only --private-repos`, repositories in `/srv/squirrel/data/restic/<source ID>/`, listening on
  `127.0.0.1:8085`; Caddy serves it at `/restic/` on the LAN name and the public name. Its accounts file is the
  manager's, in `/var/lib/squirrel/restic-auth/` (setgid `squirrel-restic`); `systemctl reload` rereads it (rest-server
  rereads on SIGHUP), through the helper's new `service.reload`. An empty file lets no one in.
- **Configuration:** `target.sources` in the document: ID (the account and directory, from the owner's label plus a
  random suffix), name, kind (client or hub), created, revoked. Each source's rest-server password and repository
  password are manager secrets; the target holds the repository password (S04).
- **Reconciler** (`internal/target`): on a backup target, gives sources their secrets, writes the accounts (keeping
  each bcrypt hash that still matches, so the file only changes when an account does), starts or reloads
  rest-server, and creates each new source's repository *through rest-server with the source's own account*, so the
  files belong to rest-server's user and the manager never touches the drive. It records each source's snapshot
  count and last backup for the dashboard. Off: stops rest-server; repositories stay.
- **Dashboard:** Backups (on a target): each source's last backup and snapshot count; **Add a computer** (S18) makes
  the source and shows how to connect: the CA certificate for the `.local` name (Caddy serves it at
  `/squirrel-ca.crt`), a downloadable restic settings file (public URL with the outside port first if there is one,
  the LAN URL otherwise), a test command and a daily systemd timer. **Revoke** locks the source out at once and keeps
  its repository.
- **Verified:** unit tests (accounts file idempotence, the capability off, the pages, the settings file's URLs);
  against the real rest-server and restic (`SQUIRREL_RESTIC=… SQUIRREL_REST_SERVER=… go test ./internal/target`):
  repositories created through rest-server, a client's backup counted, a revoked source refused with its
  repository kept; `test/apt-e2e.sh`: a computer added in the dashboard follows the page's own instructions and backs
  up with plain restic through Caddy over HTTPS, can't forget its snapshots, and is locked out when revoked.
- **With 0042:** each source's size on the drive and its client retention are on the dashboard (maintenance measures
  them; repositories are now group-accessible for it).
- **Left:** the wizard's target setup (0016); hubs as sources through pairing (0040); a relayed target (0041); the
  drive's free space on the dashboard (with storage, 0020); the drive guard (0022).
