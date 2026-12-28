# Architecture (proposed)

How squirrel is meant to work. Everything here is a **proposal** until the plan's Phase 001 spikes confirm it; items
marked *(spike)* depend on a specific one. Decisions are cited as **S01**, **S02**… from
[decisions.md](decisions.md).

Every unit can be a **sync hub**, a **backup target**, or **both** (S01). A typical owner has a hub+target at home
and a target-only unit somewhere else:

```
                                 ┌─ HUB + TARGET ───────────────────┐
laptops, phones ── Syncthing ──► │ Caddy :443 → dashboard,          │
                                 │   Syncthing GUI, rest-server     │
browser ── HTTPS (any port) ───► │ hub: Syncthing (complete copy),  │
                                 │   runs the hub's backups         │
restic clients ── HTTPS ───────► │ target: one repository per source│
 (laptops, servers)              └──────────────────────────────────┘
                                                  ▲
                                                  │  tunnel opened outbound by the target-only unit;
                                                  │  the hub's backups, and relayed clients, reach it this way
                                 ┌─ TARGET ─────────────────────────┐
                                 │ rest-server (append-only)        │
                                 │ one repository per source        │
                                 │ prunes and checks locally        │
                                 └──────────────────────────────────┘
```

---

## 1. Capabilities and software

One image for every unit (S01), 64-bit Raspberry Pi OS Lite. In setup, the owner turns on **at least one** of two
capabilities, and can change them later:

| Capability | What it does |
|---|---|
| **Sync hub** | Holds a complete copy of the owner's Syncthing folders (S02), serves the dashboard publicly, and runs the backups of those folders to backup targets (its own, if it is also one) |
| **Backup target** | Stores backups for the owner's **sources** (S04, S17, S18): their hubs, and any computer running restic. Holds each repository's password, and runs retention and integrity checks itself |

A unit with both is a hub that keeps a versioned backup of itself, and can also take backups from the owner's other
machines and from another of the owner's hubs.

| Component | Role | Sync hub | Backup target |
|---|---|---|---|
| **squirrel manager** | Web UI (setup wizard and dashboard), API, reconcilers, schedulers | ✓ | ✓ |
| **squirrel helper** | Small privileged service: the only part that runs as root (S13) | ✓ | ✓ |
| **Caddy** | HTTPS reverse proxy with automatic certificates (S10) | ✓ (public) | ✓ (LAN, or public if also a hub) |
| **Syncthing** | File sync | ✓ | – |
| **restic** | Backups | runs the hub's backups | maintenance: retention, checks, restores |
| **rest-server** | Serves repositories to sources, append-only, one private repository per source (S20) | – | ✓ |
| **Tunnel** (built in) | A target-only unit connects out to the owner's hub over SSH over WebSocket (S08) | server | client, if not reachable otherwise |
| NetworkManager, dnsmasq | Setup network and captive portal; normal networking | ✓ | ✓ |
| LUKS, LVM | Encrypted drives pooled into one volume (S26, S28) | ✓ | ✓ |
| unattended-upgrades | Automatic updates for the OS and every package above (S23) | ✓ | ✓ |

The manager and helper are written in Go (S24).

**An open system (S22).** A unit is a stock Raspberry Pi OS Lite install with squirrel's packages added, from
squirrel's signed apt repository (S27). The ready-made image is exactly that, pre-assembled: the published Raspberry
Pi OS Lite with `install.sh` run in a chroot and SSH on, rebuilt by CI whenever either side releases, and offered to
Raspberry Pi Imager through `imager.json` on the Pages site (S30). Self-builders can install the packages onto an
existing Raspberry Pi OS instead. Owners can install and run their own software and
change the system; squirrel manages only what it owns (its packages, services, users, `/etc/squirrel/`,
`/var/lib/squirrel/`, `/srv/squirrel/`, and drop-in files such as its own nftables table), and keeps updating.

## 2. Identity and first boot

Images never ship with shared identities. Each unit's identity is a **provisioning bundle** (S25):

