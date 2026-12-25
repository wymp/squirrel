# 0045 - Notifications

**Status:** Not started  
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
