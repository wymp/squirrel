# 0028 - Hub dashboard

**Status:** In progress (built; real data on a test hub is the check)  
**Phase:** Phase 005 - Hub  
**Depends on:** [0027 - Dashboard app and admin login](<../0027/task.md>)

## Goal
The owner's at-a-glance view.

## Content
- **Unit:** health (CPU, temperature, memory, uptime) and storage ([0024 - Storage status and time-to-full](<../../../Phase 004/tasks/0024/task.md>)).
- **Syncthing:** devices, folders and sync state.
- **Backups:** last run per set and repository, next run, failures.
- **Targets:** status and storage, for every target the hub backs up to.
- **Updates.**

## Done when
Every item shows real data on a test hub.

## Progress (2026-12-26)
- **The overview** (`internal/web/overview.go`) shows:
  - **This unit:** its roles and version, with a pending restart; health from `metrics.ReadHealth` (uptime,
    temperature, red at 80 °C, free memory, load and cores); and space from the pool and the 0024 estimate.
  - **Sync**, on a hub, from `syncthing.Client.Summary` (the REST API's devices, connections, device stats, folders
    and each folder's `db/status`): devices connected (connected, last seen, never, paused), and each folder's state
    here (up to date, files waiting, syncing with what's left, scanning, files failing, paused), its size, and how
    many devices it's shared with.
  - **Backups**, on a hub: every set to every target, with the last complete backup and the latest run's result
    (the same pairing as the alerts), the next run, and links to Backups and Get files back.
  - **Backups kept here**, on a target: how many computers and hubs, and the newest backup.
  - **Problems**, as before, and the reconcilers' detail folded away under "What the unit is doing".
- **Robustness:** Syncthing and the helper get 5 seconds; Syncthing not answering shows as such without breaking the
  page.
- **Tests:** web `TestOverview` (every card with stand-ins, and Syncthing down), `TestNextRun`, and syncthing
  `TestSummary` against a fake API. Checked on a phone-sized screen.

### Left
- "Real data on a test hub": the e2e can check the overview once its hub has a folder and a backup (its backup
  step), and the author's Pi.
- Updates: the last check and a pending restart show; the full detail stays on Settings, Updates.