| Item | How it's made | Where it goes |
|---|---|---|
| **Unit ID** `squirrel-<8 hex>` (S12) | random | hostname, mDNS (`squirrel-xxxxxxxx.local`), setup network name, the card |
| **Unit key** (128-bit) | random | the card (inside) only; on the unit, root-only |
| Setup code | derived from the unit key | the card (outside); setup network passphrase and the wizard's first login |
| Drive-encryption key (S26) | derived | the SD card, for unattended unlock |
| Admin recovery token | derived | used by the physical recovery trigger (§10) |
| Configuration-backup key | derived | encrypts the unit's configuration backup on other units (§11) |
| **Syncthing identity** (Ed25519, as Syncthing v2 makes them) | random | the unit; its device ID (public) on the card; the private key in the encrypted configuration backup |
| SSH host keys, internal API keys | random | the unit |

**`squirrel-provision`** makes the bundle on any computer and writes it to the boot partition of a freshly flashed SD
card, with the **unit card** (a printable HTML page and plain text; later a label-printer layout): unit ID, setup code, a QR code that joins the setup
network, the Syncthing device ID, and, inside, the unit key. A factory provisions in a loop (flash, provision, print,
pack) without booting units, and keeps no secrets.

On first boot, each unit:

- moves the bundle from the boot partition into root-only storage, and erases it there. **If there is no bundle**
  (a self-builder who skipped provisioning), it generates one and writes the card (HTML) and the setup code (plain
  text) to the boot partition, readable from any computer;
- sets its hostname from the unit ID (unless the owner already named it, in which case the manager's `mdns` reconciler
  publishes `squirrel-xxxxxxxx.local` as an alias through avahi's hosts file, so the name on the card always answers)
  and regenerates SSH host keys;
- enters **setup mode**. (Installed onto an existing Raspberry Pi OS instead, the installer prints the setup code and
  the wizard is reachable on the LAN.)

Before encrypting a drive, the wizard asks for the unit key's last characters, so no drive is encrypted with a key
the owner doesn't hold. The owner can rotate the unit key later (Settings → Unit key: new card, re-keyed drives, same
Syncthing identity). A card left on the boot partition, by a self-made identity or a rotation, is flagged until the
owner removes it there, proving with the key's last characters that they hold it.

## 3. Configuration: desired state and reconcilers

The unit's whole configuration is **one versioned, schema-checked document** (desired state) stored on the SD card (S11).
The dashboard and wizard only edit that document. **Reconcilers** (network, storage, capabilities, Syncthing, backups,
repositories, firewall, certificates, tunnels) each read it and bring the system into line, idempotently. They run on
every change and on boot.

- A change and its effect are separate: "set Wi-Fi network" updates state; the network reconciler applies it.
- Re-running a reconciler is always safe. Recovery after a crash or a partial update is "reconcile again".
- Turning a capability on or off is a configuration change like any other. Turning one off never deletes data without
  an explicit, separate confirmation.
- Schema migrations upgrade the document when squirrel updates.
- The document (minus secrets that never leave the unit) is what gets backed up for unit replacement (§11).

## 4. Modes

| Mode | When | Exposes |
|---|---|---|
| **Setup** | Not yet configured, or a recovery trigger is present (§10) | Its own setup Wi-Fi network (WPA2, setup code) whenever it isn't on Wi-Fi, with a captive portal that opens the Wi-Fi page; the dashboard and wizard on the LAN |
| **Running** | Configured, with one or both capabilities | Depends on the capabilities (§5): a hub serves its dashboard publicly; a target-only unit serves its dashboard and rest-server on the LAN, and to the owner's hub through its tunnel |

