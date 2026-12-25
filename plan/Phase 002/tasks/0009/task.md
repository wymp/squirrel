# 0009 - Build the squirrel image

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0003 - Spike: choose the image builder](<../../../Phase 001/tasks/0003/task.md>), [0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../0067/task.md>)

## Goal
CI produces a versioned 64-bit image for Pi 3/4/5: stock Raspberry Pi OS Lite with squirrel's packages from the apt
repository preinstalled and nothing else changed (S22), built with the tool chosen in [0003 - Spike: choose the image builder](<../../../Phase 001/tasks/0003/task.md>).

## Done when
A tagged commit produces a downloadable, checksummed image that boots into setup mode (with or without a provisioning
bundle, [0066 - Unit key, provisioning tool and unit card](<../0066/task.md>)).
