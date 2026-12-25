# 0014 - Automatic updates for the OS, the bundled tools and squirrel

**Status:** In progress (steps 1, 3 and 5 built; restarts, rollback and alerts wait on 0012 and hardware)  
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

## Progress (2026-12-25)
- **Step 3:** `.github/workflows/tools.yml` runs `scripts/tools-watch --apply` daily: new Syncthing, restic and
  rest-server releases (GitHub), and new Caddy, caddy-dynamicdns and libdns/duckdns versions (Go modules, compared
  with `@latest` because caddy-dynamicdns is untagged). It packages and verifies the new versions, runs the tests,
  commits the pins, tags the next patch release and dispatches `release.yml`, marking it `[security]` when the
  upstream notes mention a security fix or a CVE (a heuristic; a false positive only shortens the soak). Tested
  against older pins in a scratch copy.
- **Staged rollout:** `release.yml` publishes daily: `testing` gets the 3 newest releases at once; `stable` the 3
  newest that have soaked 7 days (12 hours if `[security]`), or the oldest release until one has.
- **Step 5:** `scripts/apt-key-check` in `.github/workflows/keys.yml` (weekly) fails 60 days before the signing subkey
  expires; renewal is in [docs/maintainers/apt-signing.md](../../../../docs/maintainers/apt-signing.md).
- **Step 1:** the `squirrel` package depends on `unattended-upgrades` and ships `/etc/apt/apt.conf.d/52squirrel` (a
  conffile): daily checks and installs; Debian, Debian updates and security, the Raspberry Pi archive, and
  `origin=squirrel`; no automatic reboot (the manager owns restarts). It doesn't set `Dpkg::Options`, which would
  change the owner's own apt runs; unattended-upgrades skips a package that would ask about a changed file.
  `test/apt-e2e.sh` (in CI) checks that `unattended-upgrade` installs a new squirrel release from a signed repository.
- **Left:** restarts (step 2), rollback (4) and alerts (6), all on the unit.
  None of the CI path has run for real yet: it needs the signing secrets and a first release.
