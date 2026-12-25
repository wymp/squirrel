# 0033 - Retention policies

**Status:** Not started  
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
