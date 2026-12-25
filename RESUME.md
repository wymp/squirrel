RESUME
============================================================================

**Current Milestone: [ready for the author's migration](./plan/README.md#milestone-ready-for-the-authors-migration)**,
in **Phase 001, Foundations and spikes** ([checklist](./plan/task-summary.md)).

**This file is the entry point.** Read, in order: [README.md](README.md), [docs/vision.md](docs/vision.md),
[docs/architecture.md](docs/architecture.md), [docs/decisions.md](docs/decisions.md), then
[plan/README.md](plan/README.md) for the task conventions. Update this file after every change set lands, so a fresh
agent can pick up where the last one stopped. It lists what's next, not what's done.

## Next

1. **Task [0001](<./plan/Phase 001/tasks/0001/task.md>):** the Go layout (S24) and CI on every push.
2. **Task [0066](<./plan/Phase 002/tasks/0066/task.md>):** the unit key and `squirrel-provision` (no hardware needed).
3. **Spikes on a dev machine, in containers:** 0006 (HTTPS on any port), 0005 (Syncthing inside the dashboard), and
   the working half of 0004 (relaying a target through the hub).
4. **Hardware spikes** wait for the author's spare Pi 3 and Pi 4: 0002, 0003, 0004's Pi 3 measurements, 0007's
   memory check, 0008, and 0023's cipher benchmark.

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
- **Go toolchain:** if `go` isn't installed, use Docker's `golang:1.27` image (see `Makefile`).
- **Working style:** the author prefers decisions asked one batch at a time, through the question tool when
  available. Decisions and their history go in `docs/decisions.md`, with a dated **History** line when one changes.
- `scripts/provision.sh` is a 2023 stub, and `docs/history/original-notes.md` the original notes; both are kept for
  reference.

## Outstanding questions

None yet.