**Getting on the network** (task 0015): a unit on Ethernet is reachable at once. A unit without Wi-Fi raises its
setup network a minute after boot; the owner joins it with a phone (the card's QR code), picks the home network on
the page that opens, and the unit leaves the setup network to join it. If it can't (wrong password, out of range), the
setup network comes back and the page says what failed. With no screen, this is the only way the owner can find out.
The rest of the wizard happens over HTTPS on the home network. After setup, a unit offline for 5 minutes raises the
setup network again so the owner can give it a new network.

## 5. Networking and access

- **Setup network** (task 0015; the phone checks are spike 0002): NetworkManager runs an access point named
  `squirrel-xxxxxxxx`, secured with the setup code, at `10.42.0.1`. dnsmasq answers every DNS name with that address
  and sends the captive-portal URL (DHCP option 114), so phones show the "sign in to network" page automatically.
  The radio is either an access point or a client, never both (S15). Caddy serves the setup subnet a plain-HTTP site
  that reaches only the manager's Wi-Fi page, with no login (joining took the setup code); the header that marks those
  requests is stripped from every other one. When the page asks, the unit joins the chosen network (or saves it to
  join when in range). With nobody on the setup network for 10 minutes, it steps aside for 90 seconds to retry known
  networks. Profiles are NetworkManager keyfiles written by the helper; passwords never pass on a command line.
- **LAN:** the dashboard is always reachable at `https://squirrel-xxxxxxxx.local` (a certificate the unit signs
  itself on the LAN; a trusted certificate on the public name). Plain HTTP redirects to HTTPS.
- **How Caddy is configured** (task 0026): the manager renders a Caddyfile from the configuration document (every
  value checked against a strict pattern first), validates it with `caddy validate`, and only then writes it and
  restarts `squirrel-caddy.service`; a bad configuration never replaces a working one. Caddy's admin API is off. The
  file sits in `/var/lib/squirrel/caddy-config/`, the manager's directory but setgid `squirrel-caddy`, so Caddy (its
  own user, allowed only to bind ports 80 and 443) can read it and nothing else of the manager's. It holds the two
  secrets Caddy needs: the DuckDNS token and Syncthing's API key. Until the owner enters the DuckDNS token, only the
  LAN name is served. The owner sets the public address in the dashboard (Settings → Public address).
- **Public HTTPS on a hub** (S09):
  - **Caddy** obtains Let's Encrypt certificates with the **DNS-01** challenge. Because DNS-01 doesn't need Let's
    Encrypt to reach the unit, the owner can forward **any** external port to the unit's 443.
  - **DuckDNS** first: the same token updates the IP address and answers the challenge (squirrel's DuckDNS adapter
    for Caddy).
  - **Own domain** without a plugin per DNS provider: the owner adds a CNAME from `_acme-challenge.<their host>` to
    their DuckDNS name, plus a CNAME (or A record) for the host. Let's Encrypt follows CNAMEs, so validation goes
    through DuckDNS. Native DNS-provider plugins can come later.
  - **Own domain, checked directly** (the author, 2026-12-28): no DuckDNS at all. Caddy's default challenges
    (TLS-ALPN-01 on 443, HTTP-01 on 80) need the router to forward outside port 443 to the unit, or outside port 80 to
    its port 80 when the dashboard uses another outside port. The owner keeps the domain pointed at home with their
    own dynamic DNS (their router's or DNS provider's); squirrel runs no dynamic DNS in this mode.
  - Caddy's **dynamic-DNS app** keeps the DuckDNS name pointed at the home IP.
  - A target-only unit can be made public the same way, if its owner forwards a port at its site; it then needs no
    tunnel.
- **How sources reach a target** (S08). In order of preference:
  1. **Same LAN:** directly.
  2. **The target is public** (it is also a hub, or its port is forwarded): at `https://<its name>/restic/`.
  3. **Relayed through the owner's hub:** the target keeps an outbound tunnel to one of the owner's hubs, which
     exposes it at `https://<hub name>/targets/<target ID>/restic/`. The hub's own backups use the same path. No port
     forwarding at the target's site.

  A target-only owner with no hub and no forwarded port has a LAN-only target.
