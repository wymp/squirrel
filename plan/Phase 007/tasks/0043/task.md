# 0043 - Manage targets from the hub

**Status:** In progress (built; a hub with real targets is the check)  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0042 - Repository maintenance on targets](<../0042/task.md>)

## Steps
List every target the hub backs up to, with health, storage and last backup; choose which sets go to each; schedules
and bandwidth windows; time-to-full per target.

## Done when
Every setting a hub-to-target backup needs can be changed from the hub.

## Progress (2026-12-26)
- **Already there from earlier tasks:** the Backups page lists every target (relayed ones with their tunnel's
  state), with adding, pairing and removing; the overview (0028) shows each set's last backup to each target; one
  daily time for every backup run.
- **A target's page** (`/backups/targets/<id>`, and `this-unit` for a hub that's also a target): each set with its
  last complete backup there and a failed latest run, as checkboxes. Sets taken off go into the target's `skip` list
  (`config.DestSettings`); a set added later goes to every target until the owner takes it off. The runner leaves
  skipped pairs out, and so do the alerts and the overview.
- **An upload limit** per target, typed in Mbit/s and kept as KiB/s (restic's `--limit-upload`). It applies whenever
  a backup to that target runs. Time-of-day bandwidth windows aren't built: the daily run is at night, so one limit
  covers the case of a shared connection.
- **Each target's space** (`internal/target/status.go`, `watch.go`): a target answers
  `<repository URL>.squirrel-status`, for an active source giving its own rest-server account and password, with its
  unit ID and its 0024 estimate (size, free, growth, when it fills). It works wherever the repository does: Caddy
  routes `/restic/*/.squirrel-status` to the manager for a target with a public address, and a relayed target's
  tunnel now reaches a front in the manager (`127.0.0.1:8086`) that answers the status and passes everything else to
  rest-server. Another rest-server answers 404, shown as "doesn't report its space".
- **On the hub**, a watcher asks every target every half hour and soon after the configuration changes, keeping the
  last answer while a target can't be reached. The target's page and the overview show each target's space, and a
  `target-space:<id>` alert fires at 90% used or under 30 days to full (the same thresholds as the unit's own).
- **Verified:** unit tests (the runner skipping sets and limiting uploads with real restic; the status through the
  front with the right, wrong, other and revoked accounts; another rest-server; the watcher keeping the last answer;
  the pages; the alerts), Caddy's routing checked with the real binary, and the e2e (the target's page, its settings
  in the configuration, the overview, and the relayed target's status through the tunnel).
- **Left:** the "done when" on a hub with real targets.
