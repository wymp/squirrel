# 0003 - Spike: choose the image builder

**Status:** Decided (S30, accepted 2026-12-27); the proof of concept boots on hardware with 0009  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Decide how the squirrel image is built (open question O2). Since S22, the image is stock Raspberry Pi OS Lite with
squirrel's packages ([0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../../../Phase 002/tasks/0067/task.md>)) preinstalled and nothing else changed, so the builder only has to add packages and a
first-boot hook.

## Options
- **`rpi-image-gen`** (Raspberry Pi's newer official tool for custom images, with SBOM support).
- **`pi-gen`** (the tool that builds Raspberry Pi OS itself).
- **Stock Raspberry Pi OS Lite** plus a first-boot installer.

## Criteria
The result must match stock Raspberry Pi OS plus `apt install squirrel` (S22). One 64-bit image for Pi 3/4/5; reproducible builds in CI; easy to add packages and files; a clean first-boot hook for
identity generation ([0010 - Unit identity on first boot](<../../../Phase 002/tasks/0010/task.md>)); compatibility with Raspberry Pi Imager's custom repositories ([0055 - Release process and distribution](<../../../Phase 010/tasks/0055/task.md>)).

## Done when
A decision with reasoning is recorded in [`docs/decisions.md`](<../../../../docs/decisions.md>), and a proof-of-concept image boots on a Pi 3 and a Pi 4.

## Outcome (2026-12-27)
None of the three: the published Raspberry Pi OS Lite image with squirrel installed in a chroot (decision S30). It is
"stock plus `apt install squirrel`" by construction, tracking upstream is a download, and the base's first-boot steps
are untouched. The build is `scripts/build-image.sh`; see [0009](<../../../Phase 002/tasks/0009/task.md>).