- **Firewall** (task 0013; no default-deny, the author 2026-12-27, so an owner's own services keep working, S22):
  squirrel's own nftables table, `inet squirrel`, governs squirrel's ports only. Its localhost-only services (the
  manager, rest-server, the relay front, Syncthing's GUI, Caddy's admin API) are dropped from outside even if one
  ever listened more widely. Syncthing's 22000 and 21027 are left alone (the author, 2026-12-28: squirrel's Syncthing
  runs only on a hub, and an owner's own Syncthing on a target must work); Caddy's 80 and 443
  are always open (the dashboard on the LAN, and a hub's public address). Every other port is left as the owner has
  it. The manager's `firewall` reconciler writes the ruleset through the helper and loads it again if something
  flushed it; `squirrel-firewall.service` loads it at boot, after `nftables.service`.
- **SSH is on by default** (the author, 2026-12-27): the wizard's SSH step and Settings → SSH add the owner's public
  key to their login user's `authorized_keys`. squirrel doesn't otherwise change sshd.

## 6. Storage

- **One pool per unit (S28),** however many drives: each drive is LUKS2-encrypted (S26) and is an LVM physical
  volume in the unit's volume group, which holds one logical volume with one ext4 filesystem, mounted at a fixed
  semantic path, `/srv/squirrel/data`.
  ```
  drive 1 ─ LUKS2 ─ PV ─┐
  drive 2 ─ LUKS2 ─ PV ─┼─ VG squirrel ─ LV data ─ ext4 ─ /srv/squirrel/data
  …                     ┘
  ```
- The volume carries a **volume marker** (unit ID and volume ID), checked before it's mounted for use.
- **How it comes up** (tasks 0020, 0022): `squirrel-storage.service` runs `squirrel-helper storage-up` at boot: it
  unlocks each drive with the key on the SD card, activates the volume group only when every drive is there, checks
  the marker and mounts the volume. Syncthing, rest-server, backups and maintenance require that service, so they
  don't start without the volume; on a unit with no drive yet the service is skipped and they run without one. The
  pool's record (its drives' LUKS UUIDs) is in the root-only identity directory.
- **Mount safety (S07):** Syncthing, every backup job and rest-server declare a hard dependency on the mount
  (`RequiresMountsFor`), and also check the marker. LVM won't activate the volume with a drive missing, and squirrel
  never activates it degraded on its own, so a missing drive stops those services and raises an alert. It never
  looks like an empty folder.
- **Encryption (S26):** every drive squirrel prepares, whatever the capabilities, since they can change later. The
  key is derived from the unit key and kept on the SD card, so the unit restarts unattended; any Linux computer opens
  the drive with the unit key ([docs/recovery.md](recovery.md)). Adiantum where the CPU has no AES instructions (Pi
  3 and 4), AES-XTS where it does (Pi 5), until the benchmark in task 0023; PBKDF2 at its minimum, since the key is
  random.
  Repositories are thus encrypted twice (restic's own encryption can't be turned off): negligible space, some CPU.
- **Preparing a drive:** after the owner types the unit key's last characters, erase it, encrypt it, create the pool,
  format ext4 without the root-reserved blocks (pointless on a data-only volume; 5% of the disk otherwise), and move
  whatever is already in the data directory onto it. A SMART health check is to come.
- **Adding a drive** (task 0058): the owner chooses **more space** (linear; losing any drive then loses the pool, and
  backups are the protection, which the dashboard says plainly) or **protect against a drive failure** (an LVM RAID1
  mirror; the new drive must hold the whole volume). Both happen online. Each drive keeps one extent free, for the
  RAID metadata a mirror needs. A mirror with a drive missing comes up only when the owner says so, and only until
  the drive is back.
- **Upgrading or replacing a drive** (task 0058), online; folders, sources and devices never notice. In a linear pool
  the old drive's data moves onto the new one (`pvmove`, run by systemd so it outlasts the request and resumes after a
  restart), then the old drive leaves and a bigger new drive's extra space goes to the volume. In a mirror the new
  drive becomes a third copy and the old one leaves once it's in step, so the data never rests on one copy; a mirror
  half that's already gone is rebuilt on the new drive (`lvconvert --repair`). A drive gone from a linear pool can't
  be replaced: its data is lost, and backups bring it back. The storage reconciler finishes a replacement, and no
  restart for updates happens during one.
- **Adopting an existing drive** with data on it (migration, §12): used as it is, unencrypted and outside the pool,
  with a standing warning. Folders on it that squirrel doesn't manage are left alone and shown as "other data". To
  bring its data into the pool, the owner adds a new drive, squirrel copies the data onto it (preserving hard links,
  ACLs and extended attributes), and the old drive can then be wiped and added. Nothing is converted in place.
- **Never mount a volume inside a Syncthing folder (S07).** Syncthing checks for its `.stfolder` marker only at a
  folder's root, so a volume mounted *inside* a folder would look like a mass deletion if it went missing. Pooling
  keeps everything on one volume; an adopted drive is the root of its own folders.

Layout on the drive:

```
/srv/squirrel/data/
  .squirrel-volume        marker: unit ID, volume ID
  sync/                   sync hub: default parent for Syncthing folders (each folder has its own .stfolder)
  restic/<source ID>/     backup target: one repository per source (S20)
```

