# 0020 - Prepare a new drive

**Status:** Not started  
**Phase:** Phase 004 - Storage  
**Depends on:** [0012 - Privileged helper](<../../../Phase 002/tasks/0012/task.md>), [0066 - Unit key, provisioning tool and unit card](<../../../Phase 002/tasks/0066/task.md>)

## Steps
- Detect attached drives, show model, size and SMART health; warn about SMR where detectable.
- Check the owner holds the unit card: ask for the unit key's last characters (S25).
- Create the pool (S26, S28): LUKS2 on the whole drive with the derived key ([0023 - Drive encryption](<../0023/task.md>)), an LVM physical
  volume, the unit's volume group, one logical volume.
- Format ext4 **without root-reserved blocks** (`-m 0`; otherwise 5% of the disk is wasted on a data-only volume).
- Unlock and mount at boot at `/srv/squirrel/data`; write the volume marker `.squirrel-volume` (unit ID, volume ID,
  capabilities).
- Create the layout from architecture §6.

## Done when
A blank drive becomes a ready, encrypted, marked data volume through the wizard, with an explicit confirmation before
erasing, and it comes back unattended after a restart.
