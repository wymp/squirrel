# 0067 - Packages, the apt repository, and installing on an existing Raspberry Pi OS

**Status:** Not started  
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
