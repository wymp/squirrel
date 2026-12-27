# 0013 - Baseline hardening

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0011 - Configuration document and reconciler framework](<../0011/task.md>), [0012 - Privileged helper](<../0012/task.md>)

## Steps
- **Firewall per mode** (architecture §5):
  - setup mode: the access point and the wizard only;
  - hub: 443 plus Syncthing's 22000 (TCP and UDP);
  - backup target only: nothing inbound from the internet; 443 on the LAN;
  - both: as a hub, with rest-server behind Caddy.
- The firewall lives in **squirrel's own nftables table**, so rules an owner adds elsewhere keep working (S22).
  **No default-deny** (the author, 2026-12-27): the table governs only squirrel's own ports, which mode opens
  what, and leaves every other port as the owner has it.
- **SSH on by default** (the author, 2026-12-27): the image ships with it on, and setup (the wizard, and Settings
  later) makes adding an authorized key for the owner's login user easy. squirrel doesn't otherwise change sshd.
- Automatic updates and restarts are [0014](<../0014/task.md>).

## Done when
A port scan of each mode shows squirrel's ports open or closed as that mode expects, and a port the owner opened for
their own service still open.