- **Space** (task 0024): the manager samples the data volume every 6 hours and fits its growth over the last 30
  days. The storage card shows how full it is and roughly when it fills. A hub also shows how many more files fit,
  where a unit that keeps its own backups needs about 2.1 GB per GB of files. An alert fires at 90%, or when the
  volume will be full within a month.

## 7. Sync (hub)

- **Syncthing** runs as an unprivileged service user. New folders default to `/srv/squirrel/data/sync/`.
- **The hub holds a complete copy (S02).** Every folder is shared with the hub in full. Other devices take the
  folders, or parts of folders, they need (Syncthing ignore patterns). The hub is where everything exists, and where
  backups are taken.
- **Folders inside folders.** A Syncthing folder may sit inside another one, as long as the outer folder ignores its
  path (S07, invariant 6). The hub treats each folder separately, for sync and for backup sets.
- **Syncthing's interface in the dashboard** (S10):
  - Syncthing's GUI listens on localhost only, with an unused random password.
  - Caddy serves it at `/syncthing/` on the hub's own domain, behind the dashboard's login (`forward_auth`). On the
    dashboard's origin it renders inside the dashboard (the dashboard's `/syncthing` page frames it) with Syncthing's
    default framing protection. A logged-out browser is sent to the login; the GUI's own requests get a 401.
  - Caddy injects Syncthing's API key, so the owner logs in once. The dashboard supplies the CSRF protection that
    API-key requests skip: a `SameSite=Strict` session cookie, and refusing cross-site unsafe requests.
  - Squirrel answers Syncthing's first-run questions (usage reporting off unless the owner opts in) and turns off its
    self-upgrade (apt updates it).
- **Pairing** (**Add a device**): the dashboard shows the hub's device ID with a QR code, lists the devices waiting to
  connect (Syncthing's pending devices) with the folders to share with each, and lists folders a device offers the hub.
  The owner accepts or dismisses each device. Folders a device the owner accepted shares with the hub are taken on
  their own (Syncthing's `autoAcceptFolders`, the default for every device the owner adds; the author, 2026-12-28),
  under the sync directory and named from their label, so they are synced in full and backed up (S02). Unknown devices
  are never accepted on their own: the hub's device ID is printed on the unit card. Offers from a device with
  auto-accepting off are listed to keep or dismiss. It uses Syncthing's REST API with the manager's API key, so the GUI is there for everything else.

## 8. Backups

The backup model (S04–S07, S17, S18, S20):

- **restic** (content-addressed, deduplicating, encrypted): moving or renaming a file costs no backup space, and
  deleted files stop costing space once retention expires them.
- **Sources** write backups to targets:
  - **Sync hubs** back up their folders, on the hub's schedule: for each backup set, one independent run per target.
    A hub+target's own target is simply one of them.
  - **restic clients** (laptops, servers, anything that runs restic) back up on their own schedule, with an access the
    target issues (§9).
- **One owner per target (S17).** A target only accepts sources its owner has paired.
- **One repository per source (S20)**, holding all of that source's backup sets, so deduplication works across them:
  moving a file between sets costs nothing.
- **Backup sets (S05)**, for hubs:
  - By default, **one set per Syncthing folder**, using `.stfolder` as its marker.
  - Owners can add **path sets** inside a folder with their own retention (for example a phone-camera inbox kept 30
    days after deletion).
  - Every path belongs to the most specific set whose path matches it, so exclusions are derived, never maintained by
    hand.
  - A restic client's backup is one set, named for the client, unless the owner adds more.
- **Retention (S06):** always time-based (keep daily/weekly/monthly/yearly, or everything within N days), never "keep
  the last N", so a run of bad snapshots can't push good history out. Defaults: 14 daily, 8 weekly, 24 monthly,
  yearly forever. A hub sends each set's policy to every target it backs up to; a client's policy is set on the target.
- **Guards (S07):** before each run a hub checks the set's marker, and refuses if the set has **shrunk suddenly**
  compared with its last snapshot (overridable after a person has checked). Failures never produce a snapshot and
  always alert. A target independently flags a source whose new snapshot is far smaller than its previous one.
- **Passwords (S04):** each repository's password is created with it, and held by **both** its source (to write) and
  its target (to prune, check and restore). The owner also gets every password in a printable recovery kit (§10),
  because a backup that can't be decrypted after losing both units is worthless.
- **How a hub's backups run** (task 0035): the manager writes a job (each set with its exclusions, each destination
  with its secrets) into a directory setgid to the backup service's group, and starts `squirrel-backup.service` daily
  and on demand. That service is unprivileged: its only access to the folders is Syncthing's group (squirrel makes new
  folders ignore other devices' permission bits, so synced files are group-readable), it can't see the unit key or
  the other services' state, and it runs at low CPU and I/O priority. Results go to a history the dashboard shows.
- **Maintenance on the target** (task 0042): retention (`restic forget`, then `prune`) and integrity checks (`restic
  check`, reading a rotating twelfth of the data) run on the target, directly on the drive, about weekly per
  repository. Sources can only append (§9). It runs as its own user in rest-server's group (repositories are
  group-accessible), so rest-server's account never holds a password. restic's locks keep a prune and a backup apart;
  everything else reads without a lock, so a pass with nothing to prune never holds up a backup.
