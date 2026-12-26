RESUME
============================================================================

**Current Milestone: [ready for the author's migration](./plan/README.md#milestone-ready-for-the-authors-migration)**,
in **Phase 001, Foundations and spikes** ([checklist](./plan/task-summary.md)).

**This file is the entry point.** Read, in order: [README.md](README.md), [docs/vision.md](docs/vision.md),
[docs/architecture.md](docs/architecture.md), [docs/decisions.md](docs/decisions.md), then
[plan/README.md](plan/README.md) for the task conventions. Update this file after every change set lands, so a fresh
agent can pick up where the last one stopped. It lists what's next, not what's done.

## Next

1. **First release (needs the author; they'll run the ceremony themselves):** run the key ceremony in
   [docs/maintainers/apt-signing.md](docs/maintainers/apt-signing.md) and set the three Actions secrets. Then enable
   GitHub Pages ("GitHub Actions" source) and tag `v0.1.0` (task [0067](<./plan/Phase 002/tasks/0067/task.md>)).
   Until then the release workflow has never run for real.
2. **Hardware, when the author's spare Pi 3 and Pi 4 are flashed:** spikes 0002, 0003, 0004's Pi 3 numbers, 0007's
   memory check, 0008, and 0023's cipher benchmark; then the image (0009), which closes 0010; and the "done when" runs
   of 0067 and 0014 on a real Raspberry Pi OS Lite.
3. **Public HTTPS (0026), the rest:** renewal alerts (with 0014) and downloading the unit's own CA for the `.local`
   name.
4. **No hardware needed, for the migration milestone, in rough order:** 0043 (managing targets from the hub: which
   sets go to each, a bandwidth limit, and each target's storage and time-to-full, which needs the target to tell the
   hub), then 0047's secret rotation; its unit-key rotation waits on question 4 below. 0013 (hardening) waits on
   questions 1 and 2. Each privileged step adds a helper operation (0012).
5. **On hardware later:** the overview (0028) with real data on a test hub; pairing a real laptop and phone from
   **Add a device** alone (0030); relaying (0041) behind a real router, with the Pi 3's throughput through the tunnel; the
   wizard's network step (0016, with 0015); a real drive prepared and restarted (0020), SMART health (0024), and the
   cipher benchmark (0023).

## Notes

- **Squirrel must stay generic and publicly distributable.** The repository is public. One image for every unit,
  identities made per unit, no personal values in shipped code or docs, docs written for a stranger. The author's own
  migration and machines are tracked outside this repository.
- **Decisions of 2026-12-24/25; don't reopen without the author:** AGPL (S21); an open system of packages on stock
  Raspberry Pi OS (S22); automatic updates for everything (S23); Go (S24); every drive encrypted (S26); the apt
  repository served from this repository's GitHub Pages, offline master key and CI subkey (S27); LVM pools with
  "space or mirror" per added drive (S28); reconcilers (S11), the root helper (S13) and the unit key (S25).
- **The capability model (2026-12-23):** units are a sync hub, a backup target, or both (S01). Any restic client can
  back up to a target (S18), one owner per target (S17), and targets hold their repositories' passwords and prune
  them (S04).
- **Spike credentials stay out of the repository**; `.gitignore` blocks env and key files as a backstop.
- **Go toolchain:** if `go` isn't installed, `scripts/go` uses Docker's `golang:1.27` image. `make check`, `make deb`,
  `make deb-tools`, `make deb-keyring`; `test/apt-e2e.sh` installs and updates from a signed repository in
  containers (also in CI; `SQUIRREL_E2E_KEEP=1` keeps the containers to look at). nfpm runs from Docker's
  `goreleaser/nfpm` image. Tests against real tools: `SQUIRREL_SYNCTHING`, `SQUIRREL_CADDY`, `SQUIRREL_RESTIC` and
  `SQUIRREL_REST_SERVER` (each the binary's path; `scripts/package-tool TOOL amd64` leaves them in `build/tools/`).
- **Bundled tools:** pinned in `packaging/tools/`; the daily Tools workflow bumps them and cuts patch releases on its
  own once a first release exists. Caddy uses squirrel's own DuckDNS adapter (`caddy-dns/duckdns` has no license).
- **Working style:** the author prefers decisions asked one batch at a time, through the question tool when
  available. Decisions and their history go in `docs/decisions.md`, with a dated **History** line when one changes.
- `scripts/provision.sh` is a 2023 stub, and `docs/history/original-notes.md` the original notes; both are kept for
  reference.

## Outstanding questions

To ask the author in one batch:

1. **0013's firewall against S22's open system.** 0013 predates S22: a default-deny firewall would block services an
   owner installs on their Pi, while squirrel's own services already listen only on localhost except Caddy (80,
   443), Syncthing (22000, 21027) and mDNS. Options: no default-deny, only squirrel's own ports managed (recommended);
   default-deny with an owner allow-list in the dashboard; default-deny only on units set up from squirrel's image.
2. **SSH.** 0013 says off by default, but on stock Raspberry Pi OS the owner turned it on in Imager on purpose.
   Leave it as the owner set it (recommended), or turn password logins off and keep keys.
3. **O6 (0018): a lost card and a forgotten password.** The setup code covers a forgotten password while the card
   exists. Without the card: a file on the SD card's boot partition (readable from any computer; physical access to
   the SD card is already full control) that resets the admin password at the next boot (recommended), a USB key
   holding a token, or nothing (reflash).
4. **0047: the card after rotating the unit key.** The manager never sees the unit key (S25); only the root helper
   and the printed card hold it. Rotating it re-keys the drives, so the owner needs the new card at once. Options:
   the helper leaves the new card on the boot partition, as first boot already does for a unit that made its own
   identity, and removes it once the owner confirms they printed it (recommended: reachable by pulling the SD card or
   over SSH, and nothing new passes through the web); the same but in a root-only file fetched with `sudo` over SSH;
   the card's PDF offered once through the dashboard (the key passes through the manager, against S25); or rotation
   only from the command line.

Answered 2026-12-26: shortening a set's retention needs no owner confirmation on the target; the 14-day floor is
enough (task 0042, recorded in S04's history).
