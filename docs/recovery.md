Opening a squirrel drive on another computer
============================================================================

Every drive squirrel prepares is encrypted (decision S26) with a key made from the **unit key**, the 28 characters
inside the unit's card. If the unit dies, its drive opens on any Linux computer with that card. Nothing on the drive
is lost when the Raspberry Pi or its SD card is.

You need:

- a Linux computer with `cryptsetup` and `lvm2` (on Debian or Ubuntu: `sudo apt install cryptsetup lvm2`);
- `squirrel-provision`, from the [releases](https://github.com/wymp/squirrel/releases) or the `squirrel` package;
- the unit's card.

Plug the drive in and find its name (for example `/dev/sdb`) with `lsblk`: it's the drive of the right size whose
`FSTYPE` is `crypto_LUKS`. Then:

```sh
# Type the unit key when asked, then press Ctrl-D. The key goes straight to cryptsetup, never into a file.
squirrel-provision drive-key | sudo cryptsetup open --key-file=- /dev/sdb squirrel-drive
sudo vgchange --activate y squirrel
sudo mkdir -p /mnt/squirrel
sudo mount -o ro /dev/squirrel/data /mnt/squirrel
```

The unit's data is in `/mnt/squirrel`: Syncthing folders under `sync/`, backup repositories under `restic/` (each opens
with restic and its own repository password, shown on the source's page in the dashboard and kept by the hub that
backs up there). The `ro` option keeps this a read-only look; leave it out to change things.

When you're done:

```sh
sudo umount /mnt/squirrel
sudo vgchange --activate n squirrel
sudo cryptsetup close squirrel-drive
```

**A pool of several drives** (S28) needs all of them: open each with the same key under its own name
(`squirrel-drive1`, `squirrel-drive2`, …) before `vgchange`. A mirror opens with one half missing only if you ask
LVM to (`vgchange --activate y --activationmode degraded squirrel`), which is for copying the data off, not for
carrying on.

**Two pools on one computer** (two units' drives) both use the volume-group name `squirrel`: open one at a time.

Opening an offline copy drive
----------------------------------------------------------------------------

A drive made under **Backups → Offline copy** opens with the same unit key, but holds a plain filesystem rather than
a pool:

```sh
squirrel-provision drive-key | sudo cryptsetup open --key-file=- /dev/sdb squirrel-copy
sudo mkdir -p /mnt/copy
sudo mount -o ro /dev/mapper/squirrel-copy /mnt/copy
```

Each repository is under `/mnt/copy/restic/<source>` and opens with restic and the same password as the repository
it was copied from (for example `restic -r /mnt/copy/restic/this-unit snapshots`). Close it with
`sudo umount /mnt/copy && sudo cryptsetup close squirrel-copy`.
