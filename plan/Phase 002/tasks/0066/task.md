# 0066 - Unit key, provisioning tool and unit card

**Status:** In progress (steps 1–5 done; step 6 hooks land with their tasks)  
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

## Progress (2026-12-25)
- **Done:** steps 1–5. Code: `internal/unitkey` (key, encoding with a 12-bit check, HKDF derivations with pinned test
  vectors cross-checked against Python), `internal/identity` (unit IDs), `internal/stidentity` (Ed25519 Syncthing
  identities and device IDs, tested against a certificate made by Syncthing v2.2.0), `internal/provision` (bundle,
  boot-partition handoff, first boot), `internal/card` (printable HTML with inline SVG QR codes, and text),
  `cmd/squirrel-provision` (`write`, `card`, `drive-key`), `squirrel-helper firstboot`.
- **The card is HTML, not PDF:** self-contained and printable from any browser (or saved as PDF), with no PDF library
  to depend on. A label-printer layout waits for factory work (0052).
- **Verified end to end:** a provisioned bundle, imported by `squirrel-helper firstboot`, gives Syncthing v2.2.0 an
  identity whose device ID matches the card; the card's unit key, through `squirrel-provision drive-key`, opens a
  LUKS2 Adiantum volume formatted with the derived drive key; the boot partition holds no secret afterwards.
- **Left (step 6):** the wizard's unit-key check (0020), rotation (0047), restoring a replacement unit (0046), and
  running `firstboot` from a systemd unit in the image (0010, 0009).


## Progress (2026-12-27)
- **Standalone downloads:** `make provision-dist` builds `squirrel-provision` for Linux, macOS and Windows (amd64 and
  arm64), each archive with the license and a README (`packaging/provision/README.txt`), and `SHA256SUMS`. The
  release workflow signs `SHA256SUMS` with the CI subkey, checks the signature against the repository's keys, and
  attaches it all to the release, so a factory or self-builder needn't install the `squirrel` package (which would set
  their computer up as a unit).
