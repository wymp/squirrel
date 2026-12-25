# 0010 - Unit identity on first boot

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0009 - Build the squirrel image](<../0009/task.md>), [0066 - Unit key, provisioning tool and unit card](<../0066/task.md>)

## Goal
Each unit becomes unique on first boot (S12, S25). Images never ship shared secrets.

## Steps
- If the boot partition holds a provisioning bundle, move it into root-only storage and erase it from the boot
  partition.
- If not, generate a bundle with the same code as `squirrel-provision`, and write the unit card (PDF) and the setup
  code (plain text) to the boot partition for the owner ([0019 - Deliver the setup code and unit card to self-builders](<../../../Phase 003/tasks/0019/task.md>)).
- Set the hostname and mDNS name (`squirrel-xxxxxxxx.local`) from the unit ID; regenerate SSH host keys; create
  internal API keys.
- Record identity facts in the configuration document ([0011 - Configuration document and reconciler framework](<../0011/task.md>)).

## Done when
Two units flashed from the same image have different IDs, keys and Syncthing device IDs; a provisioned unit matches
its card; no secret remains on the boot partition after an import.
