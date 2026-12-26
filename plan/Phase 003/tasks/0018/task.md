# 0018 - Recovery and factory reset

**Status:** In progress (password reset and factory reset built; the decision on a lost card is left)  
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
- **Factory reset** (Settings, Reset): back to setup mode, as if newly installed.
  - **Asks for:** the unit key's last 4 characters from the card (as erasing a drive does), and a yes. A reset loses
    the targets' repository passwords, so the page points to the recovery kit first.
  - **Erasing the data:** optional, with its own yes, and offered only with a pool.
  - **How it runs:** the helper's `system.factory-reset` checks the characters and starts a transient unit,
    `squirrel-factory-reset` (`squirrel-helper factory-reset [--erase]`), since the reset stops the manager that asked
    for it.
  - **What the reset does:** stops squirrel's services and empties `manager`, `syncthing`, `caddy-config`,
    `restic-auth`, the backup, maintenance and restore job and state directories. It keeps the directories themselves,
    whose owners and modes come from tmpfiles, then starts the manager.
  - **What stays:** the identity (unit key, card, Syncthing identity, so devices that knew it still recognise it),
    Caddy's certificates, `unit.json` and `rollback.json`.
  - **Erasing** (`storage.Pool.Erase`): takes the volume down, destroys each connected drive's LUKS header
    (`cryptsetup erase`; unreadable at once, even with the card) and wipes it, then removes the pool's record. A drive
    that isn't connected can't be erased, and the reset says which.
  - **Tests:** helper (what goes and what stays, the order of stopping and starting, the key's characters checked and
    kept out of the audit log), storage (`Erase`, including a missing drive), web (the confirmations, a wrong key, the
    login), and an e2e step: a reset with the data kept (setup mode, the data and identity there, Syncthing off), then
    setting up again with the setup code and a reset that erases (no pool record, no LUKS headers, nothing open).
- **Left:** recording the decision for O6. The setup code answers the password half for an owner who still has the
  unit card; a lost card plus a forgotten password still needs a physical path (asked of the author).
