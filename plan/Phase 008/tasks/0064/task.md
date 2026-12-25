# 0064 - Metrics endpoint

**Status:** Not started  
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
