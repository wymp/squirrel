# 0009 - Build the squirrel image

**Status:** In progress (the build, its checks and the workflow exist; the first image is built by CI, then booted on a Pi 3 and a Pi 4)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0003 - Spike: choose the image builder](<../../../Phase 001/tasks/0003/task.md>), [0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../0067/task.md>)

## Goal
CI produces a versioned 64-bit image for Pi 3/4/5: stock Raspberry Pi OS Lite with squirrel's packages from the apt
repository preinstalled and nothing else changed (S22), built with the tool chosen in [0003 - Spike: choose the image builder](<../../../Phase 001/tasks/0003/task.md>).

## Steps (the author, 2026-12-27)
- The image is the easy path for most owners. A GitHub workflow rebuilds it whenever Raspberry Pi publishes a new
  Raspberry Pi OS Lite, so it tracks upstream, as well as on squirrel's tagged releases.
- Raspberry Pi Imager's own customisation (user, SSH, Wi-Fi, locale) must keep working on it: leave the base's
  first-boot mechanism untouched, and check it with the current Imager. Offering an Imager repository JSON on Pages,
  so squirrel appears in Imager's list, may be the friendliest way.
- SSH on by default (0013).

## Done when
A tagged commit produces a downloadable, checksummed image that boots into setup mode (with or without a provisioning
bundle, [0066 - Unit key, provisioning tool and unit card](<../0066/task.md>)).

## Progress (2026-12-27)
- **Builder (S30, closing spike 0003):** `scripts/build-image.sh` takes the newest Raspberry Pi OS Lite (64-bit) from
  Imager's list, verifies it, grows the root partition by 768 MB, runs `install.sh` in a chroot (nothing starts:
  `policy-rc.d`), turns SSH on, and refuses to finish if the image holds an identity, a card or new SSH host keys, or
  if any of squirrel's units isn't enabled. It writes `squirrel-<version>-raspios-<date>-arm64.img.xz`, its
  `.sha256`, and `image.json` (sizes, checksums, the base's `init_format` and devices).
- **The package enables its units without a running systemd** (postinst), which a chroot install needs; before, an
  image would have had squirrel installed but off.
- **`test/image-smoke.sh`** boots the image's root filesystem in a container and checks the first boot: the unit's own
  identity and card, the manager and helper, the firewall table, SSH on.
- Under qemu-user (building on amd64) the first boot makes the identity and card, but systemd can't set up sandboxed
  services (exit 226/243, journald's too), so the smoke test is for the native arm64 runner; the workflow's dry run
  (`dry_run`: squirrel from the commit, nothing published) runs it.
- **`.github/workflows/image.yml`** (by hand until the first image boots on hardware, then daily; on an arm64 runner): builds when the base or squirrel's stable
  version moved, smoke-tests, publishes the release `image-<version>-<base date>` (never "latest"), and republishes
  Pages, whose `imager.json` offers the newest image to Raspberry Pi Imager (`rpi-imager --repo
  https://wymp.github.io/squirrel/imager.json`, or the repository setting in Imager's options). The package release
  workflow now ignores `image-*` releases.
- Built locally (under qemu) from the 2026-12-24 base: 3.9 GB uncompressed, 731 MB compressed (the stock image is
  556 MB).
- **Left, on hardware:** boot it on a Pi 3 and a Pi 4, with and without Imager's settings (user, SSH key, Wi-Fi), and
  with a provisioning bundle on the boot partition. Check that cloud-init's hostname (Imager sets one) and squirrel's
  rename agree: if cloud-init sets the name after squirrel's first boot, the unit keeps the owner's name and the
  `.local` alias (0010) publishes the card's.
