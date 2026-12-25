# Vision

## The problem

People who want their files to stay theirs have two poor options. Commercial clouds are convenient, but they cost a
subscription forever and hold your data on someone else's terms. Self-hosting gives you control, but it means
assembling Syncthing, a backup tool, dynamic DNS, TLS, port forwarding, disk mounts and monitoring yourself, and then
keeping them all working. Most self-built setups also quietly confuse **sync** with **backup**: a deletion or a
corrupted file syncs to every copy within minutes, and only a real versioned backup can bring it back.

## What squirrel is

A squirrel is an appliance: a Raspberry Pi, a drive and a power supply, running one software image. You can buy one
pre-made or build your own. Any unit can do either job, or both:

| Capability | What it does |
|---|---|
| **Sync hub** | Holds a **complete** copy of your files and syncs them with your devices through Syncthing. Each device syncs only the folders it needs, but the hub always has everything. Backs those files up to your backup targets. Serves the management dashboard over HTTPS. |
| **Backup target** | Stores versioned, encrypted backups for your machines: your hubs, and any computer running restic (laptops, servers). Append-only, so even a compromised source can't erase backup history. Prunes and checks its backups itself. |

Common setups:

- **One unit, both:** a hub that keeps a versioned backup of itself, and takes backups from your other computers.
- **Plus a target-only unit at another location** (a relative's house, an office): an off-site copy. It needs no port
  forwarding there: it connects out to your hub.
- **A target only:** a backup server for your computers, with no file sync.

## Principles

1. **Your files stay ordinary files.** The hub's copy is plain folders on a plain filesystem. Squirrel adds sync,
   backup and access; it never locks your data into a format only it can read.
2. **Sync is not backup.** Squirrel always provides both, and is honest about which is which.
3. **Fail safe.** A missing drive, an empty mount point or a sudden mass deletion must never be mistaken for "the
   user deleted everything", whether by Syncthing or by the backups. When in doubt, stop and alert.
4. **One image for every unit.** No per-unit builds. Each unit gets its own identity and secrets when it's
   provisioned (at the factory, or by its builder) or on first boot, with collision-resistant names (`squirrel-` plus
   8 random hex characters). Its card holds what the owner needs to set it up and recover it.
5. **Set up from a phone, no command line.** Everything a normal owner needs is in the setup wizard or the dashboard.
6. **Open to its owner.** A unit is a standard Raspberry Pi OS install with squirrel added. Owners can log in, install
   their own software and change things, and it keeps updating itself. SSH, configuration files and logs are there
   for anyone who wants them, but never required.
7. **Boring, durable parts.** Syncthing, restic, Caddy and Raspberry Pi OS do the heavy lifting. Squirrel is the glue,
   the safety checks and the user interface.

## Who it's for

- **Primary:** a technically comfortable household or small office that wants private sync and backup without running
  servers by hand: someone who can forward a port on their router when told how.
- **Also:** people who already self-host Syncthing and want to adopt squirrel without starting over: keep the existing
  drive, keep the existing Syncthing identity, add proper backups.

## Setup flows

### First unit: a hub (and usually a target)

1. Buy a squirrel (Pi, drive and power supply, with the image already on its SD card), or build one and flash the
   image.
2. Plug it into the wall (and into your router with Ethernet if you can; recommended for hubs).
3. On your phone, scan the QR code on the unit's card to join its setup Wi-Fi network, `squirrel-xxxxxxxx` (or type
   the setup code printed beside it). The setup wizard opens automatically, as on a hotel network.
