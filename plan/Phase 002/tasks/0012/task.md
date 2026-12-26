# 0012 - Privileged helper

**Status:** In progress (the helper service and its first operations; more operations land with their tasks)  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0007 - Manager project skeleton and a Pi 3 memory check](<../../../Phase 001/tasks/0007/task.md>)

## Goal
S13: the manager runs unprivileged; root actions go through a small helper.

## Requirements
A narrow, typed command set (network, mounts, formatting, service control, package updates); argument validation;
an audit log; no arbitrary shell; reachable only from the manager (a Unix socket with peer-credential checks).

## Done when
The manager runs as its own user, and every privileged action in the codebase goes through the helper.

## Progress (2026-12-25)
- **`internal/helper`:** one JSON request per connection on `/run/squirrel/helper.sock`. The peer's uid is checked with
  `SO_PEERCRED` (root and the manager's user), on top of the socket's `root:squirrel 0660`. Operations are defined
  with `helper.Define`, which decodes arguments strictly (unknown fields are errors) and validates them before the
  handler runs. Commands run by absolute path with a fixed argument list and a minimal environment, never a shell.
  Every request, accepted or not, goes to the audit log (JSON in the journal), with secrets redacted by arguments
  that implement `Redacter`. Operations that change the system run one at a time; a panic becomes an error. Requests
  are limited to 256 KiB (an imported Syncthing configuration is the largest).
- **Operations so far:** `ping`, `service.status` and `service.restart` (only `squirrel-*.service` units, not the
  helper itself), `system.reboot-required` (Debian's `/run/reboot-required` files), `system.reboot` (with a plain-text
  reason), `boot.remove-card-files` (for the wizard, 0066 step 6). Drive, network and update operations come with
  0020/0023, 0015 and 0014.
- **`squirrel-helper serve`** with `squirrel-helper.socket` (socket activation) and `squirrel-helper.service`;
  `squirrel-helper call OP [JSON]` for maintainers and tests.
- **Verified:** unit tests (with `-race`) for peer rejection, strict decoding, validation (option injection, path
  tricks, other services), redaction, panics, exclusivity and timeouts. Under systemd in a container, the manager's
  user reached the helper from a sandbox like the manager's (`ProtectSystem=strict`), `nobody` was refused by the
  socket's permissions, and the journal held the audit trail. `test/apt-e2e.sh` checks the same after installing.
- **Storage (2026-12-26, tasks 0020 and 0022):** `storage.list`, `storage.status` and `storage.prepare` (which needs
  the unit key's last characters, redacted in the audit log), and `squirrel-helper storage-up` for
  `squirrel-storage.service`. Without udev (a container) commands get `DM_DISABLE_UDEV=1`.
- **Pool changes (2026-12-26, task 0058):** `storage.add`, `storage.replace` and `storage.continue`,
  `storage.allow-degraded`, and `storage.stop`/`storage.start` for a drive pulled while running (0022).
- **Updates (2026-12-26, task 0014):** `system.updates` (apt's periodic stamps and the latest unattended-upgrades
  run's errors); the manager's `updates` reconciler uses it with `system.reboot-required` and `system.reboot`.
- **Left:** each task that adds one adds a helper operation; "done when"
  is checked again as they land.
