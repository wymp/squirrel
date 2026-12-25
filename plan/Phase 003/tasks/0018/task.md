# 0018 - Recovery and factory reset

**Status:** Not started  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0017 - Leaving setup mode, with automatic fallback](<../0017/task.md>)

## Goal
An owner with physical access can regain control without a screen or command line (open question O6).

## Options
A recovery file placed on the SD card's boot partition (readable from any computer), a USB key holding a reset
token, or the Pi 5's power button.

## Requirements
Two levels: **reset the admin password** (back into setup mode, data untouched) and **factory reset** (configuration
wiped; data on the drive kept unless explicitly erased).

## Done when
A decision recorded in [`docs/decisions.md`](<../../../../docs/decisions.md>), and both levels tested.
