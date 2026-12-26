# 0064 - Metrics endpoint

**Status:** In progress (the endpoint, token and most metrics built; SMART, Syncthing and time-to-full left)  
**Phase:** Phase 008 - Operations  
**Depends on:** [0035 - Backup scheduler and runner](<../../../Phase 006/tasks/0035/task.md>)

## Goal
S19: owners who run their own monitoring can scrape every unit.

## Steps
`/metrics` in Prometheus format, behind a token: system (disk, CPU, memory, temperature), drive health (SMART),
Syncthing (hubs), and backups (last success per set and target, per restic client on a target, repository sizes,
check results, time-to-full). Document every metric name.

## Done when
A Prometheus-compatible scraper (or VictoriaMetrics' vmagent) collects the metrics from a hub and a target, and a
backup failure shows up in them.

## Progress (2026-12-26)
- **`/metrics`** (`internal/metrics`, no client library: the text format is written directly). Off until the owner
  turns it on in Settings → Notifications, which makes a random bearer token (in the manager's secrets) and shows it
  with the address; **New token** replaces it, **Turn off** removes it. Off answers 404, a wrong or missing token
  401 (constant-time comparison). It's served through Caddy like the dashboard, so the public address works too.
- **Metrics** (every one in [docs/metrics.md](../../../../docs/metrics.md)): the unit (version, roles), reconcilers
  failing, the owner's problems by kind, the system (uptime, load, memory, temperature), storage (prepared,
  mounted, size, free, each drive present, mirror and its sync, a replacement), updates (restart needed, last check,
  errors, a rollback), a hub's backups (last success, last run's result and added bytes, per set and destination),
  and a target's sources (newest snapshot, snapshots, repository size, last check, last maintenance). They come from
  the alerts' sources, so the two never disagree.
- **Verified:** unit tests (every family on a constructed hub+target, label escaping, each family declared once, a
  plain unit) and web tests (off, on, wrong and missing tokens, a new token, off again, login needed to change it);
  `test/apt-e2e.sh` turns it on in the dashboard and scrapes it through Caddy with the token (the unit, storage,
  system and reconcile metrics), and is refused without it.
- **Left:** SMART health and time-to-full (with 0020/0024), Syncthing's folder and device states (hubs), and the
  "done when" with a real scraper.
