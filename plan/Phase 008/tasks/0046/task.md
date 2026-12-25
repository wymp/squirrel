# 0046 - Configuration backup and unit replacement

**Status:** Not started  
**Phase:** Phase 008 - Operations  
**Depends on:** [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>), [0043 - Manage targets from the hub](<../../../Phase 007/tasks/0043/task.md>)

## Goal
A dead unit can be replaced: each unit's configuration is backed up to the owner's other units (a hub to its targets, a
target to the hub it relays through) and is restorable onto a new unit.

## Steps
Back up the configuration document and the unit's secrets (including the Syncthing identity), encrypted with its
configuration-backup key (S25). Replacing a unit: provision a new SD card with the old unit card (same unit key and
ID), then "restore from backup" in the wizard fetches and decrypts the configuration from another unit.

## Done when
A test hub is rebuilt on a fresh SD card from its target's copy and resumes service.
