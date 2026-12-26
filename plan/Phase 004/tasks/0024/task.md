# 0024 - Storage status and time-to-full

**Status:** In progress (space and the estimate are built; SMART health needs real drives)  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>)

## Goal
Owners see how full the pool is and roughly when it will fill.

## Steps
Used and free space, growth rate (from history), SMART health per drive. A time-to-full estimate that accounts for a local
repository needing about 2.1 GB per GB of files. Alerts at thresholds ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).

## Done when
The dashboard shows the estimate, and it matches a manual calculation on a test unit.

## Progress (2026-12-26)
- **History** (`internal/usage`): the `usage` reconciler samples the data volume (used = size minus the space left
  for data) every 6 hours into `usage.json` in the manager's state. It keeps 120 days, and drops samples from the
  future if the clock is set back.
- **The estimate:** a least-squares line through the used space over the last 30 days, once that spans 3 days with 4
  samples. Under 1 MiB a day counts as not growing, and a date further off than 10 years isn't given. A hub also gets
  "room for about N more files": the free space divided by 2.1 where the unit keeps its own backups (a hub and a
  target), by 1 otherwise. The 2.1 is the files, plus a repository of them with some history.
- **Shown:** on the storage card (Settings, Storage, and the wizard's drive step): "62% used. At the rate it has grown
  lately, 1.2 GiB a day, it fills in about 7 months, around July 2027. Room for about 300 GiB more files, counting
  the backups this unit keeps of them." The reconciler's line on the overview says the same in short.
- **Alert** `storage:space`: 90% used, or full within 30 days at the recent rate (an hour's grace).
- **Metrics:** `squirrel_storage_growth_bytes_per_day` and `squirrel_storage_full_timestamp_seconds`.
- **Tests:** the fit against a hand calculation (2 GiB a day for ten days, 880 GiB free: 440 days), the 30-day
  window, too little history, shrinking and slow growth, the history file, the reconciler, the alert, the card and the
  metrics.

### Left
- **SMART health per drive** needs real drives (USB bridges differ in what they pass through): a helper operation
  running `smartctl -j -H` (with `-d sat` for USB), smartmontools as a dependency, health in the drive table, and an
  alert.
- "Matches a manual calculation on a test unit": on hardware, with real growth.
