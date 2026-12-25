# 0010 - Unit identity on first boot

**Status:** In progress (first boot works from the package; "done when" needs the image, 0009)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0009 - Build the squirrel image](<../0009/task.md>), [0066 - Unit key, provisioning tool and unit card](<../0066/task.md>)

## Goal
Each unit becomes unique on first boot (S12, S25). Images never ship shared secrets.

## Steps
- If the boot partition holds a provisioning bundle, move it into root-only storage and erase it from the boot
  partition.
- If not, generate a bundle with the same code as `squirrel-provision`, and write the unit card (HTML, and the same as
  plain text) to the boot partition for the owner ([0019 - Deliver the setup code and unit card to self-builders](<../../../Phase 003/tasks/0019/task.md>)).
- Set the hostname and mDNS name (`squirrel-xxxxxxxx.local`) from the unit ID; regenerate SSH host keys; create
  internal API keys.
- Record identity facts in the configuration document ([0011 - Configuration document and reconciler framework](<../0011/task.md>)).

## Done when
Two units flashed from the same image have different IDs, keys and Syncthing device IDs; a provisioned unit matches
its card; no secret remains on the boot partition after an import.

## Progress (2026-12-25)
- **Bundle import or generation:** `squirrel-helper firstboot` (task 0066), run by `squirrel-firstboot.service` from
  the `squirrel` package before the helper, the manager and avahi. Card files on the boot partition are
  `squirrel-card.html`, `squirrel-card.txt` and `squirrel-README.txt`; the helper's `boot.remove-card-files` deletes
  them once the wizard has confirmed the owner holds the card.
- **Hostname:** `internal/hostname` names the system after the unit ID (so avahi announces
  `squirrel-xxxxxxxx.local`) only if it still has a stock name (`raspberrypi`, `localhost`, `debian`): an owner who
  installed squirrel on a Pi they had named keeps their name (S22). It writes `/etc/hostname`, sets the running name
  with the syscall (no D-Bus needed that early), and changes only Debian's `127.0.1.1` line in `/etc/hosts`. A
  failure here is a warning, never a reason to skip the identity. Verified in a systemd container.
- **SSH host keys:** stock Raspberry Pi OS already regenerates them on first boot; an installed system has its own.
  0009 checks that the image keeps that behavior.
- **Internal API keys** (Syncthing's, rest-server's) are made by the manager into `config.Secrets` when the tasks
  that need them land (0029, 0039).
- **Identity in the configuration document:** the manager seeds the document from `unit.json` (task 0011).
- **Left:** "done when" (two units from one image) waits for the image (0009) and hardware.
