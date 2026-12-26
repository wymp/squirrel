# 0020 - Prepare a new drive

**Status:** In progress (preparing a drive works end to end in containers; SMART health and the hardware run are left)  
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

## Progress (2026-12-26)
- **`internal/storage`** (run by squirrel-helper as root): lists drives with `lsblk` and classifies each: empty, has
  data (offered, with what's on it), in use (mounted, or holding an open LUKS or LVM volume: never offered), the
  system's own (the SD card), or already in the pool (by its LUKS UUID).
- **Preparing** (`storage.prepare`, exclusive): `wipefs`, `cryptsetup luksFormat` (LUKS2, labelled
  `squirrel-<unit ID>`), open, `pvcreate`, `vgcreate squirrel`, `lvcreate data` on all of it, `mkfs.ext4 -m 0`. It
  mounts the volume privately, writes the marker (`.squirrel-volume`: unit ID, volume ID, creation time; not the
  capabilities, which change), and **moves what's already in `/srv/squirrel/data` onto it** (`cp -a`, with the
  services that use it stopped), so folders and repositories made before there was a drive carry on. It records the
  pool in `/var/lib/squirrel/identity/storage.json`, then starts `squirrel-storage.service`, which mounts it, and the
  services again. A failure before the record is written closes the drive again, so it can be prepared afresh. It
  refuses a drive that isn't listed as preparable, a second pool (adding drives is 0058), and a data directory that
  already has something mounted on it.
- **Proof of the card:** the helper asks for the unit key's last 4 characters (constant-time compare, redacted in the
  audit log) before erasing anything (S25).
- **Dashboard:** Settings → **Storage** shows the pool (drives, connected or missing, free space) or offers the
  preparable drives with an explicit "Erase everything on it" and the key's characters; the wizard has the same as its
  drive step (0016).
- **In containers:** with no udev, the helper sets `DM_DISABLE_UDEV=1`, so device-mapper and LVM make their own device
  nodes. A drop-in (`SQUIRREL_STORAGE_ALLOW_LOOP=1`) offers loop devices, for tests.
- **Mount namespaces:** the helper runs in a namespace of its own (`PrivateTmp`), so it never mounts the volume for the
  system itself (systemd does, through `squirrel-storage.service`), and it reads the system's mounts from
  `/proc/1/mountinfo` and the volume through `/proc/1/root`: a container's root isn't a shared mount, so new mounts don't reach service namespaces there.
- **Verified:** unit tests (classification from a real-looking `lsblk` tree including a host disk with an open LUKS
  volume, the exact commands, refusals, rollback, the key check through the helper, the dashboard pages);
  `test/apt-e2e.sh` prepares a loop device through the dashboard: a wrong key is refused, the drive is LUKS2, the
  volume is mounted with the Syncthing folder and repositories moved onto it, and the repository checks out.
- **Left:** SMART health and SMR warnings (`smartctl`), the "done when" run on a Pi with a real drive (and its
  restart), and partitions: squirrel uses the whole disk.
