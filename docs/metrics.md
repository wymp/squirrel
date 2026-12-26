# Metrics

A unit serves its state at `/metrics` in Prometheus' text format (decision S19), for owners who run their own
monitoring: Prometheus, VictoriaMetrics' vmagent, Grafana Agent and the like.

## Turning it on

Settings → Notifications → **Metrics for your own monitoring** → **Turn on** makes a bearer token and shows it with
the address. Scrape `https://<the unit's address>/metrics` with an `Authorization: Bearer <token>` header. **New
token** replaces it (the old one stops working at once); **Turn off** answers 404 again. Without the right token the
unit answers 401.

A Prometheus job:

```yaml
scrape_configs:
  - job_name: squirrel
    scheme: https
    authorization:
      credentials: <the token>
    static_configs:
      - targets: ["squirrel-1a2b3c4d.local"]
    # The .local name's certificate is the unit's own; trust its CA, or use the public address.
```

## The metrics

Timestamps are Unix seconds; 0 means "never". Labels are given in braces.

### The unit

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_info{version,unit,hub,target}` | gauge | Always 1: the unit's version, ID and roles (`hub` and `target` are `true` or `false`). |
| `squirrel_reconcile_passes_total` | counter | Reconcile passes since the manager started. |
| `squirrel_reconciler_failing{reconciler}` | gauge | 1 when a reconciler's last pass failed (Syncthing, Caddy, storage, backups...). |
| `squirrel_problems{kind}` | gauge | The problems the unit reports to its owner, as in the dashboard, counted by kind (`backup`, `overdue`, `storage`, `updates`, `reconciler`...). |

### The system

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_system_uptime_seconds` | gauge | How long the system has been up. |
| `squirrel_system_load{period}` | gauge | The load average over `1m`, `5m` and `15m`. |
| `squirrel_system_memory_bytes{kind}` | gauge | Memory, `total` and `available`. |
| `squirrel_system_temperature_celsius` | gauge | The SoC's temperature. |

### Storage

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_storage_prepared` | gauge | 1 when the unit has a data pool. The rest of this section appears only then. |
| `squirrel_storage_mounted` | gauge | 1 when the data volume is up. 0 means Syncthing, backups and the backup target are stopped. |
| `squirrel_storage_size_bytes` | gauge | The data volume's size. |
| `squirrel_storage_free_bytes` | gauge | Space left on it. |
| `squirrel_storage_drive_present{drive,uuid}` | gauge | 1 for each pool drive that's connected, 0 for one that's missing. `drive` is its model and serial. |
| `squirrel_storage_mirror{degraded}` | gauge | 1 when the pool is a mirror; `degraded="true"` while it runs on one drive. |
| `squirrel_storage_mirror_synced_ratio` | gauge | How much of the mirror's copy is up to date (1 when whole). Only for a mirror. |
| `squirrel_storage_replacing` | gauge | 1 while a drive is being replaced. |
| `squirrel_storage_growth_bytes_per_day` | gauge | How fast the data volume has filled over the last 30 days (negative when it shrank). Appears once there are a few days of history. |
| `squirrel_storage_full_timestamp_seconds` | gauge | Roughly when the data volume fills at that rate, as a Unix time. Absent when it isn't filling, or won't for ten years. |

### HTTPS

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_https_certificate_expiry_timestamp_seconds` | gauge | When the public name's certificate runs out, as a Unix time. Caddy renews it with a third of its lifetime left, so a value that keeps getting closer means renewals are failing. Absent without a public name. |

### Updates

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_reboot_required` | gauge | 1 when an installed update needs a restart. |
| `squirrel_updates_last_check_timestamp_seconds` | gauge | When the package lists last updated successfully. |
| `squirrel_updates_last_run_errors` | gauge | Errors in unattended-upgrades' latest run. |
| `squirrel_rollback_timestamp_seconds{from,to}` | gauge | When a squirrel release was last rolled back, from which version to which. Absent if none ever was. |

### A hub's backups

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_backup_last_success_timestamp_seconds{set,destination}` | gauge | When each set last backed up completely to each destination (among the latest 500 runs). |
| `squirrel_backup_last_run_ok{set,destination}` | gauge | 1 when that pair's latest run made a complete snapshot; 0 if it failed, was refused or was incomplete. |
| `squirrel_backup_last_run_added_bytes{set,destination}` | gauge | New data that run stored, after deduplication and compression. |

### A target

| Metric | Type | Meaning |
|---|---|---|
| `squirrel_target_source_last_snapshot_timestamp_seconds{source}` | gauge | The newest snapshot of each source backing up here. |
| `squirrel_target_source_snapshots{source}` | gauge | Snapshots in each source's repository. |
| `squirrel_target_repository_size_bytes{source}` | gauge | Each source's repository on the drive. |
| `squirrel_target_last_check_timestamp_seconds{source}` | gauge | Each repository's last successful check. |
| `squirrel_target_last_maintained_timestamp_seconds{source}` | gauge | When retention and the check last both succeeded for each repository. |

## Example alerts

- A backup failing: `squirrel_backup_last_run_ok == 0`.
- No complete backup in two days: `time() - squirrel_backup_last_success_timestamp_seconds > 2 * 86400`.
- A drive missing: `squirrel_storage_drive_present == 0`.
- Nearly full: `squirrel_storage_free_bytes / squirrel_storage_size_bytes < 0.1`.
- Full within a month: `squirrel_storage_full_timestamp_seconds - time() < 30 * 86400`.
- The certificate not renewing: `squirrel_https_certificate_expiry_timestamp_seconds - time() < 10 * 86400` (for
  90-day certificates; shorter ones need a smaller margin).

Still to come (task 0064): SMART health, Syncthing's folder and device states, and time-to-full.