4. In the wizard:
   - set an admin password;
   - choose what it does: **sync hub**, **backup target**, or both (both is the usual first unit);
   - choose your Wi-Fi network and enter its password (skip this if using Ethernet);
   - prepare the drive: encrypted, with the key on your card (or keep an existing drive's data as it is);
   - set up a public hostname: a free DuckDNS name, or your own domain.
5. The unit restarts and joins your network. Your phone drops off the setup network.
6. Forward a port on your router to the unit's port 443. The wizard says exactly what to forward, and to which local
   address.
7. Browse to `https://<your hostname>:<port>`. It has a valid HTTPS certificate whichever port you chose.
8. Log in to the **hub dashboard**: health, storage, sync status, backups and targets at a glance. **Syncthing** in
   the navigation opens Syncthing's own interface inside the dashboard.
9. Pair your computers and phones with the hub using its Syncthing device ID (shown with a QR code), and share
   folders.

Result: a working sync hub, with versioned backups on its own drive if it's also a target.

### Another unit: an off-site backup target

1. Get another squirrel and take it to the other location.
2. Join its setup network and open the wizard as above.
3. Choose **backup target**, connect it to the local network, and prepare its drive.
4. On the hub dashboard, choose **Add backup target**. The hub shows a one-time pairing code.
5. Enter the hub's address and the pairing code into the target's wizard.
6. The target restarts, connects out to the hub, and appears on the hub's dashboard. Choose which of the hub's folders
   it backs up and when.

No port forwarding is needed at the target's location.

### Backing up another computer

1. On a target's dashboard (or on your hub's, for a target it relays), choose **Add a computer**.
2. Copy the connection it shows (an environment file for restic) to the computer, with the example schedule.
3. The computer backs up on its schedule; the target shows its last backup and alerts when it stops.

## Everyday operations (must be easy)

- **Manage backups from the hub:**
  - what is backed up (by folder, or by finer-grained paths with their own retention);
  - where it goes (the hub's own target, each other target, a USB drive for an offline copy);
  - how long history is kept;
  - when backups run.
- **Restore** a file, a folder, or everything, from any backup, without a command line.
- **Back up other computers** to a target with plain restic, and see their status on the target.
- **Make an offline copy** onto a USB drive, plugged into any squirrel unit or into any computer with restic.
- **Grow storage:** add a drive, for more space or as a mirror that survives a drive failure, or move onto a bigger
  drive while everything keeps running. Nothing about your folders or devices changes.
- **Reset passwords**, including recovering the admin password with physical access to the unit.
- **Add a device:** pair a new laptop or phone with the hub, choosing which folders it gets.
- **Stay current:** the OS, Syncthing, restic and squirrel update themselves, security fixes first, with a clear
  view of what changed and an alert if updates stop.
- **Get told when something is wrong:**
  - a backup failed or is overdue;
  - a drive is missing, failing or filling up;
  - a target became unreachable, or a computer stopped backing up.

  Alerts go by email, push notification or webhook; Home Assistant is optional. A metrics endpoint serves owners
  who run their own monitoring.
- **Replace a unit:** each unit's configuration is backed up to your other units, so a replacement unit can be
  restored to the same state.

## Requirements carried over from the original notes

From [the 2023–24 notes](history/original-notes.md):

- Drives are encrypted, with the secret on a printed card that ships with the unit alongside its Syncthing ID.
- Syncthing and squirrel itself update automatically.
- Package-repository signing keys must never be able to silently expire and stop updates.
- Optional periodic restarts.
- Power users can configure anything.
- The underlying OS image can be upgraded without migrating the data by hand.

## Not in scope (for now)

- Running apps on the hub (photo servers, media servers). Other machines can sync from the hub like any Syncthing
  device; app support may come later ([backlog](../plan/task-summary.md)).
- Multiple user accounts on the dashboard (one admin, for now).
- Storing backups for more than one owner on a target (for example two households backing each other up).
- Parity RAID (RAID 5/6). Drives pool for space or mirror in pairs; nothing more elaborate.

## Hardware notes

- **Setup Wi-Fi network (access point):** the built-in Wi-Fi on the Raspberry Pi 3 B/B+, 4, 5 and Zero 2 W can run as
  an access point. Running as an access point and joining another network at the same time is unreliable on that
  chip. Squirrel therefore broadcasts its setup network **only in setup mode**, then switches to being a normal
  client. That matches the flow above, where the unit restarts after setup.
- **Recommended:** Raspberry Pi 4 or 5 (2 GB+), wired Ethernet, and a 2.5" SSD. Pi 3 units work but are slower (USB 2,
  slower processor for backup encryption).
- **Power:** a Pi shares about 1.2 A across its USB ports. One USB-powered 2.5" drive is fine; anything more needs a
  board that powers both the Pi and the drive from one supply, or a drive with its own supply. Details are in
  [architecture.md](architecture.md#hardware).