- **How retention reaches the target:** each hub snapshot carries its set's policy as a tag (`squirrel-keep:…`); the
  newest decides. A client's policy is set on the target, and applies to repositories without hub sets. Every policy also keeps everything from the last 14 days,
  so a taken-over source can't have its history pruned at once.
- **Restore** (task 0037): on a hub, **Backups → Get files back** browses any of its targets by set, date and path:
  every set found in the repository, including ones no longer configured. A file downloads as itself and a folder as a
  zip, streamed by the manager (`restic dump`). Files and folders restore into a new folder, `Restored <date of the
  backup>`, inside the set's own folder, so it syncs to the owner's devices and nothing live changes; or, with an
  explicit yes, over the live files (files added since stay). The manager browses without taking restic's locks, so
  nothing is left on a target and its maintenance never holds browsing up. Restoring itself is
  `squirrel-restore.service`, which runs **as Syncthing's user**, so restored files belong to Syncthing like the rest of
  the folder. It gets one target's secrets through a job file the manager writes, and deletes that file as soon as it
  has read it. Syncthing's user already holds all the live data, so the secrets only add read access to older
  versions, and append-only access at the target. The status it reports shows on the page. A set outside the data
  volume can't be restored into (the service writes only there), but it can be downloaded. A target's own dashboard
  doesn't browse its sources' repositories yet; the recovery kit restores them with plain restic.
