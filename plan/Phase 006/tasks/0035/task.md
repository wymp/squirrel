# 0035 - Backup scheduler and runner

**Status:** In progress (backups run daily and on demand, with history in the dashboard; the week-long run and alerts are left)  
**Phase:** Phase 006 - Backups  
**Depends on:** [0033 - Retention policies](<../0033/task.md>), [0034 - Backup safety guards](<../0034/task.md>)

## Steps
- A schedule per repository (default daily).
- Independent runs per set per repository; locking so runs never overlap.
- Resource limits (nice, ionice) so sync and the dashboard stay responsive on a Pi 3.
- Run history with logs.

## Done when
A week of scheduled runs on a test hub completes with history visible in the dashboard.

## From spike 0004
restic retries a failing backend for minutes. Check that a target is reachable before each run, bound each run's
time, and report "target unreachable" rather than hanging ([result](<../../../Phase 001/tasks/0004/RESULT.md>)).

## Progress (2026-12-25)
- **`internal/backup.Runner`:** each set to each destination, independently (one failing never stops the others);
  before each, a quick reachability check (spike 0004), creating the repository if it isn't there, and the guards;
  each run bounded (12 hours by default). Results (snapshot, files, bytes, data added, refused, error, incomplete,
  override) go to a JSON-lines history.
- **Verified** against the real restic, including an unreachable destination reported in seconds while the others
  complete.
- **Service:** `squirrel-backup.service`, a oneshot running `squirrel-manager backup` as `squirrel-backup`, whose
  only read access to the folders is Syncthing's group (the Syncthing reconciler makes new folders ignore other
  devices' permission bits, so synced files are 0640 and readable; anything unreadable makes the run incomplete, not
  silent). Nice 10, idle I/O, low CPU weight; no capabilities; the unit key, the manager's, Syncthing's and Caddy's
  state are inaccessible to it. systemd never runs it twice at once.
- **The manager's side** (`backup.Reconciler`): builds the job (a set per Syncthing folder, from Syncthing's API,
  plus the owner's path sets; the destinations with their secrets) and writes it into a directory that's setgid to
  the backup service's group; starts the run at the daily time (after a restart, the history shows whether today's
  ran), and on "Back up now". The helper gained `service.start` (no waiting).
- **Configuration:** `backups` in the document: the daily time, destinations (a target's repository URL and account;
  secrets in the manager's store), path sets, and per-folder settings (retention, skip).
- **Dashboard (hub):** the state, the daily time, **Back up now**, the targets (added by pasting the settings a target
  gives out on its "Add a computer" page; until pairing, 0040, that's how a hub joins a target; the target needs a
  public address), the sets with their policies in words, adding a path set, and recent runs: files and new data,
  failures, and refusals with **I've checked: back up anyway** (the override, logged and recorded).
- **Verified:** unit tests (the job, the schedule across a restart and the next day, overrides once); the pages;
  `test/apt-e2e.sh`: a Syncthing folder on the hub is backed up from the dashboard by the unprivileged service to a
  target account, and the run shows on the Backups page.
- **Left:** a week of scheduled runs on a test hub (the "done when"); alerts (0045); a `.local` target (it needs the
  target's CA, which pairing will pin); bandwidth windows (0043).
