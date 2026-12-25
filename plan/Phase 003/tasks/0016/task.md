# 0016 - Setup wizard

**Status:** Not started  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0015 - Setup network and captive portal](<../0015/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
The phone-friendly wizard from the vision's setup flows.

## Steps in the wizard
1. Welcome: show the unit ID.
2. Set the admin password.
3. Choose the capabilities: sync hub, backup target, or both (S01).
4. Network: Wi-Fi scan and choice with password, or Ethernet detected.
5. Drive: prepare a new one or adopt an existing one ([0020 - Prepare a new drive](<../../../Phase 004/tasks/0020/task.md>), [0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)).
6. **Hub:** public hostname (DuckDNS name and token, or own domain with the CNAME instructions). Also show which local
   address and port to forward, so the owner has it later.
7. **Target only:** the owner's hub address and a pairing code ([0040 - Pairing a hub with a target](<../../../Phase 007/tasks/0040/task.md>)), or skip to run without a hub (LAN only).
8. Summary, then apply and restart.

## Done when
Each capability combination can be set up end to end from a phone, writing only to the configuration document.
