# 0015 - Setup network and captive portal

**Status:** Not started  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0002 - Spike: setup network and captive portal](<../../../Phase 001/tasks/0002/task.md>), [0010 - Unit identity on first boot](<../../../Phase 002/tasks/0010/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
Implement the outcome of [0002 - Spike: setup network and captive portal](<../../../Phase 001/tasks/0002/task.md>): in setup mode the unit broadcasts `squirrel-xxxxxxxx` (WPA2, setup code), and
phones that join see the wizard automatically.

## Done when
On an iPhone and an Android phone, joining the network opens the wizard without typing an address.
