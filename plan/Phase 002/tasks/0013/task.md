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
- **SSH** off by default; a power-user toggle enables key-only SSH, through a drop-in in `sshd_config.d/`.
- Automatic updates and restarts are [0014](<../0014/task.md>).

## Done when
A port scan of each mode shows only the expected ports.
