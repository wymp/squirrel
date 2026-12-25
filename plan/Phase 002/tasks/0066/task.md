# 0066 - Unit key, provisioning tool and unit card

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0007 - Manager project skeleton and a Pi 3 memory check](<../../../Phase 001/tasks/0007/task.md>)

## Goal
Implement S25: every unit's secrets come from one unit key, made by `squirrel-provision` for factory and self-built
units alike, and the owner gets them on a card.

## Steps
1. **Bundle format** (versioned): unit ID, unit key, Syncthing certificate and key, format version.
2. **Key derivation:** HKDF-SHA256 from the unit key, one versioned label each, for the setup code (a WPA2
   passphrase from an unambiguous alphabet), the drive-encryption key, the admin recovery token and the
   configuration-backup key. Published test vectors.
3. **Encodings:** the unit key as grouped Crockford base32 with a check character; QR codes for joining the setup
   network (`WIFI:` string) and for the unit key.
4. **`squirrel-provision`** (Go, Linux, macOS and Windows): write a bundle to a mounted boot partition and produce the
   card; a batch mode for factories; regenerate a card from a unit key. It writes secrets nowhere else.
5. **The unit card:** a PDF for home printers and a label-printer layout. Outside: unit ID, setup code and its QR
   code, Syncthing device ID. Inside: the unit key and what it's for.
6. **Hooks** for the rest of the system: first-boot import ([0010 - Unit identity on first boot](<../0010/task.md>)), the wizard's unit-key check before
   encrypting a drive ([0020 - Prepare a new drive](<../../../Phase 004/tasks/0020/task.md>)), rotation ([0047 - Passwords, secrets and the recovery kit](<../../../Phase 008/tasks/0047/task.md>)), and restoring a replacement unit from the card
   ([0046 - Configuration backup and unit replacement](<../../../Phase 008/tasks/0046/task.md>)).

## Done when
An SD card flashed on a laptop and provisioned there boots into a unit whose setup network, Syncthing device ID and
drive key match its printed card, and the boot partition no longer holds any secret.
