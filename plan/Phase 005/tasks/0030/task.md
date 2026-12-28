# 0030 - Pairing helpers

**Status:** In progress (built; pairing a real laptop and phone is the check)  
**Phase:** Phase 005 - Hub  
**Depends on:** [0029 - Syncthing on the hub](<../0029/task.md>)

## Goal
Make "pair your devices with the hub" easy for non-experts.

## Steps
Show the hub's device ID with a QR code for the Syncthing apps; a guided "add a device" flow (accept the device, choose
folders); explain that the hub always holds every folder in full, while devices choose what they take (S02).

## Done when
A new laptop and a new phone can be paired by following the dashboard alone.

## Progress (2026-12-26)
- **Add a device** (`/devices`, linked from the Syncthing page's bar; hubs only) shows:
  1. The hub's device ID as text and as a QR code (`card.QRSVG`), a link to the Syncthing apps, and the S02 note:
     the hub keeps every folder in full and backs it up; each device chooses what it takes.
  2. Each device waiting to connect (Syncthing's `cluster/pending/devices`): its name, address and ID, a name field,
     and a checkbox for every folder to share with it. **Accept** adds the device and shares the chosen folders;
     **Not mine** dismisses it.
  3. Folders a device offers the hub (`cluster/pending/folders`): **Keep it here** adds the folder under the sync
     directory (named from its label, numbered on a clash) shared with that device; **Dismiss** drops the offer.
- The REST calls are in `internal/syncthing/devices.go`. `internal/syncthing/sttest` is a stateful stand-in for
  Syncthing's API, used by the syncthing and web tests.
- **Left:** pair a real laptop and a real phone using only the dashboard, on a test hub.

## Progress (2026-12-28)
- **Folders from accepted devices come on their own** (the author): the Syncthing reconciler makes
  `autoAcceptFolders` the default for new devices, and **Accept** sets it on the device too. Syncthing creates the
  folder under the default path (the sync directory) from the default folder (ignorePerms), so backups pick it up
  like any other. Devices accepted before this change keep asking; their offers stay on the page.
- **Verified:** `TestRealAutoAccept` (two real Syncthings on localhost): a laptop shares a folder, the owner accepts
  the laptop, and the hub takes the folder into `sync/Documents` with a phone's 0600 file arriving group-readable.
