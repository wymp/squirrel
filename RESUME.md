RESUME
============================================================================

**Current Milestone: [ready for the author's migration](./plan/README.md#milestone-ready-for-the-authors-migration)**,
in **Phase 001, Foundations and spikes** ([checklist](./plan/task-summary.md)).

**This file is the entry point.** Read, in order: [README.md](README.md), [docs/vision.md](docs/vision.md),
[docs/architecture.md](docs/architecture.md), [docs/decisions.md](docs/decisions.md), then
[plan/README.md](plan/README.md) for the task conventions. Update this file after every change set lands, so a fresh
agent can pick up where the last one stopped. It lists what's next, not what's done.

## Next

1. **Hardware: the author's new Pi 4 (a hub) and Pi 3 (a target) are flashed with stock Raspberry Pi OS Lite and
   ready for spikes until they go into service; their drives come later.** Spikes 0002 (the setup network, now built as 0015: the access point, the captive portal on an iPhone and an Android
   phone, joining and the fallback), 0003,
   0004's Pi 3 numbers, 0007's memory check (the Pi 3 as a target: restic's memory during a prune), 0008, and 0023's
   cipher benchmark; then the "done when" runs of 0067 and 0014 on real Raspberry Pi OS Lite, including the `.local`
   alias on a renamed Pi (0010) and a port scan in each mode (0013).
2. **The image (0009, S30):** `scripts/build-image.sh` and `.github/workflows/image.yml` exist; the first CI build
   publishes `image-<version>-<base date>` and Pages' `imager.json`. Run the Image workflow once 0.1.1 (tagged
   2026-12-27, the first release whose postinst enables units in a chroot) reaches stable after its soak, about
   2027-01-03; an image of 0.1.0 fails its own check, then boot
   it on the Pi 3 and Pi 4 with and without Imager's settings, and turn on the workflow's daily schedule. It closes
   0010.
3. **On hardware later:** the overview (0028) with real data on a test hub; pairing a real laptop and phone from
   **Add a device** alone (0030); a hub with real targets, their settings and space (0043); relaying (0041) behind a
   real router, with the Pi 3's throughput through the tunnel; a real
   drive prepared and restarted (0020), an offline copy to a real USB drive (0038), SMART health (0024), the cipher
   benchmark (0023), and a certificate renewal seen live (0026).

## Notes

- **The next release (v0.1.2) waits for Wi-Fi setup to work on a real Pi** (the author, 2026-12-28; spike 0002).
  `main` already has it, the standalone `squirrel-provision` downloads, the card removed at the end of setup,
  auto-accepted folders, the firewall without the Syncthing rule, and own domains checked directly; tag once 0002
  passes.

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

None open. Answered 2026-12-28: auto-accept folders from added devices (S02), drop the firewall's Syncthing rule
(S22), own domains without DuckDNS (S09), and hold v0.1.2 for a real Pi. Answered 2026-12-27 (recorded in docs/decisions.md S22 and S25, and tasks 0009, 0013, 0018, 0047): no
default-deny firewall; SSH on by default with an easy authorized key; an image rebuilt by CI to track upstream; a
boot-partition file resets a lost password; a rotated key's card goes on the boot partition.
