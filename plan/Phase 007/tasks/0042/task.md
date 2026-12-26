# 0042 - Repository maintenance on targets

**Status:** In progress (retention, pruning, checks and the target's dashboard work; reporting to hubs is left)  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0041 - Relaying a target through the hub](<../0041/task.md>), [0033 - Retention policies](<../../../Phase 006/tasks/0033/task.md>)

## Goal
Targets prune and check the repositories they store, since sources can only append (S04).

## Steps
- Retention (`restic forget --prune`) per source and set: hub sets use the policy the hub sent; restic clients use the
  policy set on the target.
- Periodic integrity checks (`restic check --read-data-subset`, rotating through the data).
- Maintenance runs directly on the drive, never through rest-server, and is locked against a source's backup.
- Results show on the target's dashboard, and are reported to the hubs that back up there.
- The target stores each repository's password (it holds them by design: S04, S17), protected like its other secrets.

## Done when
Retention matches each source's policy, check results show on the target and the hub, and a backup and a prune never
run on the same repository at once.

## Progress (2026-12-25)
- **Service:** `squirrel-maintenance.service` runs `squirrel-manager maintain` as its own user, `squirrel-maint`, in
  rest-server's group: rest-server now makes repositories group-accessible (`--group-accessible-repos`, umask 0007),
  so maintenance can prune them and what it writes stays readable to rest-server. The job, with every repository's
  password, is in a directory only `squirrel-maint`'s group (and the manager) can read, and is inaccessible to
  rest-server's unit: the account facing the network never holds a password. No network, low priority.
- **How a set's policy reaches the target:** each hub snapshot carries its set's policy as a tag
  (`squirrel-keep:daily-14.weekly-8.monthly-24.yearly-all`, next to `squirrel-set:<id>`); the newest valid one decides,
  a set that never sent one gets the default, and snapshots without a set tag get no retention. This replaces sending
  policies at pairing (0040): it works for any way a hub reaches the target, and a policy change arrives with the next
  backup. A restic client's policy is set on the target (Backups → the computer → Keep). Which applies is read from
  the repository, not the source's kind: one with hub sets in it follows them (a hub added by pasting a target's
  settings is a "computer" on the target; the e2e caught that).
- **The floor:** every policy also keeps everything from the last 14 days, so a source that's been taken over can't
  get its history pruned at once by sending a tiny policy. It can still shorten history after 14 days; the author
  decided (2026-12-26) that the floor is enough, with no confirmation step for shorter policies.
- **Runs:** the manager starts a pass daily (Backups → Maintenance, default 04:30) and on **Run maintenance
  now**. Each repository gets `forget` per set (grouped by host and paths, filtered by the set's tag, so a policy
  change doesn't split a set's history), `prune` if anything went, and `check --read-data-subset n/12`, rotating, about
  once a week (a failed or locked attempt retries the next day). **Locks:** only `forget` and `prune` take restic's
  exclusive lock, and only when the dry run (without a lock) says something will go; listing and `check` read without
  a lock (safe here: sources can only append, and maintenance is the only thing that prunes), and a check problem is
  confirmed with the lock before it's reported. So a pass with nothing to remove never holds up a source's backup.
  When it must lock, maintenance waits up to an hour for a backup, a hub's backup up to two hours for maintenance,
  and the computer's timer on the "Add a computer" page uses `--retry-lock 2h`. CI caught the first version, which
  locked on every pass, failing a computer's backup that started at the same moment.
- **Results:** a state file the manager reads: each repository's size on the drive, snapshots, the last check and the
  data it read, what retention removed and each set's policy as applied, and sets whose newest snapshot is far smaller
  than the previous one (S07's target-side flag, by the hub's own guard thresholds). Shown on the Backups page and
  each source's page.
- **Verified:** unit tests (policy tags, the schedule, forced passes surviving until a pass runs, the pages); against
  the real restic on simulated history (`SQUIRREL_RESTIC=… go test ./internal/maintain`): per-set policies, the floor,
  a client's policy, untagged snapshots untouched, a shrunk set flagged, the weekly rotation; `test/apt-e2e.sh`: the
  dashboard's Run maintenance now prunes an old set per its own policy as `squirrel-maint`, and afterwards the whole
  repository passes `check --read-data` through rest-server and takes new backups.
- **Left:** reporting results to the hubs that back up there (with pairing, 0040); alerts on failed checks and shrunk
  sets (0045).
