# 0014 - Automatic updates for the OS, the bundled tools and squirrel

**Status:** In progress (all six steps built; the "done when" run needs hardware and a first release)  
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
- **Steps 2 and 6 (2026-12-26):** the helper's `system.reboot-required` and `system.updates` operations report
  `/var/run/reboot-required(.pkgs)`, apt's periodic stamps (`/var/lib/apt/periodic/update-success-stamp`,
  `upgrade-stamp`, `unattended-upgrades-stamp`) and the ERROR lines of the latest run in
  `/var/log/unattended-upgrades/unattended-upgrades.log`. The manager's `updates` reconciler (`internal/updates`)
  restarts the unit through `system.reboot` when one is needed, automatic restarts are on, the one-hour window is open
  (`updates.restart_window`, default 04:00 local), no backup, maintenance or mirror copy is running, and the unit has
  been up an hour (so a restart that didn't clear the flag can't loop). Settings → Updates shows all of this, sets the
  window or turns automatic restarts off, and restarts now. Alerts: `updates:stale` (no successful check in 7 days)
  and `updates:failed` (the latest run logged errors). Services needing a restart without a reboot are left to
  unattended-upgrades and needrestart. `test/apt-e2e.sh` fakes `/run/reboot-required` and checks the page shows it
  once restarts are turned off.
- **Step 4 (2026-12-26):** `squirrel-rollback.timer` runs `squirrel-helper rollback-check` every 5 minutes. It
  keeps `/var/lib/squirrel/rollback.json`: the last good version, and the reconcilers that were failing under it
  anyway (a missing drive or no network isn't a new release's fault). A newly installed version is healthy when
  `squirrel-manager.service` is active, `/healthz` answers with at least one pass, and no reconciler fails that
  wasn't failing before; after 5 minutes healthy it's the last good version. One still unhealthy after 15 minutes is
  pinned in `/etc/apt/preferences.d/squirrel-rollback` (priority -1, the last 5 bad versions) and the last good
  version reinstalled (`apt-get install --allow-downgrades squirrel=<version>`, keeping changed conffiles; it
  refreshes the lists once if apt doesn't know the version). A later release installs as usual. The manager reads
  the record: an `updates:rolledback` alert for a week, and the Updates page says what happened. It needs the
  previous release in the repository, which keeps the last 3 per suite. A release that breaks the helper itself
  breaks the checker too; the manager is the part most likely to break, and its health is what's checked.
  `test/apt-e2e.sh` publishes a 0.3.0 whose manager exits at once: it's rolled back to 0.2.0, the page says so, and
  unattended-upgrades doesn't install it again.
  None of the CI path has run for real yet: it needs the signing secrets and a first release.
