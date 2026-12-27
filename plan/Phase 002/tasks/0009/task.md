# 0009 - Build the squirrel image

**Status:** Not started  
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
