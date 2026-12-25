# 0001 - Initialize the repository

**Status:** Done  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Make the repo a real project: version control, a license, a layout, and CI that runs on every change.

## Steps
1. `git init`, add `.gitignore` and the license (AGPL-3.0-or-later, S21). Create the GitHub repository
   `wymp/squirrel` (public since 2026-12-25).
2. Layout, for Go (S24): one Go module with `cmd/` (`squirrel-manager`, `squirrel-helper`, `squirrel-provision`),
   `internal/`, `packaging/` (Debian packages, S22), `image/` (image build), `docs/`, `plan/`.
3. CI (GitHub Actions): formatting, `go vet`, a linter and tests on every push; packages and the image on tags
   ([0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS](<../../../Phase 002/tasks/0067/task.md>), [0009 - Build the squirrel image](<../../../Phase 002/tasks/0009/task.md>)).

## Done when
The repo is under git with a license, and CI runs on every push.

## Result (2026-12-25)
- Layout as above, minus `packaging/` and `image/`, which arrive with their tasks (0067, 0009).
- `make check` (gofmt, vet, tests) and `make build` / `make build-arm64`; `scripts/go` runs Docker's `golang:1.27`
  image when Go isn't installed.
- CI: `.github/workflows/ci.yml` (gofmt, vet, staticcheck, race tests, a linux/arm64 build) on every push.
