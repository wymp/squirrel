# 0045 - Notifications

**Status:** In progress (the framework, three channels, and the backup, drive and update events work; SMART, nearly-full and MQTT left)  
**Phase:** Phase 008 - Operations  
**Depends on:** [0035 - Backup scheduler and runner](<../../../Phase 006/tasks/0035/task.md>)

## Goal
S14: owners hear about problems without watching the dashboard.

## Events
- backup failed or overdue;
- drive missing, failing (SMART) or nearly full (time-to-full);
- target unreachable;
- a source (hub set or restic client) stopped backing up;
- certificate or dynamic-DNS failure;
- updates applied;
- removable copy overdue.

## Channels
Email, ntfy push, webhooks, and optional Home Assistant (webhook or MQTT). Every alert has a stable key, so it updates
in place and clears when resolved.

## Done when
Each event can be triggered on a test unit and arrives on every configured channel.

## Progress (2026-12-26)
- **Derived, not raised** (`internal/alerts`): each reconcile pass works out the current problems, each with a stable
  key, from what the unit already records; the `notify.Tracker` sends a new problem once (after a grace period for
  conditions that come and go), again daily while it lasts, and "resolved" when it clears, and keeps its state in the
  manager's directory so a restart repeats nothing. Undelivered messages are retried on the next pass.
- **Events so far:** a hub's backup failed, was refused (with what to do) or was incomplete; backups overdue (no
  complete backup of a set to a target for 36 hours); a source that stopped backing up to this target (3 days); a
  repository the target can't reach; maintenance problems (a failed check); a shrunk backup (S07's target-side flag);
  any reconciler failing for an hour (which covers the certificate and dynamic DNS through Caddy's, and Syncthing).
- **Channels** (`internal/notify`): ntfy (topic URL, optional token; high priority for problems), webhook (JSON:
  unit, key, status, title, message, time; Home Assistant's webhook trigger takes it as it is), email (SMTP, STARTTLS
  or TLS from the start on 465; the password is sent only over TLS). Settings → Notifications, with **Send a test**
  and the problems as they stand; the overview shows them too.
- **Verified:** unit tests (the tracker's once/grace/daily/resolved/retry/restart behaviour, each channel against a
  local server, every rule on a constructed unit, the settings page refusing header injection); `test/apt-e2e.sh`: a
  webhook set up in the dashboard receives the test message.
- **Drive and update events (2026-12-26):** a data drive missing (the volume down, or a mirror on one drive), from
  storage (0022, 0058); updates not checked for 7 days, failing to install, or a release rolled back (0014).
- **Left:** SMART and nearly-full drive events (0020, 0024), removable copy overdue (0038), MQTT for Home Assistant
  (the webhook covers it for now), and the "done when" on a test unit.
