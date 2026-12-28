# 0013 - Baseline hardening

**Status:** In progress (built and checked in containers; the port scan on a real unit is left)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0011 - Configuration document and reconciler framework](<../0011/task.md>), [0012 - Privileged helper](<../0012/task.md>)

## Steps
- **Firewall per mode** (architecture §5):
  - setup mode: the access point and the wizard only;
  - hub: 443 plus Syncthing's 22000 (TCP and UDP);
  - backup target only: nothing inbound from the internet; 443 on the LAN;
  - both: as a hub, with rest-server behind Caddy.
- The firewall lives in **squirrel's own nftables table**, so rules an owner adds elsewhere keep working (S22).
  **No default-deny** (the author, 2026-12-27): the table governs only squirrel's own ports, which mode opens
  what, and leaves every other port as the owner has it.
- **SSH on by default** (the author, 2026-12-27): the image ships with it on, and setup (the wizard, and Settings
  later) makes adding an authorized key for the owner's login user easy. squirrel doesn't otherwise change sshd.
- Automatic updates and restarts are [0014](<../0014/task.md>).

## Done when
A port scan of each mode shows squirrel's ports open or closed as that mode expects, and a port the owner opened for
their own service still open.

## Progress (2026-12-27)
- **Firewall** (`internal/firewall`): the `inet squirrel` table, policy accept, dropping only squirrel's
  localhost-only ports (2019, 8080, 8085, 8086, 8384) from outside (until 2026-12-28 also Syncthing's 22000/21027 on
  a unit that isn't a sync hub; dropped, the author, so an owner's own Syncthing works on a target). Replaced in one nft transaction (create, delete, define), so reloading never leaves a gap. The
  manager's `firewall` reconciler calls the helper's `firewall.apply` each pass, which rewrites
  `/var/lib/squirrel/firewall.nft` only when it changes and reloads it if the file changed or the table is gone
  (`systemctl restart nftables` flushes everything). `squirrel-firewall.service` loads it at boot, after
  `nftables.service`; the package now depends on `nftables`. Setup mode's own rules wait for the setup network (0015).
- **SSH** (`internal/sshkeys`): the wizard's new SSH step (after "What it's for") and Settings → SSH add a pasted
  public key for the owner's login user (the lowest uid from 1000 with a login shell), creating `~/.ssh` 0700 and
  `authorized_keys` 0600 owned by them, skipping a key already there, never following a link. A private key, a key
  with options, or a damaged one is refused with a plain reason. The page lists the keys with their fingerprints (as
  `ssh-keygen -l`) and says whether sshd runs. The helper's sandbox leaves `/home` writable for this
  (`ProtectHome=read-only` can't be undone for `/home` itself, found by the e2e); `/root` and `/run/user` stay
  read-only.
- **Tests:** the ruleset (loaded twice by a real nft in a container), applying it, the key parser (fingerprints
  match ssh-keygen's), adding keys, the helper ops, the page and the wizard step, and e2e steps.
- **Left:** a port scan of a real unit in each mode, and the image shipping with SSH on (0009).
