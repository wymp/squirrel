# 0033 - Retention policies

**Status:** In progress (presets and custom policies are in the configuration and the dashboard; applying them on targets is 0042)  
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
- **Left:** sending each set's policy to its targets and applying it there (0040, 0042), a custom-policy editor, and
  the "done when" test on simulated history (with 0042).
