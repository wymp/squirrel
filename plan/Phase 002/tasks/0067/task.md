# 0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS

**Status:** In progress (released: v0.1.0 is live at https://wymp.github.io/squirrel/apt/, signed with the real key; the hardware run is left)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0007 - Manager project skeleton and a Pi 3 memory check](<../../../Phase 001/tasks/0007/task.md>)

## Goal
S22 and S27: squirrel is a set of Debian packages on stock Raspberry Pi OS, served from a signed apt repository.

## Steps
1. **Packages:** `squirrel` (manager, helper, systemd units, defaults), plus repackaged bundled tools (Syncthing,
   restic, rest-server from verified upstream release binaries; Caddy built with the DuckDNS module), and
   `squirrel-archive-keyring`. Names and paths must not collide with Debian's own packages.
2. **Owns only its own things (S22):** its paths and drop-ins; no edits to files an owner might change; purging the
   package removes squirrel's state, never data.
3. **The repository (S27):** release assets as storage, assembled and deployed to this repository's GitHub Pages at
   `https://wymp.github.io/squirrel/apt/` by CI, with a `testing` and a `stable` suite for staged rollout ([0014 - Automatic updates for the OS, the bundled tools and squirrel](<../0014/task.md>)).
4. **Key ceremony:** a script and guide for the maintainer to create the offline master key and the CI signing
   subkey, renew the subkey, and publish the keyring.
5. **Installer for an existing Raspberry Pi OS:** add the keyring and source (`Signed-By:`), install `squirrel`,
   print the setup code; the wizard is then on the LAN.

## Done when
On a stock Raspberry Pi OS Lite with an extra package installed and a configuration file edited by hand, the
installer brings up squirrel's wizard on the LAN; a newer published version then installs unattended, and the extra
package and the edit survive.

## Progress (2026-12-25)
- **`squirrel` package** (`packaging/nfpm.yaml`, `make deb ARCH=arm64|amd64`, built with nfpm in Docker): the three
  binaries, `squirrel-firstboot.service` (oneshot, runs `squirrel-helper firstboot` before the manager) and
  `squirrel-manager.service` (user `squirrel`, `ProtectSystem=strict`, writes only `/var/lib/squirrel/manager`),
  sysusers and tmpfiles entries. Depends on `systemd` and `squirrel-archive-keyring`. Purging removes squirrel's
  state but keeps `/var/lib/squirrel/identity`, since the unit key there unlocks the drives.
- **`squirrel-archive-keyring`** (`packaging/keyring/`, `make deb-keyring`): the armored keyring in
  `/usr/share/keyrings/`, and `/etc/apt/sources.list.d/squirrel.sources` as a conffile, so an owner's switch to
  `testing` survives updates. Its version and timestamps come from the last commit that changed the keys, so every
  release builds it byte-identically (checked) and the shared pool never holds two different files with one name.
- **The repository:** `scripts/apt-repo OUT SUITE=DEBDIR...` (apt-ftparchive; one pool shared by the suites;
  `InRelease` and `Release.gpg`). `.github/workflows/release.yml`: a `v*` tag builds both architectures and the
  keyring, makes a GitHub release (a hyphenated tag is a prerelease: testing only), then gathers the 3 newest
  releases for `stable` and the 3 newest releases or prereleases for `testing`, signs, and deploys to Pages with
  `install.sh` and a landing page (`docs/site/index.html`).
- **Key ceremony:** `scripts/apt-key-ceremony KEYDIR init|renew|rotate|publish|status` and
  [docs/maintainers/apt-signing.md](../../../../docs/maintainers/apt-signing.md). `scripts/apt-key-check`, run
  weekly by `.github/workflows/keys.yml`, fails 60 days before the signing subkey expires.
- **Installer:** `scripts/install.sh` (served at `https://wymp.github.io/squirrel/install.sh`): checks for Debian 13+
  on arm64/amd64, installs the keyring and source entry (identical to the package's, so the package takes them over),
  installs `squirrel`, prints the setup code from the boot partition's text card.
- **Verified in containers (Debian trixie with systemd, throwaway key):** a stock system with an extra package and a
  hand-edited config ran the installer against a locally served, signed repository; the firstboot and manager
  services came up (healthz answered with the unit ID); publishing 0.2.0 and running `apt-get upgrade` moved to it
  and restarted the manager; the extra package, the edit, and an edit to the source entry survived. A repository
  signed by an unknown key was refused. CI signing was simulated with only the exported subkey (master secret absent).
- **`test/apt-e2e.sh`** repeats that check in CI with a throwaway key, and the update half now runs through
  `unattended-upgrade` (0014's drop-in), so "done when" holds in containers; only the hardware run is left.
- **Found and fixed:** `unit.json` was written 0600 under the service's `UMask=0077`, so the manager couldn't read
  it; the helper now sets the mode explicitly. The boot partition's text card was named `squirrel-setup-code.txt`
  but holds the whole card, unit key included; renamed `squirrel-card.txt`.
- **Bundled tools** (`scripts/package-tool TOOL ARCH`, `make deb-tools`): `squirrel-syncthing`, `squirrel-restic`,
  `squirrel-rest-server` and `squirrel-caddy`, binaries in `/usr/libexec/squirrel/`, versions pinned in
  `packaging/tools/versions`. Upstream checksums must carry a valid signature from a key pinned in
  `packaging/tools/keys/` (checked: a wrong key is refused), and only the signed text is used. Caddy is built from
  `packaging/tools/caddy/` (its own Go module) with caddy-dynamicdns and squirrel's own DuckDNS adapter, since
  `caddy-dns/duckdns` has no license; a live staging certificate through DuckDNS worked with it. Installed alongside
  Debian's `restic` without conflict.
- **Left:**
  - The key ceremony (the author), then enabling Pages and tagging the first release.
  - Service units for the tools come with the tasks that run them (Syncthing: 0029; rest-server: 0039; Caddy: 0026).
  - A real Raspberry Pi OS Lite run on hardware.
  - Possibly `Valid-Until` on the indexes, with a scheduled re-sign, against replayed old metadata. Today an attacker
    who controls the network can hold a unit at an old version, but can't install anything unsigned.

## First release (2026-12-27)
The author ran the key ceremony (master `0DBBFB03FF6769AAC0EC75943DEC4CA142D2B843`, signing subkey
`11CFF9D7B5680F176022F3EBB76FFADDC7EE80AE`, expiring 2027-12-27), set the secrets and enabled Pages. `v0.1.0` built,
was released, and a run on main published both suites. Checked: `InRelease` verifies against the committed master
key, and a clean Debian trixie with the keyring and source entry resolves and downloads `squirrel` 0.1.0 and its
dependencies from the live repository.
