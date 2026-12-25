# 0019 - Deliver the setup code and unit card to self-builders

**Status:** Not started  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0010 - Unit identity on first boot](<../../../Phase 002/tasks/0010/task.md>), [0066 - Unit key, provisioning tool and unit card](<../../../Phase 002/tasks/0066/task.md>)

## Goal
S25 settles O5: pre-made units ship with a printed card ([0052 - Factory provisioning and unit labels](<../../../Phase 010/tasks/0052/task.md>)), and self-builders run
`squirrel-provision` on their flashed card. This task covers the rest.

## Steps
- **No bundle on first boot:** the generated card (PDF) and setup code (plain text) on the boot partition, with a
  README explaining them and telling the owner to delete the files once the card is stored.
- **Installed onto an existing Raspberry Pi OS** ([0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../../../Phase 002/tasks/0067/task.md>)): the installer prints the setup code, and the
  wizard offers the card for download.
- Never ship an open setup network: a neighbour could otherwise set up the unit first.
- User docs for each path.

## Done when
Each path is documented and tested on a self-built unit.
