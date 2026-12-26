# 0033 - Retention policies

**Status:** In progress (policies are applied on targets; a custom-policy editor is left)  
**Phase:** Phase 006 - Backups  
**Depends on:** [0032 - Backup sets](<../0032/task.md>)

## Goal
S06: time-based retention, per set.

## Steps
Presets: **default** (14 daily, 8 weekly, 24 monthly, yearly forever) and **inbox** (everything within 30 days), plus
custom policies. Never "keep the last N". Send each set's policy to every target it goes to, where it's applied ([0042 - Repository maintenance on targets](<../../../Phase 007/tasks/0042/task.md>)).
Explain in the UI what each policy means for deleted files.

## Done when
Policies apply correctly on a test repository with simulated snapshot history.

## Progress (2026-12-25)
- **Policies:** `config.Retention`: the **default** preset (14 daily, 8 weekly, 24 monthly, yearly forever), **inbox**
  (everything within 30 days) and custom time windows; validation refuses a policy that keeps nothing. `restic.Policy`
  turns them into `forget` options (yearly forever is restic's `unlimited`), and `Forget` only ever acts on one set's
  tag.
- **Dashboard:** each set's policy in words; the path-set form explains what inbox means for deleted files.
- **Applied on targets (0042):** each snapshot carries its set's policy as a tag, and the target applies the newest,
  with a 14-day floor. The "done when" test on simulated history is `internal/maintain`'s TestReal (real restic,
  snapshots backdated with `--time`).
- **Left:** a custom-policy editor in the dashboard (the configuration already takes custom windows).
