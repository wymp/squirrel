# 0014 - Automatic updates for the OS, the bundled tools and squirrel

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../0067/task.md>)

## Goal
S23: the OS, Syncthing, restic, rest-server, Caddy and squirrel update themselves, security updates first, and the
owner is told when they can't.

## Steps
1. **unattended-upgrades** (a drop-in): Debian security and stable updates, the Raspberry Pi archive, and squirrel's
   repository; daily. Repositories an owner adds are opt-in.
2. **Restarts:** detect when one is needed (`/var/run/reboot-required`, services needing a restart); restart in the
   maintenance window (default 04:00 local), never while a backup, restore or drive move runs; configurable, or off
   with "restart needed" shown.
3. **CI keeps the bundled tools current:** watch upstream releases (Syncthing, restic, rest-server, Caddy and its
   DuckDNS module), verify signatures and checksums, package, test, publish to `testing`, then to `stable` after a
   soak (hours for security releases).
4. **Rollback:** if reconcilers or health checks fail after a squirrel update, reinstall the previous version and
   alert.
5. **Keys never silently expire (S27):** yearly subkey renewal, the keyring package, CI warning 60 days ahead.
6. **Alerts:** no successful update check in 7 days; updates failing to install.

## Done when
A test unit installs an OS security update and a new Syncthing release unattended, restarts within its window, and
rolls back a deliberately broken squirrel release.
