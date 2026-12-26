# 0018 - Recovery and factory reset

**Status:** In progress (resetting the admin password with the setup code built; factory reset and the decision left)  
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

## Progress (2026-12-26)
- **Reset the admin password, without physical access to the SD card:** the login page's "Forgot the password?"
  asks for the setup code on the unit card (the same proof of ownership as the first run, checked by the helper, rate
  limited like logins). It ends every session, forgets the password, logs the person in, and sends them to choose a
  new one, exactly as on the first run. Data and configuration are untouched. Web tests cover a wrong code changing
  nothing, the reset ending other sessions, and the old password no longer working.
- **Left:** factory reset, and recording the decision for O6 (the setup code answers the password half of it,
  for an owner who still has the unit card; a lost card still needs one of the physical options above).
