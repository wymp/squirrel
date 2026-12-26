# 0049 - Import an existing Syncthing identity

**Status:** In progress (import built and checked against real Syncthing; the "done when" with real devices is left)  
**Phase:** Phase 009 - Migration support  
**Depends on:** [0029 - Syncthing on the hub](<../../../Phase 005/tasks/0029/task.md>), [0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)

## Goal
An existing Syncthing hub can become a squirrel hub with **no re-pairing**: import its certificate, key and
configuration (devices and folders), and remap folder paths onto the adopted drive ([0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)).

## Done when
After importing, every previously paired device reconnects on its own and folders resume without re-transferring data.

## Progress (2026-12-26)
- **No adopted drive needed:** the author's migration copies the files back rather than adopting a drive (0021 is
  out of the milestone), so folders move under the data volume's sync directory instead: each goes to
  `/srv/squirrel/data/sync/<the old directory's name>` (made safe; duplicates get `-2`). The owner copies the files
  there first, with the old Syncthing stopped; what's already there isn't downloaded again.
- **Settings → Syncthing** takes the old Syncthing's `cert.pem`, `key.pem` and `config.xml` (a confirmation, then
  the result: the device ID and each folder's old and new path). The helper's `syncthing.import` (exclusive) stops
  Syncthing, and `syncthing.Import`:
  - checks the certificate and key belong together, and that the configuration lists that device (so all three come
    from the same Syncthing);
  - merges: squirrel's generated `config.xml` keeps its GUI, options and defaults, and its devices and folders give
    way to the old ones, kept element for element apart from each folder's path (`MergeConfig`);
  - makes each folder's directory and `.stfolder` marker, owned by Syncthing's user;
  - puts the identity in the unit's bundle (so `syncthing-prepare` keeps installing it, and configuration backups,
    0046, will find it there), installs the files, and removes Syncthing's database so it indexes afresh under the new identity;
  - rewrites the unit's public facts (`unit.json`) with the new device ID; then Syncthing starts again.
- The helper's request limit went from 64 to 256 KiB for big configurations.
- **Verified:** unit tests (the merge on a Syncthing 1.x configuration, path naming, a mismatched configuration, the
  files, the bundle, the database, Prepare afterwards); with real Syncthing 2.2 (`SQUIRREL_SYNCTHING`): a generated
  hub's configuration with a folder and a phone, imported, runs with the old device ID, the folder at its new path
  and both devices; the dashboard form (web tests); `test/apt-e2e.sh`: a Syncthing generated on the unit, with an
  extra folder, uploaded through the dashboard, after which the unit's Syncthing runs with that device ID and the
  folder is on the data volume.
- **Left:** the unit card shows the unit's original device ID after an import (the page says so); the "done when"
  with real devices reconnecting, during the author's migration.
