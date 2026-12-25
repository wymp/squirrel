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
3. **No hardware needed, in rough order:** Syncthing on the hub (0029: a reconciler, the `squirrel-syncthing`
   service, its API key in `config.Secrets`), restic and the backup runner (0031, 0035), the backup-target capability
   with rest-server (0039), the dashboard and admin login (0027), the setup wizard's UI (0016), storage with loop
   devices in privileged containers (0020, 0022, 0023, 0058), and the rest of 0014 (restarts, rollback, alerts).
   Each privileged step adds a helper operation (0012).

## Notes

- **Squirrel must stay generic and publicly distributable.** The repository is public. One image for every unit,
  identities made per unit, no personal values in shipped code or docs, docs written for a stranger. The author's own
  migration and machines are tracked outside this repository.
- **Decisions of 2026-12-24/25; don't reopen without the author:** AGPL (S21); an open system of packages on stock
  Raspberry Pi OS (S22); automatic updates for everything (S23); Go (S24); every drive encrypted (S26); the apt
  repository served from this repository's GitHub Pages, offline master key and CI subkey (S27); LVM pools with
  "space or mirror" per added drive (S28). S25 (the unit key and `squirrel-provision`) is Proposed.
- **The capability model (2026-12-23):** units are a sync hub, a backup target, or both (S01). Any restic client can
  back up to a target (S18), one owner per target (S17), and targets hold their repositories' passwords and prune
  them (S04).
- **Spike credentials stay out of the repository**; `.gitignore` blocks env and key files as a backstop.
- **Go toolchain:** if `go` isn't installed, `scripts/go` uses Docker's `golang:1.27` image. `make check`, `make deb`,
  `make deb-tools`, `make deb-keyring`; `test/apt-e2e.sh` installs and updates from a signed repository in
  containers (also in CI). nfpm runs from Docker's `goreleaser/nfpm` image.
- **Bundled tools:** pinned in `packaging/tools/`; the daily Tools workflow bumps them and cuts patch releases on its
  own once a first release exists. Caddy uses squirrel's own DuckDNS adapter (`caddy-dns/duckdns` has no license).
- **Proposed decisions built on as if accepted:** S11 (reconcilers), S13 (the helper), S25 (the unit key). The
  author hasn't confirmed them yet.
- **Working style:** the author prefers decisions asked one batch at a time, through the question tool when
  available. Decisions and their history go in `docs/decisions.md`, with a dated **History** line when one changes.
- `scripts/provision.sh` is a 2023 stub, and `docs/history/original-notes.md` the original notes; both are kept for
  reference.

## Outstanding questions

1. **S11, S13, S25:** the author asked for a detailed explanation of each before deciding (2026-12-25). Explained in
   the session; waiting on their answer.

Answered 2026-12-25: the package Maintainer stays the issues URL (no email). For 0026's own-domain test, the author
provided a domain and DNS API access (details kept outside the repository).
