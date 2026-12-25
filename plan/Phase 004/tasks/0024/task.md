# 0024 - Storage status and time-to-full

**Status:** Not started  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>)

## Goal
Owners see how full the pool is and roughly when it will fill.

## Steps
Used and free space, growth rate (from history), SMART health per drive. A time-to-full estimate that accounts for a local
repository needing about 2.1 GB per GB of files. Alerts at thresholds ([0045 - Notifications](<../../../Phase 008/tasks/0045/task.md>)).

## Done when
The dashboard shows the estimate, and it matches a manual calculation on a test unit.