- **Per target, from the hub** (task 0043): the owner chooses which sets go to each target (a new set goes to every
  target until taken off one) and can limit the upload to it (restic's `--limit-upload`). Each target tells the hub
  its space at `<repository URL>.squirrel-status`, with the hub's own rest-server account, so it works wherever the
  repository does: Caddy routes that path to the target's manager, and a relayed target's tunnel reaches a front in
  the manager that answers it and passes the rest to rest-server. The hub shows each target's space and warns before
  one fills.
- **Offline copies:**
  - **A USB drive plugged into a backup target** (task 0038): **Backups → Offline copy** prepares it (LUKS2 with the
    unit's drive key, a filesystem, labelled `squirrel-copy-<unit>` so it's never offered as a pool drive) and copies
    every repository the target keeps to it with `restic copy`. A repository's first copy is made with
    `init --copy-chunker-params`, so later copies send only what's new. The copy runs as `squirrel-copy.service`
    (user `squirrel-maint`, sandboxed with no devices). It requires `squirrel-copy-drive.service`, in which the
    helper opens and mounts the drive; that unit stops once the copy has, locking the drive whether the copy worked
    or not, so it can be unplugged as soon as the page says so. A drive that can't be opened shows as a failed copy. The manager writes the job (the repositories and their passwords) to
    `/var/lib/squirrel/copy-job/`; the service writes its status to `/var/lib/squirrel/copy/`. The owner is
    reminded 30 days after the last good copy, and told when one fails. An update waits for a running copy.
  - **From any computer:** the target issues a read access, and the owner copies a repository to a USB drive with
    plain restic and the recovery-kit password. For owners with no squirrel unit at home.

## 9. Backup targets

- **Pairing a hub** (task 0040): **Pair a target** on the hub creates a one-time code (80 bits, 15 minutes, one
  use). The target's wizard (or dashboard) takes the hub's address and the code, makes the hub an account and a
  repository, and sends them to the hub, sealed with a key derived from the code, so the exchange needs no trusted
  certificate and a relay can't read or forge it. A target with no public address sends a tunnel key instead of its
  URL, and the hub answers with its SSH host key and public address (task 0041). Each set's retention travels with its snapshots (§8).
- **Hub and target on one unit** (task 0036): the unit is a source of its own target (`this-unit`), backing up
  locally through rest-server under the same append-only rules.
- **Pairing a restic client:** **Add a computer** on the target (or on the owner's hub, for a relayed target) creates
  the client's repository and access, and shows a ready-to-use connection: repository URL, rest-server credentials and
  repository password, as an environment file, plus an example schedule (a systemd timer, cron line or Windows task).
  Revoking a client disables its access; its repository is kept until the owner deletes it.
- **Storage:** `rest-server --append-only --private-repos` on the target's drive, served by Caddy at `/restic/`.
  Each source can reach only its own repository (S20), and can add snapshots but not delete or rewrite them.
  Maintenance doesn't go through rest-server (§8).
- **Accounts and repositories** (task 0039): the manager writes rest-server's accounts (a file in a directory that's
  setgid to rest-server's group) and reloads it. It creates each source's repository through rest-server, with the
  source's own account, so repository files belong to rest-server's user and the manager needs no access to the drive.
  A computer added on the target gets a restic settings file (repository URL, account, repository password) and, for
  the `.local` name, the unit's CA certificate, which Caddy serves at `/squirrel-ca.crt`.
- **Connectivity** (S08): see §5. The tunnel is SSH over WebSocket through the hub's existing HTTPS port, built
  into squirrel: an SSH key per target from pairing, the hub's host key pinned by the target, revocation closes the
  session at once. The manager serves the tunnel at `/tunnel/` and the relay at `/targets/<target ID>/restic/`
  (Caddy's catch-all sends both to it): each request opens an SSH channel to the target's rest-server. The hub's own
  backups use the relay at the manager's local address; a relayed target's computers use it at the hub's public
  name. The relay needs no dashboard login; rest-server's accounts protect each repository.
- **Management:**
  - On the target: storage, sources, each source's last backup and repository size, client retention, checks.
  - On a hub: every target it backs up to, which sets go to which target, schedules and bandwidth windows.
- **Seeding** (migration): if a target's drive already holds a copy of a source's data, back that copy up into the
  source's repository on the target first. The source's first backup then sends mostly metadata instead of
  everything.

## 10. Security model

- **One admin account** per unit's dashboard (S03 scope): strong password, rate limiting and lockout, CSRF protection.
- **One owner per target (S17).** A target holds its owner's repository passwords, so it is trusted like the
  owner's own hub. Hosting another person's backups is out of scope.
- **Privilege separation (S13):** the manager runs unprivileged. Root-level actions (network, mounts, formatting,
  services) go through the **helper**: a small, audited set of commands, never arbitrary shell.
- **Append-only for every source:** a compromised hub or client can't delete history on a target. Deletion happens
  only through the target's own maintenance.
- **Recovery with physical access** (task 0018, decided 2026-12-27): for an owner who has lost both the password and
  the card, a file placed on the SD card's boot partition from any computer resets the admin password at the next
  boot. It needs no token: whoever holds the SD card already has full control of the unit. Data is never touched.
- **The unit card (S25)** holds the unit key, from which the setup code, drive-encryption key, admin recovery token
  and configuration-backup key derive. Anyone holding the card can unlock the drives, so the owner keeps it safe and
  can rotate the key.
- **Recovery kit:** the unit card plus a printable sheet with admin recovery steps and every restic repository
  password the unit knows.
- **Exposure:** a hub exposes only Caddy (443) and Syncthing (22000); a target-only unit runs no Syncthing of
  squirrel's. A target-only unit exposes nothing to the
  internet unless its owner forwards a port.

## 11. Updates and unit replacement

Everything updates automatically, security updates first (S23):

- **OS:** `unattended-upgrades` installs Debian security and stable updates, and updates from the Raspberry Pi
  archive (kernel, firmware).
- **Squirrel, Syncthing, restic, Caddy, rest-server:** packages from squirrel's signed apt repository (S27),
  `https://wymp.github.io/squirrel/apt/`, installed by the same unattended run. The tools install under
  `/usr/libexec/squirrel/` as `squirrel-*` packages, so Debian's own packages can sit alongside. A daily CI job
  verifies new upstream releases against pinned upstream keys, packages and tests them, and cuts a release: `testing`
  gets it at once, `stable` after 7 days (12 hours for security fixes). An OpenPGP master key kept offline certifies a CI signing subkey, renewed
  yearly; a `squirrel-archive-keyring` package carries key changes to units through ordinary updates, so keys can't
  silently expire.
- **Restarts:** when an update needs one, in a nightly maintenance window (default 04:00 local), never during a
  backup, maintenance or mirror copy, and not again within an hour of the last one. Owners can move the window, turn
  automatic restarts off (the dashboard then shows "restart needed"), or restart at once (Settings → Updates).
- **Rollback:** every 5 minutes a timer checks that the installed squirrel release works (the manager answers, and no
  reconciler newly fails). One that still doesn't after 15 minutes is pinned, so it isn't installed again, and the
  last good release reinstalled; a later release installs as usual.
- **Alerts** when a unit hasn't checked for updates in 7 days, updates fail to install, or a release was rolled back.
- **The owner's own software** from Debian or Raspberry Pi updates the same way (S22).
- **Image upgrades without data migration:** the data drive and the configuration document are independent of the SD
  card, so a new image plus a restored configuration brings a unit back.
- **Configuration backup:** each unit backs its configuration up to the owner's other units (a hub to its targets; a
  target to the hub it relays through), encrypted with its configuration-backup key (S25). A dead unit is replaced by
  provisioning a new one with the old unit card, then restoring the configuration, including the Syncthing identity.

## 12. Migrating an existing setup

For people who already run a Syncthing hub and an off-site copy:

- **Adopt the existing drive** without formatting it (unencrypted, outside the pool, §6), or wipe it into the pool
  and copy the data back from another copy.
- **Import the existing Syncthing identity** (certificate, key, config; Settings → Syncthing, task 0049), so every
  paired device keeps working with no re-pairing. The identity replaces the unit's own in its bundle; devices and
  folders replace squirrel's defaults, each folder under the sync directory by its old directory's name, where the
  owner copies its files first.
- **Define backup sets** over the existing folders.
- **Seed targets** from existing copies (§9).

## 13. Notifications and metrics

- **Notifications (S14).** Events: backup failed or overdue (per source and target), drive missing or failing
  (SMART) or nearly full, target unreachable, a source that stopped backing up, certificate or DDNS problems, updates
  applied. They go by email, push notification (ntfy) or webhook, with optional Home Assistant integration (webhook or
  MQTT). As built (task 0045): problems are derived each pass from what the unit records, each with a stable key; a
  problem is sent once, daily while it lasts, and "resolved" when it clears.
- **Metrics (S19).** A Prometheus `/metrics` endpoint, behind a token: system (disk, CPU, memory, temperature), drive
  health, Syncthing status, and backup metrics (last success per set and target, repository sizes, check results). For
  owners who run their own monitoring. As built (task 0064): off until the owner makes a token; read from the same
  sources as the notifications; every metric in [metrics.md](metrics.md).
- The dashboard shows a **time-to-full estimate** from the drive's growth rate.

## Hardware

| | Minimum | Recommended |
|---|---|---|
| Board | Raspberry Pi 3 B/B+ (USB 2; slower backups) | Raspberry Pi 4 or 5, 2 GB+ |
| Network | Built-in Wi-Fi | Wired Ethernet for hubs |
| Drive | One USB-powered 2.5" drive | 2.5" SATA SSD (low power, no SMR, no spin-up surge); more drives pool (S28) |

- **Power:** a Pi shares about 1.2 A across its USB ports, enough for one USB-powered 2.5" drive. A second pooled
  drive (S28) needs its own supply or a powered USB hub. For more, use a
  board that powers the Pi and a 2.5" SATA drive from one 5 V ≥4 A supply. Geekworm makes these: the X820 for the
  Pi 3, the X825 for the Pi 4, both with matching cases that fit drives up to about 10 mm thick. 3.5" drives always
  need their own 12 V supply (often about 15 W).
- **SMR:** almost every 2.5" hard drive of 2 TB or more uses shingled recording. It works, but heavy rewrites (big
  copies, backup pruning) get slow. SSDs avoid it.
- **Capacity on a hub+target:** roughly 2.1 GB of drive per GB of files (live copy plus its own repository), so a 2 TB
  drive holds about 830 GB of files, less whatever other sources store there.
