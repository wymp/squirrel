# 0049 - Import an existing Syncthing identity

**Status:** Not started  
**Phase:** Phase 009 - Migration support  
**Depends on:** [0029 - Syncthing on the hub](<../../../Phase 005/tasks/0029/task.md>), [0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)

## Goal
An existing Syncthing hub can become a squirrel hub with **no re-pairing**: import its certificate, key and
configuration (devices and folders), and remap folder paths onto the adopted drive ([0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)).

## Done when
After importing, every previously paired device reconnects on its own and folders resume without re-transferring data.
